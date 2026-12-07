package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/deepch/onvif"
	"github.com/deepch/onvif/svc/device"
	"github.com/deepch/vdk/format/rtspv2"
)

func testServer(t *testing.T, app *app) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(app.handler())
	t.Cleanup(srv.Close)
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
		`name="password"`,
		"Device address",
		"Username",
		"Password",
		"TLS verification off",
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
	app.dial = func(rtspv2.RTSPClientOptions) (*rtspv2.RTSPClient, error) {
		t.Fatal("RTSP was dialed")
		return nil, nil
	}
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

func TestMSEDialerGetsCredentialsResponseDoesNot(t *testing.T) {
	app := newApp()
	session, err := onvif.Open(onvif.Config{Endpoint: "http://127.0.0.1/onvif/device_service"})
	if err != nil {
		t.Fatal(err)
	}
	app.session = session
	app.stream = "rtsp://10.0.0.8/live"
	app.username = "admin"
	app.password = "pw-9f3c2a"
	app.insecure = true
	var got rtspv2.RTSPClientOptions
	app.dial = func(opt rtspv2.RTSPClientOptions) (*rtspv2.RTSPClient, error) {
		got = opt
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
	if !got.InsecureSkipVerify {
		t.Fatal("RTSP dial kept TLS verification on")
	}
	u, err := url.Parse(got.URL)
	if err != nil {
		t.Fatal(err)
	}
	pass, _ := u.User.Password()
	if u.User.Username() != "admin" || pass != "pw-9f3c2a" {
		t.Fatalf("dialer URL = %q", got.URL)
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
	return func(rtspv2.RTSPClientOptions) (*rtspv2.RTSPClient, error) {
		t.Fatal("RTSP was dialed")
		return nil, nil
	}
}
