package main

import (
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

func pageBody(t *testing.T, url string) string {
	t.Helper()
	res, err := http.Get(url + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestThemeDefaultsToSystem(t *testing.T) {
	a, _ := savedApp(t)
	srv := testServer(t, a)
	if page := pageBody(t, srv.URL); !strings.Contains(page, `data-theme-choice="system"`) {
		t.Fatal("a missing choice is not System")
	}
}

func TestThemeIsSavedAndServed(t *testing.T) {
	a, path := savedApp(t)
	srv := testServer(t, a)
	for _, choice := range []string{"dark", "light", "system"} {
		res, body := postJSON(t, srv.URL+"/api/theme", `{"theme":"`+choice+`"}`)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %d: %s", choice, res.StatusCode, body)
		}
		page := pageBody(t, srv.URL)
		if !strings.Contains(page, `data-theme-choice="`+choice+`"`) {
			t.Fatalf("page does not carry the %s choice", choice)
		}
		want := choice
		if choice == "system" {
			want = ""
		}
		if got := readSavedFile(t, path).Theme; got != want {
			t.Fatalf("saved theme %q, want %q", got, want)
		}
	}
}

func TestThemeKeepsTheSavedLogin(t *testing.T) {
	a, path := savedApp(t)
	if err := a.updateSaved(func(s *savedFile) { s.Username = "u"; s.Endpoint = "e" }); err != nil {
		t.Fatal(err)
	}
	srv := testServer(t, a)
	if res, body := postJSON(t, srv.URL+"/api/theme", `{"theme":"dark"}`); res.StatusCode != http.StatusOK {
		t.Fatalf("status %d: %s", res.StatusCode, body)
	}
	s := readSavedFile(t, path)
	if s.Theme != "dark" || s.Username != "u" || s.Endpoint != "e" {
		t.Fatalf("saved file after theme change: %+v", s)
	}
}

func TestThemeRejectsUnknownValues(t *testing.T) {
	a, path := savedApp(t)
	srv := testServer(t, a)
	for _, body := range []string{`{"theme":"blue"}`, `{"theme":"\" onload=\"x"}`, `not json`} {
		res, out := postJSON(t, srv.URL+"/api/theme", body)
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: status %d: %s", body, res.StatusCode, out)
		}
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("a rejected theme wrote the saved file")
	}
	// A hand-edited file with an unknown value is served as System.
	if err := a.updateSaved(func(s *savedFile) { s.Theme = `x"><script>` }); err != nil {
		t.Fatal(err)
	}
	if page := pageBody(t, srv.URL); !strings.Contains(page, `data-theme-choice="system"`) || strings.Contains(page, `x"><script>`) {
		t.Fatal("unknown saved theme is not served as System")
	}
}

func TestThemeRefusesCrossSiteWrites(t *testing.T) {
	a, _ := savedApp(t)
	srv := testServer(t, a)
	req, err := http.NewRequest("POST", srv.URL+"/api/theme", strings.NewReader(`{"theme":"dark"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("status %d, want 403", res.StatusCode)
	}
}

func TestThemeControlAndStyles(t *testing.T) {
	page, err := os.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(page)
	header := s[strings.Index(s, `<header`):strings.Index(s, `</header>`)]
	for _, label := range []string{">System<", ">Light<", ">Dark<", `id="theme"`} {
		if !strings.Contains(header, label) {
			t.Fatalf("header is missing the theme control %s", label)
		}
	}
	for _, needle := range []string{`prefers-color-scheme: dark`, `"/api/theme"`, `messageHandlers.onvifTheme`} {
		if !strings.Contains(s, needle) {
			t.Fatalf("page script is missing %s", needle)
		}
	}
	if strings.Contains(s, "localStorage") {
		t.Fatal("the theme belongs in the saved file, not browser storage")
	}
	css, err := os.ReadFile("app.css")
	if err != nil {
		t.Fatal(err)
	}
	sheet := string(css)
	dark := sheet[strings.Index(sheet, `:root[data-theme="dark"]`):]
	dark = dark[:strings.Index(dark, "}")]
	if !strings.Contains(dark, "color-scheme: dark") {
		t.Fatal("dark theme does not set color-scheme")
	}
	// Every token the light theme defines has a dark value.
	light := sheet[strings.Index(sheet, ":root {"):]
	light = light[:strings.Index(light, "}")]
	for _, line := range strings.Split(light, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "--") {
			continue
		}
		name := line[:strings.Index(line, ":")]
		switch name {
		case "--mono", "--radius":
			continue
		}
		if !strings.Contains(dark, name+":") {
			t.Fatalf("dark theme has no value for %s", name)
		}
	}
}
