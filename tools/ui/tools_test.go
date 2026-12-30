package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deepch/onvif"
	"github.com/deepch/vdk/format/rtsp"
)

const testPassword = "pw-9f3c2a"

func twoProfiles() []fakeProfile {
	return []fakeProfile{
		{Token: "p1", Name: "Main", URI: "rtsp://127.0.0.1/main", Encoder: "enc1", Source: "src1", PTZ: true, Encoding: "H265", Width: 1920, Height: 1080, FPS: 25, Bitrate: 4096, Gov: 50},
		{Token: "p2", Name: "Sub", URI: "rtsp://127.0.0.1/sub", Encoder: "enc2", Source: "src1", Encoding: "H264", Width: 640, Height: 360, FPS: 15, Bitrate: 512, Gov: 30},
	}
}

// recordDial never dials. It keeps each target and fails, so no RTSP
// server is contacted.
type recordDial struct {
	mu      sync.Mutex
	targets []string
}

func (d *recordDial) dial(url string, _ time.Duration) (*rtsp.Client, error) {
	d.mu.Lock()
	d.targets = append(d.targets, url)
	d.mu.Unlock()
	return nil, errors.New("test dialer does not dial")
}

func (d *recordDial) list() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.targets...)
}

type testResponse struct {
	Profiles []profileView `json:"profiles"`
	Stream   *streamView   `json:"stream"`
	Autoplay *autoplayView `json:"autoplay"`
	Tool     *toolView     `json:"tool"`
	Debug    []wireEntry   `json:"debug"`
	Log      []logEntry    `json:"log"`
	Error    string        `json:"error"`
	Step     string        `json:"step"`
	Created  string        `json:"created"`
	Plan     *planView     `json:"plan"`
}

func decodeBody(t *testing.T, body []byte) testResponse {
	t.Helper()
	var out testResponse
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return out
}

func connectTo(t *testing.T, srvURL string, cam *fakeCam) testResponse {
	t.Helper()
	res, body := postJSON(t, srvURL+"/api/connect", `{"address":"`+cam.endpoint()+`","username":"admin","password":"`+testPassword+`"}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("connect status %d body %s", res.StatusCode, body)
	}
	if strings.Contains(string(body), testPassword) {
		t.Fatalf("password leaked: %s", body)
	}
	return decodeBody(t, body)
}

func TestConnectAutoplaysFirstProfile(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	app := newApp()
	dialer := &recordDial{}
	app.dial = dialer.dial
	srv := testServer(t, app)

	got := connectTo(t, srv.URL, cam)
	if got.Autoplay == nil || got.Autoplay.Token != "p1" || got.Autoplay.Error != "" || got.Autoplay.Empty {
		t.Fatalf("autoplay %+v", got.Autoplay)
	}
	if got.Stream == nil || got.Stream.Path != "/main" {
		t.Fatalf("stream %+v", got.Stream)
	}
	if n := cam.count("GetStreamUri"); n != 1 {
		t.Fatalf("GetStreamUri sent %d times", n)
	}
	if body := cam.lastBody("GetStreamUri"); !strings.Contains(body, ">p1<") {
		t.Fatalf("stream URI asked for another profile: %s", body)
	}

	// The page opens the viewer with no Play click. The viewer dials the
	// first profile's URI with the session login.
	res, err := http.Get(srv.URL + "/api/mse")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	targets := dialer.list()
	if len(targets) != 1 || !strings.HasSuffix(targets[0], "@127.0.0.1/main") {
		t.Fatalf("dial targets %v", targets)
	}

	// A later connect, as when another found camera is clicked, stops the
	// playing viewer and autoplays that camera's first profile.
	playing := newViewer()
	app.mu.Lock()
	app.viewer = playing
	app.mu.Unlock()
	other := newFakeCam(t, fakeProfile{Token: "q1", Name: "Other", URI: "rtsp://192.0.2.20/one"}, fakeProfile{Token: "q2", URI: "rtsp://192.0.2.20/two"})
	got = connectTo(t, srv.URL, other)
	if !playing.stopping() {
		t.Fatal("previous viewer was not stopped")
	}
	if got.Autoplay == nil || got.Autoplay.Token != "q1" || got.Stream == nil || got.Stream.Path != "/one" {
		t.Fatalf("second autoplay %+v stream %+v", got.Autoplay, got.Stream)
	}

	// Choosing another profile switches the stream to it.
	res2, body := postJSON(t, srv.URL+"/api/stream", `{"token":"q2","service":"http://www.onvif.org/ver20/media/wsdl"}`)
	if res2.StatusCode != http.StatusOK || decodeBody(t, body).Stream.Path != "/two" {
		t.Fatalf("profile switch %d %s", res2.StatusCode, body)
	}
}

func TestConnectEmptyProfilesDoesNotPlay(t *testing.T) {
	cam := newFakeCam(t)
	app := newApp()
	app.dial = refuseDial(t)
	srv := testServer(t, app)

	got := connectTo(t, srv.URL, cam)
	if got.Autoplay == nil || !got.Autoplay.Empty || !strings.Contains(got.Autoplay.Error, "no profiles") {
		t.Fatalf("autoplay %+v", got.Autoplay)
	}
	if got.Stream != nil {
		t.Fatalf("stream %+v", got.Stream)
	}
	if n := cam.count("GetStreamUri"); n != 0 {
		t.Fatalf("GetStreamUri sent %d times", n)
	}
	res, err := http.Get(srv.URL + "/api/mse")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("mse status %d", res.StatusCode)
	}
}

func TestConnectFirstProfileWithoutURIDoesNotSkip(t *testing.T) {
	profiles := twoProfiles()
	profiles[0].URI = ""
	cam := newFakeCam(t, profiles...)
	app := newApp()
	app.dial = refuseDial(t)
	srv := testServer(t, app)

	got := connectTo(t, srv.URL, cam)
	if got.Autoplay == nil || got.Autoplay.Token != "p1" || got.Autoplay.Step != "Stream" || !strings.Contains(got.Autoplay.Error, "empty stream URI") {
		t.Fatalf("autoplay %+v", got.Autoplay)
	}
	if got.Stream != nil {
		t.Fatalf("stream %+v", got.Stream)
	}
	if n := cam.count("GetStreamUri"); n != 1 {
		t.Fatalf("GetStreamUri sent %d times; the second profile must not be tried", n)
	}
}

func TestDeviceReadShowsResultsAndFaults(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	cam.password = testPassword
	cam.fault("GetScopes", "Scopes are not supported.")
	app := newApp()
	app.dial = refuseDial(t)
	srv := testServer(t, app)
	connectTo(t, srv.URL, cam)

	res, body := postJSON(t, srv.URL+"/api/tool", `{"group":"device","token":"","service":""}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d body %s", res.StatusCode, body)
	}
	if strings.Contains(string(body), testPassword) {
		t.Fatalf("password leaked: %s", body)
	}
	got := decodeBody(t, body)
	items := map[string]toolItem{}
	for _, item := range got.Tool.Items {
		items[item.Operation] = item
	}
	for _, op := range []string{"GetDeviceInformation", "GetSystemDateAndTime", "GetScopes", "GetUsers"} {
		if _, ok := items[op]; !ok {
			t.Fatalf("%s was not called: %+v", op, got.Tool.Items)
		}
	}
	if info := items["GetDeviceInformation"]; info.Error != "" || !strings.Contains(strings.Join(info.Lines, "\n"), "Model: Fake-1") {
		t.Fatalf("device information %+v", info)
	}
	if scopes := items["GetScopes"]; !strings.Contains(scopes.Error, "Scopes are not supported.") {
		t.Fatalf("scopes fault %+v", scopes)
	}
	if users := items["GetUsers"]; users.Error != "" || strings.Join(users.Lines, "|") != "admin: Administrator" {
		t.Fatalf("users %+v", users)
	}
	var logged bool
	for _, entry := range got.Log {
		if entry.Operation == "GetDeviceInformation" && strings.Contains(entry.Result, "Fake-1") {
			logged = true
		}
	}
	if !logged {
		t.Fatalf("call log has no result: %+v", got.Log)
	}
}

func TestEncoderUpdateKeepsToken(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	app := newApp()
	app.dial = refuseDial(t)
	srv := testServer(t, app)
	connectTo(t, srv.URL, cam)

	res, body := postJSON(t, srv.URL+"/api/encoder", `{"generation":1,"encoderToken":"enc1","confirm":true,"token":"p1","service":"http://www.onvif.org/ver20/media/wsdl","encoding":"H265","width":1280,"height":720,"frameRate":15,"bitrate":2048,"govLength":60}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d body %s", res.StatusCode, body)
	}
	set := cam.lastBody("SetVideoEncoderConfiguration")
	for _, needle := range []string{`token="enc1"`, `GovLength="60"`, ">1280<", ">720<", ">2048<", ">15<", ">H265<"} {
		if !strings.Contains(set, needle) {
			t.Fatalf("set body missing %s: %s", needle, set)
		}
	}
	got := decodeBody(t, body)
	if len(got.Profiles) != 2 || got.Profiles[0].Token != "p1" {
		t.Fatalf("profiles after refresh %+v", got.Profiles)
	}
	if n := cam.count("GetProfiles"); n < 3 {
		t.Fatalf("GetProfiles sent %d times; want connect, details, and refresh", n)
	}
}

func TestPTZMoveUsesCachedProfiles(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	app := newApp()
	app.dial = refuseDial(t)
	srv := testServer(t, app)
	connectTo(t, srv.URL, cam)

	res, body := postJSON(t, srv.URL+"/api/tool", `{"group":"ptz","token":"p1","service":"http://www.onvif.org/ver20/media/wsdl"}`)
	if res.StatusCode != http.StatusOK || !decodeBody(t, body).Tool.PTZ {
		t.Fatalf("ptz read %d %s", res.StatusCode, body)
	}
	before := cam.count("GetProfiles")
	res, body = postJSON(t, srv.URL+"/api/ptz", `{"token":"p1","service":"http://www.onvif.org/ver20/media/wsdl","command":"left"}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("move %d %s", res.StatusCode, body)
	}
	res, body = postJSON(t, srv.URL+"/api/ptz", `{"token":"p1","service":"http://www.onvif.org/ver20/media/wsdl","command":"stop"}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("stop %d %s", res.StatusCode, body)
	}
	if after := cam.count("GetProfiles"); after != before {
		t.Fatalf("a move sent GetProfiles: %d then %d", before, after)
	}
	if move := cam.lastBody("ContinuousMove"); !strings.Contains(move, `x="-0.5"`) || !strings.Contains(move, ">p1<") {
		t.Fatalf("move body %s", move)
	}
}

func TestMissingServiceIsAnError(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	app := newApp()
	app.dial = refuseDial(t)
	srv := testServer(t, app)
	connectTo(t, srv.URL, cam)

	res, body := postJSON(t, srv.URL+"/api/tool", `{"group":"imaging","token":"p1","service":"http://www.onvif.org/ver20/media/wsdl"}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d body %s", res.StatusCode, body)
	}
	if got := decodeBody(t, body).Tool; !strings.Contains(got.Error, "imaging service is not bound") {
		t.Fatalf("tool %+v", got)
	}
}

func TestDeleteNeedsConfirm(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	app := newApp()
	app.dial = refuseDial(t)
	srv := testServer(t, app)
	connectTo(t, srv.URL, cam)

	res, _ := postJSON(t, srv.URL+"/api/profile/delete", `{"token":"p2","service":"http://www.onvif.org/ver20/media/wsdl","confirm":false}`)
	if res.StatusCode != http.StatusBadRequest || cam.count("DeleteProfile") != 0 {
		t.Fatalf("unconfirmed delete status %d", res.StatusCode)
	}
	res, body := postJSON(t, srv.URL+"/api/profile/create", `{"name":"Extra","service":""}`)
	if res.StatusCode != http.StatusOK || decodeBody(t, body).Created != "new1" {
		t.Fatalf("create %d %s", res.StatusCode, body)
	}
	res, body = postJSON(t, srv.URL+"/api/profile/delete", `{"token":"new1","service":"http://www.onvif.org/ver20/media/wsdl","confirm":true}`)
	if res.StatusCode != http.StatusOK || len(decodeBody(t, body).Profiles) != 2 {
		t.Fatalf("delete %d %s", res.StatusCode, body)
	}
}

func TestDebugLogKeepsFaultAndHidesPassword(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	cam.loginOnly = true
	cam.password = testPassword
	cam.fault("GetDNS", "DNS is not supported.")
	app := newApp()
	app.dial = refuseDial(t)
	srv := testServer(t, app)
	wire.clear()
	connectTo(t, srv.URL, cam)
	postJSON(t, srv.URL+"/api/tool", `{"group":"network","token":"","service":""}`)
	postJSON(t, srv.URL+"/api/tool", `{"group":"device","token":"","service":""}`)

	if body := cam.lastBody("GetDNS"); !strings.Contains(body, "#PasswordDigest") || strings.Contains(body, testPassword) {
		t.Fatalf("the fake camera did not get the PasswordDigest login: %s", body)
	}

	res, err := http.Get(srv.URL + "/api/debug")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var raw strings.Builder
	got := struct {
		Debug []wireEntry `json:"debug"`
	}{}
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	enc, _ := json.Marshal(got)
	raw.Write(enc)
	if strings.Contains(raw.String(), testPassword) {
		t.Fatalf("password in debug log")
	}
	var fault, redacted bool
	for _, e := range got.Debug {
		if strings.Contains(e.Response, "DNS is not supported.") && strings.Contains(e.Response, "s:Fault") && strings.HasPrefix(e.Status, "400") && strings.Contains(e.Fault, "DNS is not supported.") {
			fault = true
		}
		if strings.Contains(e.Response, "REDACTED") {
			redacted = true
		}
	}
	if !fault {
		t.Fatalf("no fault entry in %d debug entries", len(got.Debug))
	}
	if !redacted {
		t.Fatal("the GetUsers password was not redacted in the debug log")
	}
	if len(got.Debug) > 1 && got.Debug[0].Time < got.Debug[len(got.Debug)-1].Time {
		t.Fatal("debug log is not newest first")
	}
}

func TestRedactXML(t *testing.T) {
	in := `<wsse:Password Type="...#PasswordText">s3cret</wsse:Password><tt:Password>x</tt:Password><tt:Uri>rtsp://admin:s3cret@10.0.0.2/live</tt:Uri>`
	out := redactXML(in, []string{"s3cret"})
	if strings.Contains(out, "s3cret") || strings.Contains(out, "admin:") || strings.Contains(out, ">x<") {
		t.Fatalf("redact %s", out)
	}
	if !strings.Contains(out, "rtsp://REDACTED@10.0.0.2/live") {
		t.Fatalf("redact %s", out)
	}
}

// The program must not offer calls that can take the camera off the LAN
// or change accounts and firmware.
func TestNoDangerousCalls(t *testing.T) {
	for _, file := range []string{"tools.go", "app.go", "page.html", "fullops.go"} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, op := range []string{"SetSystemFactoryDefault", "SystemReboot", "UpgradeSystemFirmware", "StartFirmwareUpgrade", "CreateUsers", "DeleteUsers", "SetUser", "SetNetworkInterfaces", "SetNetworkProtocols", "SetNetworkDefaultGateway", "SetDNS", "SetNTP", "SetHostname", "SetDiscoveryMode", "SetZeroConfiguration"} {
			if strings.Contains(string(src), op) {
				t.Fatalf("%s mentions %s", file, op)
			}
		}
	}
}

func TestPageHasSectionsDebugAndStageLogin(t *testing.T) {
	page, err := pageFS.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(page)
	// The page itself has no section buttons. The server renders them
	// for the connected camera.
	if strings.Contains(s, `data-section="`) || strings.Contains(s, `id="pane-`) {
		t.Fatal("page has a fixed row of sections")
	}
	for _, needle := range []string{`id="stage-login"`, `id="stage-password"`, "/api/debug", "/api/workspace", "/api/events", "autoplay(data)", `window.confirm(`, `id="tools-slot"`, `id="events-slot"`} {
		if !strings.Contains(s, needle) {
			t.Fatalf("page missing %s", needle)
		}
	}
	stage := s[strings.Index(s, `id="stage"`):strings.Index(s, `class="controls"`)]
	if !strings.Contains(stage, `id="stage-login"`) {
		t.Fatal("login card is not over the stage")
	}
	if strings.Index(s, `id="tools-slot"`) < strings.Index(s, `id="stage"`) {
		t.Fatal("tools sit above the stage")
	}

	all := buildPlan([]onvif.Service{
		{Namespace: namespaceDevice, XAddr: "http://cam/device"},
		{Namespace: onvif.NamespaceMedia2, XAddr: "http://cam/media2"},
		{Namespace: namespacePTZ, XAddr: "http://cam/ptz"},
		{Namespace: namespaceImaging, XAddr: "http://cam/imaging"},
		{Namespace: namespaceDeviceIO, XAddr: "http://cam/io"},
		{Namespace: namespaceEvents, XAddr: "http://cam/events"},
	})
	ws, err := renderWorkspace(all)
	if err != nil {
		t.Fatal(err)
	}
	w := string(ws)
	for _, tab := range []struct{ id, label string }{{"media2", "Media2"}, {"ptz", "PTZ"}, {"imaging", "Imaging"}, {"deviceio", "Device I/O"}, {"device", "Device"}, {"events", "Events"}} {
		if !strings.Contains(w, `data-section="`+tab.id+`"`) || !strings.Contains(w, `<span class="sr-name">`+tab.label+`</span>`) {
			t.Fatalf("section %s is missing", tab.label)
		}
	}
	if strings.Contains(w, `data-section="debug"`) {
		t.Fatal("Debug is not a camera service; it is not in the section list")
	}
	if strings.Contains(w, `data-section="network"`) {
		t.Fatal("Network is its own button; it belongs in Device")
	}
	device := w[strings.Index(w, `id="pane-device"`):strings.Index(w, `id="pane-debug"`)]
	if !strings.Contains(device, `data-read="network"`) {
		t.Fatal("network settings are not part of Device")
	}
	if strings.Index(w, `id="events"`) < 0 || strings.Index(w, `id="events"`) > strings.Index(w, `class="tools"`) {
		t.Fatal("event pane missing or below the tools")
	}
}

func TestEncoderGuardsAndReadback(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	a := newApp()
	a.dial = refuseDial(t)
	srv := testServer(t, a)
	connectTo(t, srv.URL, cam)
	req := encoderRequest{Token: "p1", Service: nsMedia2, Generation: 1, EncoderToken: "enc1", Confirm: true, Bitrate: 2048}
	send := func(r encoderRequest) string {
		t.Helper()
		data, _ := json.Marshal(r)
		res, body := postJSON(t, srv.URL+"/api/encoder", string(data))
		if res.StatusCode < 400 {
			t.Fatalf("unexpected success %+v", r)
		}
		return string(body)
	}
	for _, change := range []func(*encoderRequest){
		func(r *encoderRequest) { r.Generation++ },
		func(r *encoderRequest) { r.Confirm = false },
		func(r *encoderRequest) { r.EncoderToken = "enc2" },
		func(r *encoderRequest) { r.Width = 1280 },
		func(r *encoderRequest) { r.Width = 1920; r.Height = 720 },
		func(r *encoderRequest) { r.FrameRate = 24 },
		func(r *encoderRequest) { r.Encoding = "H264" },
		func(r *encoderRequest) { r.Bitrate = 8193 },
		func(r *encoderRequest) { r.GovLength = 301 },
	} {
		bad := req
		change(&bad)
		send(bad)
	}
	if cam.count("SetVideoEncoderConfiguration") != 0 {
		t.Fatal("unsafe encoder write")
	}
	cam.mu.Lock()
	cam.ignoreEncoder = true
	cam.mu.Unlock()
	if !strings.Contains(send(req), "readback") || cam.count("SetVideoEncoderConfiguration") != 1 {
		t.Fatal("missed silent write failure")
	}
}

func TestMediaEncoderIntegerRate(t *testing.T) {
	v := &encoderView{Encoding: "H264", FrameRate: 15}
	options := &encoderView{Encodings: []string{"H264"}, FrameRateMin: 1, FrameRateMax: 30}
	for _, fps := range []float64{25, 25.5, 31} {
		if (encoderRequest{FrameRate: fps}).supported(v, options, nil, false) != (fps == 25) {
			t.Errorf("fps %f", fps)
		}
	}
}

func TestMedia2ProfileWithoutConfigurations(t *testing.T) {
	profiles := twoProfiles()
	profiles[1].OmitConfigurations = true
	cam := newFakeCam(t, profiles[1], profiles[0])
	a := newApp()
	connectTo(t, testServer(t, a).URL, cam)
	for _, tc := range []struct {
		token string
		want  profileDetail
	}{
		{"p2", profileDetail{}},
		{"p1", profileDetail{VideoSource: "src1", VideoEncoder: "enc1", PTZConfig: "ptz-p1", PTZNode: "node1"}},
	} {
		p := onvif.Profile{Token: tc.token, Service: onvif.NamespaceMedia2}
		got, err := a.profileDetail(t.Context(), a.session, a.newRun("media"), p)
		if err != nil || got != tc.want {
			t.Errorf("profile %s: got %+v, %v, want %+v", tc.token, got, err, tc.want)
		}
	}
}
