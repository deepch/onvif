package main

import (
	"net/http"
	"os"
	"strings"
	"testing"
)

const media2Service = "http://www.onvif.org/ver20/media/wsdl"

// A camera with PTZ gets the overlay with the move buttons and the
// preset list. Nothing on it changes or removes a preset or resets the
// camera.
func TestPTZOverlayRendered(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	cam.services = []string{nsDevice, nsMedia2, nsPTZ}
	a := fastEvents(newApp())
	a.dial = refuseDial(t)
	srv := testServer(t, a)
	connectPlan(t, srv.URL, cam)

	page := getWorkspace(t, srv.URL)
	for _, needle := range []string{`data-slot="ptz"`, `id="ptz-overlay"`, `id="preset-list"`, `data-move="up"`, `data-move="down"`, `data-move="left"`, `data-move="right"`, `data-move="zoomin"`, `data-move="zoomout"`, `data-move="stop"`} {
		if !strings.Contains(page, needle) {
			t.Fatalf("workspace missing %s", needle)
		}
	}
	for _, needle := range []string{"RemovePreset", "SetPreset", "Reboot", "FactoryDefault", "Delete preset"} {
		if strings.Contains(page, needle) {
			t.Fatalf("workspace has %s", needle)
		}
	}
	index := fetchIndex(t, srv.URL)
	stage := index[strings.Index(index, `id="stage"`):strings.Index(index, `id="stage-login"`)]
	if !strings.Contains(stage, `id="ptz-slot"`) {
		t.Fatal("the PTZ slot is not on the picture")
	}
	for _, needle := range []string{"/api/ptz/presets", "/api/ptz/goto"} {
		if !strings.Contains(index, needle) {
			t.Fatalf("page does not call %s", needle)
		}
	}
	for _, needle := range []string{"RemovePreset", "SetPreset", "/api/ptz/remove", "SystemReboot", "SetSystemFactoryDefault"} {
		if strings.Contains(index, needle) {
			t.Fatalf("page has %s", needle)
		}
	}
}

// The presets of the playing profile come back with name and token,
// and choosing one sends GotoPreset with that token.
func TestPresetsAndGoto(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	app := newApp()
	app.dial = refuseDial(t)
	srv := testServer(t, app)
	connectTo(t, srv.URL, cam)

	res, body := postJSON(t, srv.URL+"/api/ptz/presets", `{"token":"p1","service":"`+media2Service+`"}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("presets %d %s", res.StatusCode, body)
	}
	tool := decodeBody(t, body).Tool
	if tool == nil || len(tool.Presets) != 2 || tool.Presets[0] != (presetView{Token: "1", Name: "Door"}) || tool.Presets[1] != (presetView{Token: "7", Name: "Gate"}) {
		t.Fatalf("presets %s", body)
	}
	if got := cam.lastBody("GetPresets"); !strings.Contains(got, ">p1<") {
		t.Fatalf("GetPresets body %s", got)
	}

	res, body = postJSON(t, srv.URL+"/api/ptz/goto", `{"token":"p1","service":"`+media2Service+`","preset":"7"}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("goto %d %s", res.StatusCode, body)
	}
	got := cam.lastBody("GotoPreset")
	if !strings.Contains(got, ">p1<") || !strings.Contains(got, ">7<") {
		t.Fatalf("GotoPreset body %s", got)
	}

	res, body = postJSON(t, srv.URL+"/api/ptz/goto", `{"token":"p1","service":"`+media2Service+`","preset":" "}`)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty preset %d %s", res.StatusCode, body)
	}
	if n := cam.count("GotoPreset"); n != 1 {
		t.Fatalf("GotoPreset sent %d times", n)
	}
}

// A profile without a PTZ configuration says so, so the page can hide
// the controls, and no PTZ call is sent.
func TestPresetsProfileWithoutPTZ(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	app := newApp()
	app.dial = refuseDial(t)
	srv := testServer(t, app)
	connectTo(t, srv.URL, cam)

	res, body := postJSON(t, srv.URL+"/api/ptz/presets", `{"token":"p2","service":"`+media2Service+`"}`)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("presets %d %s", res.StatusCode, body)
	}
	if tool := decodeBody(t, body).Tool; tool == nil || !tool.NoPTZ {
		t.Fatalf("noPTZ not set: %s", body)
	}
	if n := cam.count("GetPresets"); n != 0 {
		t.Fatalf("GetPresets sent %d times", n)
	}
}

// Without the PTZ service nothing is sent and the workspace has no
// overlay.
func TestPresetsWithoutPTZService(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	cam.services = []string{nsDevice, nsMedia2}
	a := fastEvents(newApp())
	a.dial = refuseDial(t)
	srv := testServer(t, a)
	connectPlan(t, srv.URL, cam)

	if page := getWorkspace(t, srv.URL); strings.Contains(page, "ptz-overlay") || strings.Contains(page, "data-move") || strings.Contains(page, "preset-list") {
		t.Fatal("PTZ overlay rendered without the PTZ service")
	}
	for _, path := range []string{"/api/ptz/presets", "/api/ptz/goto"} {
		res, body := postJSON(t, srv.URL+path, `{"token":"p1","service":"`+media2Service+`","preset":"1"}`)
		if res.StatusCode != http.StatusConflict || !strings.Contains(string(body), "PTZ service is not bound") {
			t.Fatalf("%s %d %s", path, res.StatusCode, body)
		}
	}
	for _, op := range []string{"GetPresets", "GotoPreset"} {
		if n := cam.count(op); n != 0 {
			t.Fatalf("%s sent %d times", op, n)
		}
	}
}

// A pan-only press sends x and no y. The encoder omits zero numbers.
// Release sends Stop.
func TestPanOnlyMoveHasNoY(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	app := newApp()
	app.dial = refuseDial(t)
	srv := testServer(t, app)
	connectTo(t, srv.URL, cam)

	for _, cmd := range []string{"right", "stop"} {
		if res, body := postJSON(t, srv.URL+"/api/ptz", `{"token":"p1","service":"`+media2Service+`","command":"`+cmd+`"}`); res.StatusCode != http.StatusOK {
			t.Fatalf("%s %d %s", cmd, res.StatusCode, body)
		}
	}
	move := cam.lastBody("ContinuousMove")
	if !strings.Contains(move, `x="0.5"`) || strings.Contains(move, `y=`) || strings.Contains(move, "Zoom") {
		t.Fatalf("pan-only move %s", move)
	}
	if cam.count("Stop") != 1 {
		t.Fatal("release did not send Stop")
	}
}

// The move pad and zoom buttons on the picture are square, not round,
// and keep their 36px size.
func TestPTZButtonsSquare(t *testing.T) {
	css, err := os.ReadFile("app.css")
	if err != nil {
		t.Fatal(err)
	}
	rule := ".ptz-pad button, .ptz-zoom button { width: 36px; height: 36px; padding: 0; border-radius: 0; }"
	if !strings.Contains(string(css), rule) {
		t.Fatalf("app.css has no square PTZ button rule %q", rule)
	}
}
