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
// gets it back to fill in the form.
func TestConnectSavesLogin(t *testing.T) {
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
	v, _ := getSaved(t, next.URL)
	if v.Username != "admin" || v.Password != testPassword || v.Endpoint != cam.endpoint() {
		t.Fatalf("saved view %+v", savedView{Username: v.Username, Endpoint: v.Endpoint})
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

// The saved login is restored for the page on a loopback host, and a
// connect with it takes the still. The debug log never has the password.
func TestSavedLoginRestoresAndConnects(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	cam.snapshot = "jpeg"
	a, path := savedApp(t)
	srv := testServer(t, a)
	connectTo(t, srv.URL, cam)

	b := newApp()
	b.dial = refuseDial(t)
	b.savedPath = path
	next := testServer(t, b)
	v, _ := getSaved(t, next.URL)
	if v.Username != "admin" || v.Password != testPassword || v.Endpoint != cam.endpoint() {
		t.Fatalf("saved view %+v", savedView{Username: v.Username, Endpoint: v.Endpoint})
	}
	connectTo(t, next.URL, cam)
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

// Another web page cannot read the saved login: a rebound host name or a
// cross-site fetch is refused.
func TestSavedLoginRefusesOtherSites(t *testing.T) {
	a, _ := savedApp(t)
	if err := a.updateSaved(func(s *savedFile) { s.Username, s.Password = "admin", testPassword }); err != nil {
		t.Fatal(err)
	}
	srv := testServer(t, a)
	for _, tc := range []struct{ host, site string }{
		{"evil.example", ""},
		{"evil.example:80", "same-origin"},
		{"192.0.2.1:8787", ""},
		{"", "cross-site"},
		{"", "same-site"},
	} {
		req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/saved", nil)
		if err != nil {
			t.Fatal(err)
		}
		if tc.host != "" {
			req.Host = tc.host
		}
		if tc.site != "" {
			req.Header.Set("Sec-Fetch-Site", tc.site)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != http.StatusForbidden || strings.Contains(string(body), testPassword) {
			t.Fatalf("host %q site %q: status %d", tc.host, tc.site, res.StatusCode)
		}
	}
	for _, host := range []string{"localhost:8787", "127.0.0.1:8787", "[::1]:8787"} {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/saved", nil)
		req.Host = host
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("host %q status %d", host, res.StatusCode)
		}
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
	if len(v.Cameras) != 1 || v.Cameras[0].XAddr != want[0].XAddr || v.Password != "" {
		t.Fatalf("saved view %+v", v)
	}
}

// The page restores the saved search and login on load and opens the
// selected camera without a click. It stores nothing in the browser.
func TestPageRestoresSavedAndOpensOnLoad(t *testing.T) {
	page, err := os.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(page)
	for _, needle := range []string{`fetch("/api/saved")`, "password.value = saved.password", "autoOpen();", `id="stage-still"`, "resumeSession", "loadPoster();"} {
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
