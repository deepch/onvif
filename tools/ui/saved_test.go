package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/deepch/onvif"
)

func savedApp(t *testing.T) (*app, string) {
	t.Helper()
	a := newApp()
	a.dial = refuseDial(t)
	a.savedPath = filepath.Join(t.TempDir(), "onvif-ui", "saved.json")
	return a, a.savedPath
}

func readSavedFile(t *testing.T, path string) savedFile {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("saved file mode %v, want 0600", info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var s savedFile
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func getSaved(t *testing.T, srvURL string) (savedView, string) {
	t.Helper()
	res, err := http.Get(srvURL + "/api/saved")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	var v savedView
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("saved body %s: %v", body, err)
	}
	return v, string(body)
}

// newApp saves nothing, so other tests never write to the user's config.
func TestNewAppSavesNothing(t *testing.T) {
	if newApp().savedPath != "" {
		t.Fatal("newApp has a saved path")
	}
	if !strings.HasSuffix(defaultSavedPath(), filepath.Join("onvif-ui", "saved.json")) {
		t.Fatalf("default saved path %q", defaultSavedPath())
	}
}

// A login the camera accepts is saved with mode 0600, and a later launch
// gets the username and the fact that a password is saved, never the
// password itself.
func TestConnectSavesLoginWithoutShowingPassword(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	a, path := savedApp(t)
	srv := testServer(t, a)
	connectTo(t, srv.URL, cam)

	s := readSavedFile(t, path)
	if s.Username != "admin" || s.Password != testPassword || s.Endpoint != cam.endpoint() {
		t.Fatalf("saved %+v", savedFile{Username: s.Username, Endpoint: s.Endpoint})
	}
	dir, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if dir.Mode().Perm()&0o077 != 0 {
		t.Fatalf("saved dir mode %v", dir.Mode().Perm())
	}

	// A new process reads the same file.
	b := newApp()
	b.savedPath = path
	next := testServer(t, b)
	v, raw := getSaved(t, next.URL)
	if strings.Contains(raw, testPassword) {
		t.Fatalf("/api/saved shows the password: %s", raw)
	}
	if v.Username != "admin" || !v.HasPassword || v.Endpoint != cam.endpoint() {
		t.Fatalf("saved view %+v", v)
	}
}

// A refused login is not saved.
func TestConnectUnauthorizedSavesNothing(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	inner := cam.srv.Config.Handler
	cam.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if bytes.Contains(body, []byte("GetProfiles")) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		inner.ServeHTTP(w, r)
	})
	a, path := savedApp(t)
	srv := testServer(t, a)
	_, body := postJSON(t, srv.URL+"/api/connect", `{"address":"`+cam.endpoint()+`","username":"admin","password":"wrong-pw"}`)
	if strings.Contains(string(body), `"profileCount"`) {
		t.Fatalf("profiles were read: %s", body)
	}
	if s, err := os.ReadFile(path); err == nil && strings.Contains(string(s), "wrong-pw") {
		t.Fatal("a refused password was saved")
	}
}

// The page connects with savedPassword, and the server fills in the saved
// password for the saved camera. The response and debug log never carry it.
func TestConnectWithSavedPassword(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	cam.snapshot = "jpeg"
	a, path := savedApp(t)
	srv := testServer(t, a)
	connectTo(t, srv.URL, cam)

	b := newApp()
	b.dial = refuseDial(t)
	b.savedPath = path
	next := testServer(t, b)
	res, body := postJSON(t, next.URL+"/api/connect", `{"address":"`+cam.endpoint()+`","username":"admin","password":"","savedPassword":true}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d body %s", res.StatusCode, body)
	}
	if strings.Contains(string(body), testPassword) {
		t.Fatalf("password leaked: %s", body)
	}
	got := decodeBody(t, body)
	if len(got.Profiles) != 2 {
		t.Fatalf("profiles %+v", got.Profiles)
	}
	// The snapshot is taken with the saved login.
	shot, err := http.Get(next.URL + "/api/poster")
	if err != nil {
		t.Fatal(err)
	}
	shot.Body.Close()
	if shot.StatusCode != http.StatusOK {
		t.Fatalf("poster status %d", shot.StatusCode)
	}
	dbg, err := http.Get(next.URL + "/api/debug")
	if err != nil {
		t.Fatal(err)
	}
	log, _ := io.ReadAll(dbg.Body)
	dbg.Body.Close()
	if strings.Contains(string(log), testPassword) {
		t.Fatal("debug log has the saved password")
	}
}

// The saved password goes only to the saved camera or one from the saved
// search, and only for a JSON request, so another web page cannot send it
// to an address of its choice.
func TestSavedPasswordStaysWithSavedCameras(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	other := newFakeCam(t, twoProfiles()...)
	a, path := savedApp(t)
	srv := testServer(t, a)
	connectTo(t, srv.URL, cam)

	b := newApp()
	b.savedPath = path
	b.dial = refuseDial(t)
	opened := 0
	b.open = func(cfg onvif.Config) (*onvif.Session, error) {
		opened++
		return onvif.Open(cfg)
	}
	next := testServer(t, b)

	res, body := postJSON(t, next.URL+"/api/connect", `{"address":"`+other.endpoint()+`","username":"admin","password":"","savedPassword":true}`)
	if res.StatusCode == http.StatusOK || opened != 0 || other.count("GetSystemDateAndTime") != 0 {
		t.Fatalf("saved password used for another camera: %d %s", res.StatusCode, body)
	}
	res, body = postJSON(t, next.URL+"/api/connect", `{"address":"`+cam.endpoint()+`","username":"someone","password":"","savedPassword":true}`)
	if res.StatusCode == http.StatusOK || opened != 0 {
		t.Fatalf("saved password used for another username: %d %s", res.StatusCode, body)
	}
	plain, err := http.Post(next.URL+"/api/connect", "text/plain", strings.NewReader(`{"address":"`+cam.endpoint()+`","username":"admin","password":"","savedPassword":true}`))
	if err != nil {
		t.Fatal(err)
	}
	plain.Body.Close()
	if plain.StatusCode == http.StatusOK || opened != 0 {
		t.Fatalf("saved password used for a text/plain request: %d", plain.StatusCode)
	}

	// A camera from the saved search may use it.
	if err := b.updateSaved(func(s *savedFile) {
		s.Cameras = []cameraView{{Name: "Other", Address: "127.0.0.1", XAddr: other.endpoint()}}
	}); err != nil {
		t.Fatal(err)
	}
	res, body = postJSON(t, next.URL+"/api/connect", `{"address":"`+other.endpoint()+`","username":"admin","password":"","savedPassword":true}`)
	if res.StatusCode != http.StatusOK || opened != 1 {
		t.Fatalf("saved camera refused: %d %s", res.StatusCode, body)
	}
}

// A search keeps its results for the next launch.
func TestDiscoverSavesResults(t *testing.T) {
	a, path := savedApp(t)
	a.listen = func() (onvif.PacketConn, error) { return &fakeConn{}, nil }
	srv := testServer(t, a)
	res, body := postJSON(t, srv.URL+"/api/discover", `{}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d body %s", res.StatusCode, body)
	}
	readSavedFile(t, path)

	want := []cameraView{{Name: "Lobby", Address: "192.0.2.20", XAddr: "http://192.0.2.20/onvif/device_service"}}
	if err := a.updateSaved(func(s *savedFile) { s.Cameras = want }); err != nil {
		t.Fatal(err)
	}
	v, _ := getSaved(t, srv.URL)
	if len(v.Cameras) != 1 || v.Cameras[0].XAddr != want[0].XAddr || v.HasPassword {
		t.Fatalf("saved view %+v", v)
	}
}

// The page restores the saved search and login on load and opens the
// selected camera without a click. It never holds the saved password.
func TestPageRestoresSavedAndOpensOnLoad(t *testing.T) {
	page, err := os.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(page)
	for _, needle := range []string{`fetch("/api/saved")`, "savedPassword:", "autoOpen();", `id="stage-still"`, "resumeSession", "loadPoster();"} {
		if !strings.Contains(s, needle) {
			t.Fatalf("page missing %s", needle)
		}
	}
	for _, needle := range []string{"localStorage", "sessionStorage", "indexedDB", "document.cookie"} {
		if strings.Contains(s, needle) {
			t.Fatalf("page stores data in the browser: %s", needle)
		}
	}
}
