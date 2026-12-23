package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/deepch/onvif"
	"github.com/deepch/onvif/svc/device"
	"github.com/deepch/vdk/format/rtsp"
)

func testServer(t *testing.T, app *app) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(app.handler())
	t.Cleanup(srv.Close)
	// close runs first: it ends the event streams and the pull goroutine.
	t.Cleanup(app.close)
	return srv
}

func postJSON(t *testing.T, url, body string) (*http.Response, []byte) {
	t.Helper()
	res, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	buf, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, buf
}

func TestIndexHasCredentialFields(t *testing.T) {
	srv := testServer(t, newApp())
	res, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d", res.StatusCode)
	}
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	page := string(body)
	for _, needle := range []string{
		`name="address"`,
		`name="username"`,
		`type="password"`,
		"Username",
		"Password",
		"/api/mse",
	} {
		if !strings.Contains(page, needle) {
			t.Fatalf("page missing %s", needle)
		}
	}
}

func TestConnectEmptyAddressDoesNotDial(t *testing.T) {
	app := newApp()
	app.open = func(onvif.Config) (*onvif.Session, error) {
		t.Fatal("Open was called")
		return nil, nil
	}
	app.dial = refuseDial(t)
	srv := testServer(t, app)
	res, body := postJSON(t, srv.URL+"/api/connect", `{"address":"  ","username":"operator","password":"pw-9f3c2a"}`)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d body %s", res.StatusCode, body)
	}
	if strings.Contains(string(body), "pw-9f3c2a") {
		t.Fatalf("password leaked: %s", body)
	}
}

func TestConnectHostUsesDeviceService(t *testing.T) {
	app := newApp()
	var got onvif.Config
	app.open = func(cfg onvif.Config) (*onvif.Session, error) {
		got = cfg
		return nil, errors.New("stop before connect")
	}
	app.dial = refuseDial(t)
	srv := testServer(t, app)
	res, body := postJSON(t, srv.URL+"/api/connect", `{"address":"10.1.2.3","username":"","password":"","insecure":true}`)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d body %s", res.StatusCode, body)
	}
	if got.Endpoint != "http://10.1.2.3/onvif/device_service" {
		t.Fatalf("endpoint %q", got.Endpoint)
	}
	if !got.TLS.InsecureSkipVerify {
		t.Fatal("TLS verification was not turned off")
	}
	if got.Username != "" || got.Password != "" {
		t.Fatal("empty credentials were not kept anonymous")
	}
}

func TestConnectFullURLUnchanged(t *testing.T) {
	app := newApp()
	var got onvif.Config
	app.open = func(cfg onvif.Config) (*onvif.Session, error) {
		got = cfg
		return nil, errors.New("stop before connect")
	}
	const endpoint = "https://cam.example/custom/device"
	srv := testServer(t, app)
	res, body := postJSON(t, srv.URL+"/api/connect", `{"address":"`+endpoint+`","username":"ada","password":"pw-9f3c2a"}`)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d body %s", res.StatusCode, body)
	}
	if got.Endpoint != endpoint {
		t.Fatalf("endpoint %q", got.Endpoint)
	}
	if got.TLS.InsecureSkipVerify {
		t.Fatal("TLS verification was turned off")
	}
	if got.Username != "ada" || got.Password != "pw-9f3c2a" {
		t.Fatal("credentials were not passed to Open")
	}
	if strings.Contains(string(body), "pw-9f3c2a") {
		t.Fatalf("password leaked: %s", body)
	}
}

func TestConnectRedactsPasswordFromErrors(t *testing.T) {
	app := newApp()
	app.open = func(cfg onvif.Config) (*onvif.Session, error) {
		return nil, errors.New("rejected " + cfg.Password)
	}
	srv := testServer(t, app)
	_, body := postJSON(t, srv.URL+"/api/connect", `{"address":"https://cam.example/onvif/device_service","password":"pw-9f3c2a"}`)
	if strings.Contains(string(body), "pw-9f3c2a") {
		t.Fatalf("password leaked: %s", body)
	}
	if !strings.Contains(string(body), "REDACTED") {
		t.Fatalf("log missing redaction: %s", body)
	}
}

func TestMSEWithoutSessionDoesNotDial(t *testing.T) {
	app := newApp()
	app.open = refuseOpen(t)
	app.dial = refuseDial(t)
	srv := testServer(t, app)
	res, err := http.Get(srv.URL + "/api/mse")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("status %d", res.StatusCode)
	}
	if res.StatusCode == http.StatusSwitchingProtocols {
		t.Fatal("websocket upgraded")
	}
}

func TestMSEBusyViewerDoesNotDial(t *testing.T) {
	app := newApp()
	session, err := onvif.Open(onvif.Config{Endpoint: "http://127.0.0.1/onvif/device_service"})
	if err != nil {
		t.Fatal(err)
	}
	app.session = session
	app.stream = "rtsp://127.0.0.1/live"
	app.viewer = newViewer()
	app.dial = refuseDial(t)
	srv := testServer(t, app)
	res, err := http.Get(srv.URL + "/api/mse")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestMSEDisablesAudio(t *testing.T) {
	app := newApp()
	session, err := onvif.Open(onvif.Config{Endpoint: "http://127.0.0.1/onvif/device_service"})
	if err != nil {
		t.Fatal(err)
	}
	app.session = session
	app.endpoint = "http://10.0.0.8/"
	app.stream = "rtsp://10.0.0.8/live"
	client := &rtsp.Client{}
	app.dial = func(string, time.Duration) (*rtsp.Client, error) {
		return client, nil
	}
	srv := testServer(t, app)
	res, err := http.Get(srv.URL + "/api/mse")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	if !client.DisableAudio {
		t.Fatal("DisableAudio was not set")
	}
}

func TestMSEDialerGetsCredentialsResponseDoesNot(t *testing.T) {
	app := newApp()
	session, err := onvif.Open(onvif.Config{Endpoint: "http://127.0.0.1/onvif/device_service"})
	if err != nil {
		t.Fatal(err)
	}
	app.session = session
	app.endpoint = "http://10.0.0.8/"
	app.stream = "rtsp://10.0.0.8/live"
	app.username = "admin"
	app.password = "pw-9f3c2a"
	var gotURL string
	var gotTimeout time.Duration
	app.dial = func(raw string, timeout time.Duration) (*rtsp.Client, error) {
		gotURL = raw
		gotTimeout = timeout
		return nil, errors.New("dial rejected")
	}
	srv := testServer(t, app)
	res, err := http.Get(srv.URL + "/api/mse")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "pw-9f3c2a") {
		t.Fatalf("password leaked: %s", body)
	}
	if gotTimeout != rtspDialTimeout {
		t.Fatalf("dial timeout %s", gotTimeout)
	}
	u, err := url.Parse(gotURL)
	if err != nil {
		t.Fatal(err)
	}
	pass, _ := u.User.Password()
	if u.User.Username() != "admin" || pass != "pw-9f3c2a" {
		t.Fatalf("dialer URL = %q", gotURL)
	}
	if u.Host != "10.0.0.8" || u.Path != "/live" {
		t.Fatalf("dialer URL = %q", gotURL)
	}
	stateRes, err := http.Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stateRes.Body.Close() })
	state, err := io.ReadAll(stateRes.Body)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(state), "pw-9f3c2a") {
		t.Fatalf("state leaked the password: %s", state)
	}
	if !strings.Contains(string(state), "rtsp://10.0.0.8/live") {
		t.Fatalf("state hid the stream URI: %s", state)
	}
}

func TestMSEWithoutStreamDoesNotDial(t *testing.T) {
	app := newApp()
	session, err := onvif.Open(onvif.Config{Endpoint: "http://127.0.0.1/onvif/device_service"})
	if err != nil {
		t.Fatal(err)
	}
	app.session = session
	app.dial = refuseDial(t)
	srv := testServer(t, app)
	res, err := http.Get(srv.URL + "/api/mse")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestStreamWithoutSessionDoesNotDial(t *testing.T) {
	app := newApp()
	app.open = refuseOpen(t)
	app.dial = refuseDial(t)
	srv := testServer(t, app)
	res, body := postJSON(t, srv.URL+"/api/stream", `{"token":"profile_1","service":"http://www.onvif.org/ver10/media/wsdl"}`)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("status %d body %s", res.StatusCode, body)
	}
}

func TestLogKeepsLastFifty(t *testing.T) {
	app := newApp()
	for i := 0; i < 60; i++ {
		app.record("Ping", time.Now(), nil, "pw-9f3c2a")
	}
	log := app.logCopy()
	if len(log) != 50 {
		t.Fatalf("log length %d", len(log))
	}
}

func TestDeviceResponsesMarshal(t *testing.T) {
	samples := []any{
		&device.GetSystemDateAndTimeResponse{},
		&device.GetDeviceInformationResponse{},
		&device.GetCapabilitiesResponse{},
	}
	for _, sample := range samples {
		if _, err := json.Marshal(sample); err != nil {
			t.Fatal(err)
		}
	}
}

func refuseOpen(t *testing.T) opener {
	t.Helper()
	return func(onvif.Config) (*onvif.Session, error) {
		t.Fatal("Open was called")
		return nil, nil
	}
}

func refuseDial(t *testing.T) dialFunc {
	t.Helper()
	return func(string, time.Duration) (*rtsp.Client, error) {
		t.Fatal("RTSP was dialed")
		return nil, nil
	}
}

func TestPageIsOneScreen(t *testing.T) {
	page, err := os.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(page)
	for _, needle := range []string{
		`class="fit"`,
		`id="poster"`,
		`id="sections-slot"`,
		`id="top-debug"`,
		`id="top-full"`,
		`id="profile-seg"`,
		`id="ptz-slot"`,
		`id="events-slot"`,
		`id="drawer"`,
		`class="fitmain"`,
	} {
		if !strings.Contains(s, needle) {
			t.Fatalf("page missing %s", needle)
		}
	}
	if strings.Contains(s, "password12") || strings.Contains(s, `type="password" value=`) {
		t.Fatal("page has a default password")
	}
	// The row of endpoint tiles is gone. Services are sections now.
	if strings.Contains(s, `id="endpoints"`) || strings.Contains(s, "renderEndpoints") {
		t.Fatal("page still has the endpoint tiles")
	}
	css, err := os.ReadFile("app.css")
	if err != nil {
		t.Fatal(err)
	}
	sheet := string(css)
	if !strings.Contains(sheet, "max-width: 1380px") || !strings.Contains(sheet, "16 / 9") || !strings.Contains(sheet, "overflow: hidden") {
		t.Fatal("one-screen stage rules are missing")
	}
}

func TestIndexShowsStatusAndLoginNextToCameras(t *testing.T) {
	srv := testServer(t, newApp())
	res, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	page := string(body)
	for _, needle := range []string{
		`id="chip-search"`,
		`id="chip-device"`,
		`id="chip-play"`,
		`id="search-status"`,
		`id="play-badge"`,
		"Audio off",
		`id="last-error"`,
		`id="call-log"`,
		`id="stream-shown"`,
		"Camera login",
		"<summary>Details</summary>",
	} {
		if !strings.Contains(page, needle) {
			t.Fatalf("page missing %s", needle)
		}
	}
	header := page[strings.Index(page, `<header`):strings.Index(page, `</header>`)]
	if strings.Contains(header, `type="password"`) {
		t.Fatal("password field is still in the header")
	}
	side := page[strings.Index(page, `<aside`):strings.Index(page, `</aside>`)]
	if !strings.Contains(side, `type="password"`) || !strings.Contains(side, `name="username"`) {
		t.Fatal("login is not next to the cameras")
	}
}

func TestConnectUnauthorizedNamesStep(t *testing.T) {
	app := newApp()
	app.open = func(onvif.Config) (*onvif.Session, error) {
		return nil, fmt.Errorf("%w: camera said no", onvif.ErrNotAuthorized)
	}
	srv := testServer(t, app)
	_, body := postJSON(t, srv.URL+"/api/connect", `{"address":"10.1.2.3","username":"ada","password":"pw-9f3c2a"}`)
	var got response
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Step != "Open" {
		t.Fatalf("step %q", got.Step)
	}
	if strings.Contains(string(body), "pw-9f3c2a") {
		t.Fatalf("password leaked: %s", body)
	}
}

func TestDisplayStreamDropsUserinfoAndQuery(t *testing.T) {
	uri, host, path := displayStream("rtsp://admin:pw-9f3c2a@10.0.0.8:554/live/ch1?user=admin&password=pw-9f3c2a")
	for _, s := range []string{uri, host, path} {
		if strings.Contains(s, "pw-9f3c2a") || strings.Contains(s, "admin") {
			t.Fatalf("display leaked credentials: %q %q %q", uri, host, path)
		}
	}
	if host != "10.0.0.8:554" || path != "/live/ch1?…" {
		t.Fatalf("host %q path %q", host, path)
	}
	if uri, _, _ := displayStream("::not a url"); uri != "" {
		t.Fatalf("unparsable URI shown: %q", uri)
	}
}

func TestStateHidesStreamUserinfo(t *testing.T) {
	app := newApp()
	app.stream = "rtsp://admin:pw-9f3c2a@10.0.0.8/live"
	srv := testServer(t, app)
	res, err := http.Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "pw-9f3c2a") {
		t.Fatalf("state leaked the password: %s", body)
	}
	if !strings.Contains(string(body), `"host":"10.0.0.8"`) || !strings.Contains(string(body), `"path":"/live"`) {
		t.Fatalf("state hid host or path: %s", body)
	}
}

func TestShortDuration(t *testing.T) {
	cases := map[time.Duration]string{
		1234567 * time.Microsecond: "1.235s",
		87400 * time.Microsecond:   "87ms",
		640123 * time.Nanosecond:   "640µs",
	}
	for d, want := range cases {
		if got := shortDuration(d); got != want {
			t.Fatalf("shortDuration(%s) = %q, want %q", d, got, want)
		}
	}
}
