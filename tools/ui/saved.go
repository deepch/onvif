package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
)

// savedFile is what the program keeps between launches on this machine:
// the last search results, the last login that a camera accepted, that
// camera's address, and the page theme. It lives in the user's config directory, outside any
// repository, with mode 0600. On the next launch the page fills the login
// fields from it, as if the user had typed them.
type savedFile struct {
	Cameras  []cameraView `json:"cameras,omitempty"`
	Username string       `json:"username,omitempty"`
	Password string       `json:"password,omitempty"`
	Endpoint string       `json:"endpoint,omitempty"`
	// Theme is the page theme: "light" or "dark". Empty means System.
	Theme string `json:"theme,omitempty"`
}

// savedView is what the page restores into the form.
type savedView struct {
	Cameras  []cameraView `json:"cameras"`
	Username string       `json:"username,omitempty"`
	Password string       `json:"password,omitempty"`
	Endpoint string       `json:"endpoint,omitempty"`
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

// savedReadAllowed reports whether a request may read the saved login.
// The page is served from a loopback address, so the Host header must be a
// loopback host: a DNS-rebinding page carries its own name there. A browser
// that sends Sec-Fetch-Site must also mark the request as same-origin.
func savedReadAllowed(r *http.Request) bool {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if host != "localhost" {
		ip, err := netip.ParseAddr(strings.Trim(host, "[]"))
		if err != nil || !ip.IsLoopback() {
			return false
		}
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
		return true
	}
	return false
}

// handleSaved returns the last search results and the saved login, so the
// page can fill in the form the way the user typed it. The password is sent
// only in this loopback response body, never in a URL or a log.
func (a *app) handleSaved(w http.ResponseWriter, r *http.Request) {
	if !savedReadAllowed(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	a.savedMu.Lock()
	s := a.loadSaved()
	a.savedMu.Unlock()
	view := savedView{
		Cameras:  s.Cameras,
		Username: s.Username,
		Password: s.Password,
		Endpoint: s.Endpoint,
	}
	if view.Cameras == nil {
		view.Cameras = []cameraView{}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(&view)
}
