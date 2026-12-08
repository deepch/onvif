package main

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"os"
	"path/filepath"
)

// savedFile is what the program keeps between launches on this machine:
// the last search results, the last login that a camera accepted, and that
// camera's address. It lives in the user's config directory, outside any
// repository, with mode 0600. The password never leaves the server: the
// page learns only that one is saved and asks the server to use it.
type savedFile struct {
	Cameras  []cameraView `json:"cameras,omitempty"`
	Username string       `json:"username,omitempty"`
	Password string       `json:"password,omitempty"`
	Endpoint string       `json:"endpoint,omitempty"`
}

// savedView is the page's view of savedFile. It has no password.
type savedView struct {
	Cameras     []cameraView `json:"cameras"`
	Username    string       `json:"username,omitempty"`
	HasPassword bool         `json:"hasPassword,omitempty"`
	Endpoint    string       `json:"endpoint,omitempty"`
}

// defaultSavedPath is <user config dir>/onvif-ui/saved.json, for example
// ~/Library/Application Support/onvif-ui/saved.json on macOS.
func defaultSavedPath() string {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		return ""
	}
	return filepath.Join(dir, "onvif-ui", "saved.json")
}

// loadSaved reads the saved file. A missing or unreadable file is empty.
func (a *app) loadSaved() savedFile {
	var s savedFile
	if a.savedPath == "" {
		return s
	}
	data, err := os.ReadFile(a.savedPath)
	if err != nil {
		return s
	}
	if json.Unmarshal(data, &s) != nil {
		return savedFile{}
	}
	// The debug log redacts the saved password like a typed one.
	wire.addSecret(s.Password)
	return s
}

// updateSaved changes the saved file under savedMu and writes it back
// atomically with mode 0600. With no path set (tests) nothing is written.
func (a *app) updateSaved(change func(*savedFile)) error {
	if a.savedPath == "" {
		return nil
	}
	a.savedMu.Lock()
	defer a.savedMu.Unlock()
	s := a.loadSaved()
	change(&s)
	data, err := json.MarshalIndent(&s, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(a.savedPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".saved-*.json")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, a.savedPath); err != nil {
		return err
	}
	return os.Chmod(a.savedPath, 0o600)
}

// savedPassword returns the saved password when it belongs to username
// and endpoint is the saved camera or one from the saved search. The
// request must be a JSON request: a browser sends that cross-site only
// after a CORS preflight, which this server never allows, so another web
// page cannot make the server send the saved password to its own address.
func (a *app) savedPassword(r *http.Request, username, endpoint string) (string, bool) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return "", false
	}
	a.savedMu.Lock()
	defer a.savedMu.Unlock()
	s := a.loadSaved()
	if s.Password == "" || s.Username != username {
		return "", false
	}
	if endpoint == s.Endpoint {
		return s.Password, true
	}
	for _, cam := range s.Cameras {
		if cam.XAddr != "" && endpoint == cam.XAddr {
			return s.Password, true
		}
		if cam.Address != "" {
			if e, err := deviceEndpoint(cam.Address); err == nil && e == endpoint {
				return s.Password, true
			}
		}
	}
	return "", false
}

func (a *app) handleSaved(w http.ResponseWriter, r *http.Request) {
	a.savedMu.Lock()
	s := a.loadSaved()
	a.savedMu.Unlock()
	view := savedView{
		Cameras:     s.Cameras,
		Username:    s.Username,
		HasPassword: s.Password != "",
		Endpoint:    s.Endpoint,
	}
	if view.Cameras == nil {
		view.Cameras = []cameraView{}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(&view)
}

// errNoSavedPassword is returned when the page asks for the saved
// password and none is saved for that username.
var errNoSavedPassword = errors.New("the saved password is kept only for the saved login and its cameras; enter the password")
