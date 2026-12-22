package onvif

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deepch/onvif/internal/auth"
	"github.com/deepch/onvif/internal/scripted"
	"github.com/deepch/onvif/internal/soap"
	"github.com/deepch/onvif/svc/device"
	"github.com/deepch/onvif/svc/event"
)

func TestOpenRejectsBadEndpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("Open contacted the device")
	}))
	defer srv.Close()
	for _, endpoint := range []string{"", "192.0.2.1", "/onvif/device_service", "ftp://192.0.2.1/onvif", "http://"} {
		if _, err := Open(Config{Endpoint: endpoint}); err == nil {
			t.Fatalf("Open(%q) succeeded", endpoint)
		}
	}
	if _, err := Open(Config{Endpoint: "  " + srv.URL + "  "}); err != nil {
		t.Fatal(err)
	}
}

func TestOpenStoresEndpointWithoutDialing(t *testing.T) {
	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
	}))
	defer srv.Close()
	s, err := Open(Config{Endpoint: srv.URL + "/configured"})
	if err != nil {
		t.Fatal(err)
	}
	if hit {
		t.Fatal("Open contacted the device")
	}
	if s.endpoint != srv.URL+"/configured" {
		t.Fatalf("endpoint = %s", s.endpoint)
	}
	if s.tls.InsecureSkipVerify {
		t.Fatal("verification disabled")
	}
	tr := s.transport.HTTP.Transport.(*http.Transport)
	if tr.TLSClientConfig != nil && tr.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("transport skips verification")
	}
}

func TestConnectBindsAdvertisedServices(t *testing.T) {
	cam := newCamera(t, "ok")
	srv := httptest.NewServer(cam)
	defer srv.Close()
	cam.base = srv.URL

	s, err := Open(Config{Endpoint: srv.URL + "/configured"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	cam.mu.Lock()
	hits := append([]hit(nil), cam.hits...)
	cam.mu.Unlock()
	if len(hits) != 3 {
		t.Fatalf("calls = %+v", hits)
	}
	wantActions := []string{
		device.ActionGetSystemDateAndTime,
		device.ActionGetServices,
		device.ActionGetCapabilities,
	}
	for i, action := range wantActions {
		if hits[i].path != "/configured" || hits[i].action != action {
			t.Fatalf("call %d = %+v", i, hits[i])
		}
	}
	if !strings.Contains(hits[1].body, "<tds:IncludeCapability>true</tds:IncludeCapability>") {
		t.Fatalf("GetServices body = %s", hits[1].body)
	}
	if strings.Contains(hits[1].body, "Header") || hits[1].authorization != "" {
		t.Fatalf("GetServices carried authentication: %s", hits[1].body)
	}

	deviceNS := "http://www.onvif.org/ver10/device/wsdl"
	mediaNS := "http://www.onvif.org/ver10/media/wsdl"
	if addrOf(s, deviceNS) != srv.URL+"/advertised" {
		t.Fatalf("device URL = %q", addrOf(s, deviceNS))
	}
	if addrOf(s, mediaNS) != srv.URL+"/onvif/media" {
		t.Fatalf("media URL = %q", addrOf(s, mediaNS))
	}
	if _, ok := s.XAddr("http://www.onvif.org/ver20/media/wsdl"); ok {
		t.Fatal("bound a bad media2 XAddr")
	}
	if _, ok := s.XAddr("http://www.onvif.org/ver20/ptz/wsdl"); ok {
		t.Fatal("bound a relative XAddr")
	}
	if _, ok := s.XAddr("http://www.onvif.org/ver10/events/wsdl"); ok {
		t.Fatal("bound an empty XAddr")
	}
	if addrOf(s, "http://www.onvif.org/ver20/analytics/wsdl") != "http://192.0.2.1/onvif/analytics" {
		t.Fatalf("analytics URL = %q", addrOf(s, "http://www.onvif.org/ver20/analytics/wsdl"))
	}

	var box struct{ soap.Issues }
	if err := s.Call(ctx, actionOp("", mediaNS+"/GetProfiles"), struct{}{}, &box); err != nil {
		t.Fatal(err)
	}
	if err := s.Call(ctx, actionOp("", deviceNS+"/GetHostname"), struct{}{}, &box); err != nil {
		t.Fatal(err)
	}
	if err := s.Call(ctx, actionOp("", "http://www.onvif.org/ver20/ptz/wsdl/GetNodes"), struct{}{}, &box); err == nil {
		t.Fatal("unbound service was called")
	}
	cam.mu.Lock()
	defer cam.mu.Unlock()
	if cam.badPath != "" {
		t.Fatal(cam.badPath)
	}
	var paths []string
	for _, hit := range cam.hits {
		paths = append(paths, hit.path)
	}
	if len(cam.hits) < 5 || cam.hits[3].path != "/onvif/media" || cam.hits[4].path != "/advertised" {
		t.Fatalf("paths = %v", paths)
	}
}

func TestConnectHTTP401(t *testing.T) {
	assertAuthStop(t, "401")
}

func TestConnectNotAuthorizedFault(t *testing.T) {
	assertAuthStop(t, "fault")
}

func TestConnectOtherFaultIsNotSentinel(t *testing.T) {
	cam := newCamera(t, "other-fault")
	srv := httptest.NewServer(cam)
	defer srv.Close()
	cam.base = srv.URL
	s, err := Open(Config{Endpoint: srv.URL + "/configured"})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Connect(context.Background())
	if err == nil || errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("error = %v", err)
	}
	cam.mu.Lock()
	defer cam.mu.Unlock()
	if len(cam.hits) != 1 || cam.hits[0].action != device.ActionGetSystemDateAndTime {
		t.Fatalf("calls = %+v", cam.hits)
	}
}

func TestConnectDoesNotRetryGetServices(t *testing.T) {
	cam := newCamera(t, "services-500")
	srv := httptest.NewServer(cam)
	defer srv.Close()
	cam.base = srv.URL
	s, err := Open(Config{Endpoint: srv.URL + "/configured"})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Connect(context.Background())
	if err == nil || errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("error = %v", err)
	}
	cam.mu.Lock()
	defer cam.mu.Unlock()
	if len(cam.hits) != 2 {
		t.Fatalf("calls = %+v", cam.hits)
	}
	if cam.hits[1].action != device.ActionGetServices {
		t.Fatalf("second call = %+v", cam.hits[1])
	}
	if len(s.Services()) != 0 {
		t.Fatalf("bound %+v", s.Services())
	}
}

func TestConnectDoesNotBindWhenCapabilitiesFail(t *testing.T) {
	cam := newCamera(t, "capabilities-500")
	srv := httptest.NewServer(cam)
	defer srv.Close()
	cam.base = srv.URL
	s, err := Open(Config{Endpoint: srv.URL + "/configured"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Connect(context.Background()); err == nil {
		t.Fatal("Connect succeeded")
	}
	if len(s.Services()) != 0 {
		t.Fatalf("bound %+v", s.Services())
	}
	cam.mu.Lock()
	defer cam.mu.Unlock()
	if len(cam.hits) != 3 || cam.hits[2].action != device.ActionGetCapabilities {
		t.Fatalf("calls = %+v", cam.hits)
	}
}

func TestConnectVerifiesTLS(t *testing.T) {
	cam := newCamera(t, "ok")
	srv := httptest.NewTLSServer(cam)
	defer srv.Close()
	cam.base = srv.URL

	s, err := Open(Config{Endpoint: srv.URL + "/configured"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Connect(context.Background()); err == nil || errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("error = %v", err)
	}

	insecure, err := Open(Config{
		Endpoint: srv.URL + "/configured",
		TLS:      TLSConfig{InsecureSkipVerify: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	tr := insecure.transport.HTTP.Transport.(*http.Transport)
	if tr.TLSClientConfig == nil || !tr.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("InsecureSkipVerify was not applied")
	}
	if err := insecure.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if insecure.tls.InsecureSkipVerify != true {
		t.Fatal("session dropped the TLS config")
	}

	authed, err := Open(Config{
		Endpoint: srv.URL + "/configured",
		TLS:      TLSConfig{InsecureSkipVerify: true},
		Username: "admin",
		Password: "secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	base, ok := authed.client.Transport.(*http.Transport)
	if !ok || base.TLSClientConfig == nil || !base.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("credentials dropped the TLS config")
	}
}

func TestConnectDoesNotRetryGetServicesAfterAuth(t *testing.T) {
	var (
		mu   sync.Mutex
		hits []hit
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readRequest(t, r)
		action := actionOf(t, r)
		mu.Lock()
		hits = append(hits, hit{action: action, body: body, authorization: r.Header.Get("Authorization")})
		n := len(hits)
		mu.Unlock()
		if n == 1 || action == device.ActionGetServices {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		writeEnvelope(w, timeResponse(time.Date(2026, 12, 7, 1, 2, 3, 0, time.UTC)))
	}))
	defer srv.Close()

	s, err := Open(Config{Endpoint: srv.URL + "/configured", Username: "admin", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Connect(context.Background())
	if !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("error = %v", err)
	}
	mu.Lock()
	got := append([]hit(nil), hits...)
	mu.Unlock()
	// The time call, then GetServices once with each mode the ladder may
	// use over plain HTTP. Connect does not send GetServices again.
	if len(got) != 4 {
		t.Fatalf("calls = %d %+v", len(got), got)
	}
	if strings.Contains(got[0].body, "UsernameToken") {
		t.Fatal("first call sent a UsernameToken")
	}
	if got[1].action != device.ActionGetSystemDateAndTime || !strings.Contains(got[1].body, "PasswordDigest") {
		t.Fatalf("time retry = %+v", got[1])
	}
	if got[2].action != device.ActionGetServices || !strings.Contains(got[2].body, "PasswordDigest") {
		t.Fatalf("GetServices = %+v", got[2])
	}
	if got[3].action != device.ActionGetServices || strings.Contains(got[3].body, "UsernameToken") || got[3].authorization != "" {
		t.Fatalf("digest probe = %+v", got[3])
	}
	for _, call := range got {
		if strings.Contains(call.body, "PasswordText") || strings.HasPrefix(call.authorization, "Basic ") {
			t.Fatalf("cleartext over plain HTTP: %+v", call)
		}
	}
}

func TestConnectAnonymousOmitsUsernameToken(t *testing.T) {
	cam := newCamera(t, "ok")
	srv := httptest.NewServer(cam)
	defer srv.Close()
	cam.base = srv.URL
	s, err := Open(Config{Endpoint: srv.URL + "/configured"})
	if err != nil {
		t.Fatal(err)
	}
	if s.auth != nil {
		t.Fatal("empty credentials created an auth client")
	}
	if err := s.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	cam.mu.Lock()
	defer cam.mu.Unlock()
	if len(cam.hits) != 3 {
		t.Fatalf("calls = %+v", cam.hits)
	}
	for i, hit := range cam.hits {
		if strings.Contains(hit.body, "UsernameToken") || hit.authorization != "" {
			t.Fatalf("call %d carried authentication: %+v", i, hit)
		}
	}
}

func TestConnectDigestAfterUnauthorized(t *testing.T) {
	const (
		user   = "admin"
		pass   = "secret"
		realm  = "onvif"
		nonce  = "nonce-1"
		opaque = "opaque-1"
	)
	challenge := `Digest realm="` + realm + `", qop="auth", nonce="` + nonce + `", algorithm=MD5, opaque="` + opaque + `"`
	var (
		mu   sync.Mutex
		hits []hit
		base string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readRequest(t, r)
		action := actionOf(t, r)
		authz := r.Header.Get("Authorization")
		mu.Lock()
		hits = append(hits, hit{path: r.URL.Path, action: action, body: body, authorization: authz})
		n := len(hits)
		root := base
		mu.Unlock()
		if strings.Contains(body, "UsernameToken") {
			w.Header().Set("WWW-Authenticate", challenge)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if strings.HasPrefix(authz, "Digest ") {
			if !digestMatches(authz, user, pass, realm, nonce) {
				t.Errorf("digest Authorization = %s", authz)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			writeAction(w, action, root)
			return
		}
		if n == 1 && action == device.ActionGetSystemDateAndTime {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		t.Errorf("unexpected request %d %s auth=%q", n, action, authz)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	mu.Lock()
	base = srv.URL
	mu.Unlock()

	s, err := Open(Config{Endpoint: srv.URL + "/configured", Username: user, Password: pass})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.auth == nil {
		t.Fatal("auth client is missing")
	}
	if s.auth.Remembered() != auth.ModeHTTPDigest {
		t.Fatalf("remembered = %q", s.auth.Remembered())
	}
	mu.Lock()
	got := append([]hit(nil), hits...)
	mu.Unlock()
	// HTTP Digest answered the time call that PasswordDigest failed with
	// no device clock. With the clock known, the next call tries
	// PasswordDigest once more before it settles on HTTP Digest.
	if len(got) != 6 {
		t.Fatalf("calls = %d %+v", len(got), got)
	}
	if got[0].action != device.ActionGetSystemDateAndTime || got[0].authorization != "" || strings.Contains(got[0].body, "UsernameToken") {
		t.Fatalf("first call = %+v", got[0])
	}
	if got[1].action != device.ActionGetSystemDateAndTime || !strings.Contains(got[1].body, "PasswordDigest") || got[1].authorization != "" {
		t.Fatalf("password digest call = %+v", got[1])
	}
	if strings.Contains(got[1].body, pass) {
		t.Fatal("password digest body contains the password")
	}
	if got[3].action != device.ActionGetServices || !strings.Contains(got[3].body, "PasswordDigest") {
		t.Fatalf("climb back = %+v", got[3])
	}
	for i, want := range map[int]string{2: device.ActionGetSystemDateAndTime, 4: device.ActionGetServices, 5: device.ActionGetCapabilities} {
		call := got[i]
		if call.action != want || !strings.HasPrefix(call.authorization, "Digest ") || strings.Contains(call.body, "UsernameToken") {
			t.Fatalf("call %d = %+v", i, call)
		}
		if !digestMatches(call.authorization, user, pass, realm, nonce) {
			t.Fatalf("call %d digest = %s", i, call.authorization)
		}
	}
	if !strings.Contains(got[4].body, "<tds:IncludeCapability>true</tds:IncludeCapability>") {
		t.Fatalf("GetServices body = %s", got[4].body)
	}
	if addrOf(s, "http://www.onvif.org/ver10/media/wsdl") != srv.URL+"/onvif/media" {
		t.Fatalf("media URL = %q", addrOf(s, "http://www.onvif.org/ver10/media/wsdl"))
	}
}

func TestConnectNotAuthorizedFaultRunsLadder(t *testing.T) {
	var (
		mu   sync.Mutex
		hits []hit
		base string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readRequest(t, r)
		action := actionOf(t, r)
		mu.Lock()
		hits = append(hits, hit{action: action, body: body, authorization: r.Header.Get("Authorization")})
		n := len(hits)
		root := base
		mu.Unlock()
		if n == 1 {
			writeFault(w, http.StatusOK, "NotAuthorized")
			return
		}
		writeAction(w, action, root)
	}))
	defer srv.Close()
	mu.Lock()
	base = srv.URL
	mu.Unlock()

	s, err := Open(Config{Endpoint: srv.URL + "/configured", Username: "admin", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.auth == nil || s.auth.Remembered() != auth.ModePasswordDigest {
		t.Fatal("password digest was not remembered")
	}
	mu.Lock()
	got := append([]hit(nil), hits...)
	mu.Unlock()
	if len(got) != 4 {
		t.Fatalf("calls = %d %+v", len(got), got)
	}
	if strings.Contains(got[0].body, "UsernameToken") || got[0].authorization != "" {
		t.Fatalf("first call carried authentication: %+v", got[0])
	}
	if !strings.Contains(got[1].body, "PasswordDigest") {
		t.Fatalf("second call = %s", got[1].body)
	}
}

func TestProfilesHTTP401UsesStoredCredentials(t *testing.T) {
	const (
		user = "admin"
		pass = "secret"
	)
	var (
		mu   sync.Mutex
		hits []hit
		base string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readRequest(t, r)
		action := actionOf(t, r)
		mu.Lock()
		hits = append(hits, hit{action: action, body: body, authorization: r.Header.Get("Authorization")})
		root := base
		mu.Unlock()
		if strings.HasSuffix(action, "/GetProfiles") && !strings.Contains(body, "PasswordDigest") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		writeAction(w, action, root)
	}))
	defer srv.Close()
	mu.Lock()
	base = srv.URL
	mu.Unlock()

	s, err := Open(Config{Endpoint: srv.URL + "/configured", Username: user, Password: pass})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The anonymous time call answered; Connect asked once more with the
	// credentials, so the clock comes from an authenticated answer.
	if s.auth == nil || s.auth.Remembered() != auth.ModePasswordDigest || !s.authEnabled() {
		t.Fatal("Connect did not read the clock with authentication")
	}
	list, err := s.Profiles(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if list.Service != NamespaceMedia || len(list.Profiles) != 0 {
		t.Fatalf("profiles = %+v", list)
	}
	if s.auth.Remembered() != auth.ModePasswordDigest || !s.authEnabled() {
		t.Fatal("profile 401 did not keep password digest")
	}
	mu.Lock()
	got := append([]hit(nil), hits...)
	mu.Unlock()
	var profiles []hit
	for _, call := range got {
		if strings.HasSuffix(call.action, "/GetProfiles") {
			profiles = append(profiles, call)
		}
	}
	if len(profiles) != 1 {
		t.Fatalf("GetProfiles calls = %+v", profiles)
	}
	if !strings.Contains(profiles[0].body, "PasswordDigest") || strings.Contains(profiles[0].body, pass) {
		t.Fatalf("profile call = %s", profiles[0].body)
	}
}

func TestConnectPasswordDigestUsesDeviceTime(t *testing.T) {
	const (
		user = "admin"
		pass = "secret"
	)
	when := time.Date(2000, 1, 2, 3, 4, 5, 0, time.UTC)
	var (
		mu   sync.Mutex
		hits []hit
		base string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readRequest(t, r)
		action := actionOf(t, r)
		mu.Lock()
		hits = append(hits, hit{path: r.URL.Path, action: action, body: body, authorization: r.Header.Get("Authorization")})
		n := len(hits)
		root := base
		mu.Unlock()
		if n == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if action == device.ActionGetSystemDateAndTime {
			writeEnvelope(w, timeResponse(when))
			return
		}
		writeAction(w, action, root)
	}))
	defer srv.Close()
	mu.Lock()
	base = srv.URL
	mu.Unlock()

	s, err := Open(Config{Endpoint: srv.URL + "/configured", Username: user, Password: pass})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.auth.Remembered() != auth.ModePasswordDigest {
		t.Fatalf("remembered = %q", s.auth.Remembered())
	}
	mu.Lock()
	got := append([]hit(nil), hits...)
	mu.Unlock()
	if len(got) != 4 {
		t.Fatalf("calls = %d %+v", len(got), got)
	}
	if got[0].authorization != "" || strings.Contains(got[0].body, "UsernameToken") {
		t.Fatalf("first call carried authentication: %+v", got[0])
	}
	if !strings.Contains(got[1].body, "PasswordDigest") {
		t.Fatalf("second call = %s", got[1].body)
	}
	for _, call := range got[2:] {
		created := elementText(call.body, "Created")
		stamp, err := time.Parse(time.RFC3339, created)
		if err != nil {
			t.Fatalf("Created %q: %v", created, err)
		}
		if stamp.Before(when) || stamp.After(when.Add(2*time.Second)) {
			t.Fatalf("Created = %s, want %s", created, when.Format(time.RFC3339))
		}
		if strings.Contains(call.body, pass) {
			t.Fatal("request contains the password")
		}
	}
}

func TestConnectLadderExhausted(t *testing.T) {
	const (
		user = "admin"
		pass = "secret"
	)
	var (
		mu   sync.Mutex
		hits []hit
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readRequest(t, r)
		action := actionOf(t, r)
		mu.Lock()
		hits = append(hits, hit{path: r.URL.Path, action: action, body: body, authorization: r.Header.Get("Authorization")})
		mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	s, err := Open(Config{Endpoint: srv.URL + "/configured", Username: user, Password: pass})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Connect(context.Background())
	if !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("error = %v", err)
	}
	mu.Lock()
	got := append([]hit(nil), hits...)
	mu.Unlock()
	// Over plain HTTP the ladder ends after PasswordDigest and the HTTP
	// Digest probe. PasswordText and HTTP Basic are not tried.
	if len(got) != 3 {
		t.Fatalf("calls = %d %+v", len(got), got)
	}
	if got[0].action != device.ActionGetSystemDateAndTime || got[0].authorization != "" || strings.Contains(got[0].body, "UsernameToken") {
		t.Fatalf("first call = %+v", got[0])
	}
	if !strings.Contains(got[1].body, "PasswordDigest") || got[1].authorization != "" {
		t.Fatalf("password digest call = %+v", got[1])
	}
	if got[2].authorization != "" || strings.Contains(got[2].body, "UsernameToken") {
		t.Fatalf("digest probe = %+v", got[2])
	}
	for _, call := range got {
		if call.action != device.ActionGetSystemDateAndTime {
			t.Fatalf("call after the time ladder: %+v", call)
		}
	}
	if len(s.Services()) != 0 {
		t.Fatalf("bound %+v", s.Services())
	}
}

func TestServicesNilBeforeConnect(t *testing.T) {
	rec := recordScripted(t)
	if rec.session.Services() != nil {
		t.Fatalf("services = %+v", rec.session.Services())
	}
	var nilSession *Session
	if nilSession.Services() != nil {
		t.Fatal("nil session returned services")
	}
	if urls := rec.urls(); len(urls) != 0 {
		t.Fatalf("requests = %v", urls)
	}
}

func TestServicesReturnsAdvertisedMedia(t *testing.T) {
	rec := recordScripted(t)
	if err := rec.session.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	// GetServices lists the media services; GetCapabilities adds the
	// device service it did not list.
	got := rec.session.Services()
	want := []Service{
		{Namespace: NamespaceDevice, XAddr: rec.base + scripted.DevicePath},
		{Namespace: scripted.MediaNamespace, XAddr: rec.base + scripted.MediaPath},
		{Namespace: scripted.Media2Namespace, XAddr: rec.base + scripted.Media2Path},
	}
	if len(got) != len(want) {
		t.Fatalf("services = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("services = %+v", got)
		}
	}
	got[1].XAddr = "changed"
	again := rec.session.Services()
	if again[1].XAddr != want[1].XAddr {
		t.Fatalf("Services returned its stored address: %+v", again)
	}
}

func TestCallEmptyEndpointUsesOpenURL(t *testing.T) {
	rec := recordScripted(t)
	resp, err := device.GetSystemDateAndTime(context.Background(), rec.session, device.GetSystemDateAndTimeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	got := time.Date(
		resp.SystemDateAndTime.UTCDateTime.Date.Year,
		time.Month(resp.SystemDateAndTime.UTCDateTime.Date.Month),
		resp.SystemDateAndTime.UTCDateTime.Date.Day,
		resp.SystemDateAndTime.UTCDateTime.Time.Hour,
		resp.SystemDateAndTime.UTCDateTime.Time.Minute,
		resp.SystemDateAndTime.UTCDateTime.Time.Second,
		0,
		time.UTC,
	)
	if !got.Equal(scripted.FixedUTC()) {
		t.Fatalf("time = %s", got)
	}
	urls := rec.urls()
	if len(urls) != 1 || urls[0] != rec.endpoint {
		t.Fatalf("requests = %v, want %s", urls, rec.endpoint)
	}
	if rec.session.Services() != nil {
		t.Fatal("GetSystemDateAndTime bound services")
	}
}

func TestCallExplicitEndpoint(t *testing.T) {
	rec := recordScripted(t)
	if err := rec.session.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	before := len(rec.urls())
	explicit := rec.base + "/explicit-endpoint"
	var box struct{ soap.Issues }
	if err := rec.session.Call(context.Background(), actionOp(explicit, device.ActionGetSystemDateAndTime), device.GetSystemDateAndTimeRequest{}, &box); err != nil {
		t.Fatal(err)
	}
	urls := rec.urls()
	if len(urls) != before+1 || urls[len(urls)-1] != explicit {
		t.Fatalf("requests = %v, want %s", urls[before:], explicit)
	}
	if strings.Contains(urls[len(urls)-1], "media_service") {
		t.Fatalf("endpoint rewritten: %s", urls[len(urls)-1])
	}
}

func TestCallUnboundNamespaceSendsNoHTTP(t *testing.T) {
	rec := recordScripted(t)
	if err := rec.session.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	before := rec.urls()
	var box struct{ soap.Issues }
	err := rec.session.Call(context.Background(), actionOp("", "http://www.onvif.org/ver20/ptz/wsdl/GetNodes"), struct{}{}, &box)
	if !errors.Is(err, ErrNoService) || !strings.Contains(err.Error(), "http://www.onvif.org/ver20/ptz/wsdl") {
		t.Fatalf("error = %v", err)
	}
	urls := rec.urls()
	if len(urls) != len(before) {
		t.Fatalf("requests = %v, before = %v", urls, before)
	}
}

func TestRouteEventPortTypeUsesEventsXAddr(t *testing.T) {
	const xaddr = "http://192.0.2.9/onvif/event_service"
	unbound := &Session{}
	_, err := unbound.route(event.OpCreatePullPointSubscription)
	if !errors.Is(err, ErrNoService) || !strings.Contains(err.Error(), NamespaceEvents) {
		t.Fatalf("error = %v", err)
	}
	if strings.Contains(err.Error(), "EventPortType") {
		t.Fatalf("error = %v", err)
	}

	s := &Session{services: []Service{{Namespace: NamespaceEvents, XAddr: xaddr}}}
	for _, op := range []Operation{
		event.OpCreatePullPointSubscription,
		event.OpPullMessages,
		event.OpRenew,
	} {
		got, err := s.route(op)
		if err != nil {
			t.Fatalf("%s: %v", op.Name, err)
		}
		if got.Endpoint != xaddr {
			t.Fatalf("%s routed to %q", op.Name, got.Endpoint)
		}
	}
}

func TestNilSessionCall(t *testing.T) {
	var session *Session
	var box struct{ soap.Issues }
	if err := session.Call(context.Background(), actionOp("", device.ActionGetSystemDateAndTime), device.GetSystemDateAndTimeRequest{}, &box); err == nil {
		t.Fatal("nil session call succeeded")
	}
}

func TestSessionIsCallerForMediaAndSubscription(t *testing.T) {
	rec := recordScripted(t)
	if err := rec.session.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := NewMedia(rec.session, rec.session.Services()); err != nil {
		t.Fatal(err)
	}
	if _, err := NewSubscription(rec.session, SubscriptionConfig{Endpoint: rec.endpoint}); err != nil {
		t.Fatal(err)
	}
}

type recordedSession struct {
	session  *Session
	base     string
	endpoint string

	mu   sync.Mutex
	hits []string
}

func (r *recordedSession) urls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.hits...)
}

func recordScripted(t *testing.T) *recordedSession {
	t.Helper()
	srv := scripted.New()
	t.Cleanup(srv.Close)
	endpoint := srv.URL + "/configured"
	s, err := Open(Config{Endpoint: endpoint})
	if err != nil {
		t.Fatal(err)
	}
	rec := &recordedSession{session: s, base: srv.URL, endpoint: endpoint}
	base := s.transport.HTTP.Transport
	if base == nil {
		t.Fatal("nil transport")
	}
	s.transport.HTTP.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		rec.mu.Lock()
		rec.hits = append(rec.hits, r.URL.String())
		rec.mu.Unlock()
		return base.RoundTrip(r)
	})
	return rec
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func assertAuthStop(t *testing.T, mode string) {
	t.Helper()
	cam := newCamera(t, mode)
	srv := httptest.NewServer(cam)
	defer srv.Close()
	cam.base = srv.URL
	s, err := Open(Config{Endpoint: srv.URL + "/configured"})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Connect(context.Background())
	if !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("error = %v", err)
	}
	cam.mu.Lock()
	defer cam.mu.Unlock()
	if len(cam.hits) != 1 || cam.hits[0].action != device.ActionGetSystemDateAndTime {
		t.Fatalf("calls = %+v", cam.hits)
	}
	if strings.Contains(cam.hits[0].body, "UsernameToken") || cam.hits[0].authorization != "" {
		t.Fatalf("anonymous call carried authentication: %+v", cam.hits[0])
	}
}

type hit struct {
	path          string
	action        string
	body          string
	authorization string
}

type camera struct {
	t       *testing.T
	mode    string
	base    string
	mu      sync.Mutex
	hits    []hit
	badPath string
}

func newCamera(t *testing.T, mode string) *camera {
	t.Helper()
	return &camera{t: t, mode: mode}
}

func (c *camera) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		c.t.Errorf("read: %v", err)
		http.Error(w, "read", http.StatusInternalServerError)
		return
	}
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	action := params["action"]
	if err != nil || mediaType != "application/soap+xml" || action == "" {
		c.t.Errorf("content type %q: %v", r.Header.Get("Content-Type"), err)
	}
	if r.Method != http.MethodPost {
		c.t.Errorf("method %s", r.Method)
	}
	if strings.Contains(r.URL.Path, "media_service") || strings.Contains(action, "Subscribe") || strings.Contains(action, "PullMessages") || strings.Contains(action, "CreatePullPoint") {
		c.mu.Lock()
		c.badPath = r.URL.Path + " " + action
		c.mu.Unlock()
	}
	c.mu.Lock()
	c.hits = append(c.hits, hit{
		path:          r.URL.Path,
		action:        action,
		body:          string(body),
		authorization: r.Header.Get("Authorization"),
	})
	n := len(c.hits)
	base := c.base
	mode := c.mode
	c.mu.Unlock()

	switch mode {
	case "401":
		w.WriteHeader(http.StatusUnauthorized)
		return
	case "fault":
		writeFault(w, http.StatusOK, "NotAuthorized")
		return
	case "other-fault":
		writeFault(w, http.StatusInternalServerError, "ActionNotSupported")
		return
	case "services-500":
		if n == 2 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
	case "capabilities-500":
		if n == 3 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
	}
	writeAction(w, action, base)
}

func servicesXML(base string) string {
	return `<tds:GetServicesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema">` +
		serviceXML("http://www.onvif.org/ver10/device/wsdl", base+"/advertised") +
		serviceXML("http://www.onvif.org/ver10/device/wsdl", "http://192.0.2.1/other") +
		serviceXML("http://www.onvif.org/ver10/media/wsdl", base+"/onvif/media") +
		serviceXML("http://www.onvif.org/ver20/media/wsdl", "not-a-url") +
		serviceXML("http://www.onvif.org/ver20/ptz/wsdl", "/onvif/media_service") +
		serviceXML("http://www.onvif.org/ver10/events/wsdl", "") +
		serviceXML("http://www.onvif.org/ver20/analytics/wsdl", "http://192.0.2.1/onvif/analytics") +
		`</tds:GetServicesResponse>`
}

func serviceXML(namespace, xaddr string) string {
	return `<tds:Service><tds:Namespace>` + namespace + `</tds:Namespace><tds:XAddr>` + xaddr + `</tds:XAddr>` +
		`<tds:Version><tt:Major>2</tt:Major><tt:Minor>1</tt:Minor></tds:Version></tds:Service>`
}

func readRequest(t *testing.T, r *http.Request) string {
	t.Helper()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Errorf("read: %v", err)
		return ""
	}
	return string(body)
}

func actionOf(t *testing.T, r *http.Request) string {
	t.Helper()
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/soap+xml" || params["action"] == "" {
		t.Errorf("content type %q: %v", r.Header.Get("Content-Type"), err)
	}
	if r.Method != http.MethodPost {
		t.Errorf("method %s", r.Method)
	}
	return params["action"]
}

func writeAction(w http.ResponseWriter, action, base string) {
	switch action {
	case device.ActionGetSystemDateAndTime:
		writeEnvelope(w, timeResponse(time.Date(2026, 12, 7, 1, 2, 3, 0, time.UTC)))
	case device.ActionGetServices:
		writeEnvelope(w, servicesXML(base))
	case device.ActionGetCapabilities:
		writeEnvelope(w, capabilitiesXML(base))
	default:
		writeEnvelope(w, replyFor(action[strings.LastIndexByte(action, '/')+1:]))
	}
}

func timeResponse(when time.Time) string {
	when = when.UTC()
	return fmt.Sprintf(`<tds:GetSystemDateAndTimeResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema">`+
		`<tds:SystemDateAndTime><tt:DateTimeType>NTP</tt:DateTimeType><tt:DaylightSavings>false</tt:DaylightSavings>`+
		`<tt:UTCDateTime><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time>`+
		`<tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tt:UTCDateTime>`+
		`</tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse>`,
		when.Hour(), when.Minute(), when.Second(), when.Year(), int(when.Month()), when.Day())
}

func capabilitiesXML(base string) string {
	return `<tds:GetCapabilitiesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema">` +
		`<tds:Capabilities><tt:Device><tt:XAddr>` + base + `/advertised</tt:XAddr></tt:Device>` +
		`<tt:Media><tt:XAddr>` + base + `/onvif/media</tt:XAddr><tt:StreamingCapabilities><tt:RTPMulticast>false</tt:RTPMulticast></tt:StreamingCapabilities></tt:Media>` +
		`<tt:System><tt:DiscoveryResolve>true</tt:DiscoveryResolve><tt:SupportedVersions><tt:Major>21</tt:Major><tt:Minor>12</tt:Minor></tt:SupportedVersions></tt:System>` +
		`</tds:Capabilities></tds:GetCapabilitiesResponse>`
}

func digestMatches(header, user, pass, realm, nonce string) bool {
	params, ok := digestParams(header)
	if !ok || params["username"] != user || params["realm"] != realm || params["nonce"] != nonce {
		return false
	}
	if !strings.EqualFold(params["algorithm"], "MD5") || params["qop"] != "auth" {
		return false
	}
	if strings.Contains(header, pass) {
		return false
	}
	sum, err := auth.HTTPDigestResponse("MD5", user, realm, pass, nonce, params["nc"], params["cnonce"], "auth", http.MethodPost, params["uri"])
	return err == nil && params["response"] == sum
}

func digestParams(header string) (map[string]string, bool) {
	const prefix = "Digest "
	if !strings.HasPrefix(header, prefix) {
		return nil, false
	}
	out := make(map[string]string)
	for _, seg := range strings.Split(header[len(prefix):], ",") {
		name, val, ok := strings.Cut(strings.TrimSpace(seg), "=")
		if !ok {
			return nil, false
		}
		val = strings.TrimSpace(val)
		if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
			val = val[1 : len(val)-1]
		}
		out[strings.ToLower(strings.TrimSpace(name))] = val
	}
	return out, true
}

func elementText(body, local string) string {
	i := strings.Index(body, "<"+local)
	if i < 0 {
		return ""
	}
	rest := body[i:]
	gt := strings.Index(rest, ">")
	if gt < 0 {
		return ""
	}
	rest = rest[gt+1:]
	end := strings.Index(rest, "</")
	if end < 0 {
		return ""
	}
	return rest[:end]
}

func writeEnvelope(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/soap+xml")
	_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`+
		`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>`+
		body+`</s:Body></s:Envelope>`)
}

func writeFault(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/soap+xml")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`+
		`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><s:Fault>`+
		`<s:Code><s:Value>s:Sender</s:Value><s:Subcode><s:Value>ter:`+code+`</s:Value></s:Subcode></s:Code>`+
		`<s:Reason><s:Text xml:lang="en">`+code+`</s:Text></s:Reason>`+
		`</s:Fault></s:Body></s:Envelope>`)
}

func TestProfilesCacheAndStream(t *testing.T) {
	dev := newProfileDevice(t)
	s := connectProfileSession(t, dev)
	if n := dev.count(isGetProfiles); n != 0 {
		t.Fatalf("Connect sent %d GetProfiles", n)
	}
	ctx := context.Background()
	first, err := s.Profiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if first.Service != NamespaceMedia2 || len(first.Profiles) != 2 {
		t.Fatalf("profiles = %+v", first)
	}
	if first.Profiles[0].Token != "profile-2" || first.Profiles[0].Name != "main" || first.Profiles[0].Service != NamespaceMedia2 {
		t.Fatalf("profile = %+v", first.Profiles[0])
	}
	if first.Profiles[1].Token != "profile-3" || first.Profiles[1].Service != NamespaceMedia2 {
		t.Fatalf("profile = %+v", first.Profiles[1])
	}
	if hit := dev.last(NamespaceMedia2 + "/GetProfiles"); hit.path != "/onvif/media2" || dev.count(isGetProfiles) != 1 {
		t.Fatalf("GetProfiles = %+v calls %+v", hit, dev.snapshot())
	}
	first.Profiles[0].Token = "mutated"
	first.Profiles = append(first.Profiles, Profile{Token: "extra"})
	second, err := s.Profiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if dev.count(isGetProfiles) != 1 {
		t.Fatalf("second Profiles sent SOAP: %+v", dev.snapshot())
	}
	if !sameProfiles(second, ProfileList{
		Service: NamespaceMedia2,
		Profiles: []Profile{
			{Token: "profile-2", Name: "main", Service: NamespaceMedia2},
			{Token: "profile-3", Name: "sub", Service: NamespaceMedia2},
		},
	}) {
		t.Fatalf("cached profiles = %+v", second)
	}
	stream, err := s.Stream(ctx, second.Profiles[0])
	if err != nil {
		t.Fatal(err)
	}
	if stream.Uri != "rtsp://192.0.2.20/main" || stream.Service != NamespaceMedia2 {
		t.Fatalf("stream = %+v", stream)
	}
	if dev.count(isGetProfiles) != 1 || dev.countAction(NamespaceMedia2+"/GetStreamUri") != 1 {
		t.Fatalf("stream calls = %+v", dev.snapshot())
	}
	uri := dev.last(NamespaceMedia2 + "/GetStreamUri")
	if uri.path != "/onvif/media2" || !strings.Contains(uri.body, "profile-2") || strings.Contains(uri.body, "GetProfiles") {
		t.Fatalf("stream request = %+v", uri)
	}
	dev.setProfiles(oneMedia2Profile("profile-9", "wide"))
	refreshed, err := s.RefreshProfiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if dev.count(isGetProfiles) != 2 {
		t.Fatalf("refresh calls = %+v", dev.snapshot())
	}
	if !sameProfiles(refreshed, ProfileList{
		Service:  NamespaceMedia2,
		Profiles: []Profile{{Token: "profile-9", Name: "wide", Service: NamespaceMedia2}},
	}) {
		t.Fatalf("refreshed = %+v", refreshed)
	}
	after, err := s.Profiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if dev.count(isGetProfiles) != 2 || !sameProfiles(after, refreshed) {
		t.Fatalf("after refresh = %+v calls %+v", after, dev.snapshot())
	}
}

func TestProfilesFailedFetchIsNotCached(t *testing.T) {
	dev := newProfileDevice(t)
	dev.failProfiles = 1
	s := connectProfileSession(t, dev)
	ctx := context.Background()
	if _, err := s.Profiles(ctx); err == nil {
		t.Fatal("failed Profiles succeeded")
	}
	if dev.count(isGetProfiles) != 1 {
		t.Fatalf("calls = %+v", dev.snapshot())
	}
	got, err := s.Profiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Profiles[0].Token != "profile-2" || dev.count(isGetProfiles) != 2 {
		t.Fatalf("profiles = %+v calls %+v", got, dev.snapshot())
	}
	if _, err := s.Profiles(ctx); err != nil {
		t.Fatal(err)
	}
	if dev.count(isGetProfiles) != 2 {
		t.Fatalf("cached failure was retried: %+v", dev.snapshot())
	}
}

func TestRefreshProfilesFailureKeepsCache(t *testing.T) {
	dev := newProfileDevice(t)
	s := connectProfileSession(t, dev)
	ctx := context.Background()
	first, err := s.Profiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dev.mu.Lock()
	dev.failProfiles = 1
	dev.mu.Unlock()
	if _, err := s.RefreshProfiles(ctx); err == nil {
		t.Fatal("failed refresh succeeded")
	}
	got, err := s.Profiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !sameProfiles(got, first) || dev.count(isGetProfiles) != 2 {
		t.Fatalf("profiles = %+v calls %+v", got, dev.snapshot())
	}
}

func TestProfilesBeforeConnectStoresNothing(t *testing.T) {
	dev := newProfileDevice(t)
	srv := dev.server
	s, err := Open(Config{Endpoint: srv.URL + "/configured"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Profiles(context.Background()); !errors.Is(err, ErrNoMediaService) {
		t.Fatalf("error = %v", err)
	}
	if len(dev.snapshot()) != 0 {
		t.Fatalf("Profiles before Connect sent %+v", dev.snapshot())
	}
	if err := s.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := s.Profiles(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Profiles[0].Token != "profile-2" || dev.count(isGetProfiles) != 1 {
		t.Fatalf("profiles = %+v calls %+v", got, dev.snapshot())
	}
}

type profileHit struct {
	path   string
	action string
	body   string
}

type profileDevice struct {
	t            *testing.T
	server       *httptest.Server
	base         string
	mu           sync.Mutex
	hits         []profileHit
	failProfiles int
	profilesBody string
}

func newProfileDevice(t *testing.T) *profileDevice {
	t.Helper()
	dev := &profileDevice{
		t:            t,
		profilesBody: twoMedia2Profiles(),
	}
	dev.server = httptest.NewServer(dev)
	t.Cleanup(dev.server.Close)
	dev.base = dev.server.URL
	return dev
}

func connectProfileSession(t *testing.T, dev *profileDevice) *Session {
	t.Helper()
	s, err := Open(Config{Endpoint: dev.base + "/configured"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	hits := dev.snapshot()
	if len(hits) != 3 {
		t.Fatalf("Connect calls = %+v", hits)
	}
	want := []string{
		device.ActionGetSystemDateAndTime,
		device.ActionGetServices,
		device.ActionGetCapabilities,
	}
	for i, action := range want {
		if hits[i].action != action {
			t.Fatalf("Connect call %d = %s", i, hits[i].action)
		}
	}
	return s
}

func (d *profileDevice) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body := readRequest(d.t, r)
	action := actionOf(d.t, r)
	d.mu.Lock()
	d.hits = append(d.hits, profileHit{path: r.URL.Path, action: action, body: body})
	fail := false
	if isGetProfiles(action) && d.failProfiles > 0 {
		d.failProfiles--
		fail = true
	}
	profilesBody := d.profilesBody
	base := d.base
	d.mu.Unlock()
	if fail {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	switch action {
	case device.ActionGetSystemDateAndTime:
		writeEnvelope(w, timeResponse(time.Date(2026, 12, 7, 1, 2, 3, 0, time.UTC)))
	case device.ActionGetServices:
		writeEnvelope(w, profileServicesXML(base))
	case device.ActionGetCapabilities:
		writeEnvelope(w, capabilitiesXML(base))
	case NamespaceMedia2 + "/GetProfiles":
		writeEnvelope(w, profilesBody)
	case NamespaceMedia2 + "/GetStreamUri":
		writeEnvelope(w, `<tr2:GetStreamUriResponse xmlns:tr2="http://www.onvif.org/ver20/media/wsdl"><tr2:Uri>rtsp://192.0.2.20/main</tr2:Uri></tr2:GetStreamUriResponse>`)
	default:
		d.t.Errorf("unexpected action %s", action)
		http.Error(w, "unexpected", http.StatusInternalServerError)
	}
}

func (d *profileDevice) snapshot() []profileHit {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]profileHit, len(d.hits))
	copy(out, d.hits)
	return out
}

func (d *profileDevice) count(match func(string) bool) int {
	n := 0
	for _, hit := range d.snapshot() {
		if match(hit.action) {
			n++
		}
	}
	return n
}

func (d *profileDevice) countAction(action string) int {
	return d.count(func(got string) bool { return got == action })
}

func (d *profileDevice) last(action string) profileHit {
	hits := d.snapshot()
	for i := len(hits) - 1; i >= 0; i-- {
		if hits[i].action == action {
			return hits[i]
		}
	}
	return profileHit{}
}

func (d *profileDevice) setProfiles(body string) {
	d.mu.Lock()
	d.profilesBody = body
	d.mu.Unlock()
}

func isGetProfiles(action string) bool {
	return action == NamespaceMedia2+"/GetProfiles" || action == NamespaceMedia+"/GetProfiles"
}

func sameProfiles(a, b ProfileList) bool {
	if a.Service != b.Service || len(a.Profiles) != len(b.Profiles) {
		return false
	}
	for i := range a.Profiles {
		if a.Profiles[i] != b.Profiles[i] {
			return false
		}
	}
	return true
}

func profileServicesXML(base string) string {
	return `<tds:GetServicesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema">` +
		serviceXML(NamespaceDevice, base+"/advertised") +
		serviceXML(NamespaceMedia2, base+"/onvif/media2") +
		serviceXML(NamespaceMedia, base+"/onvif/media") +
		`</tds:GetServicesResponse>`
}

func twoMedia2Profiles() string {
	return `<tr2:GetProfilesResponse xmlns:tr2="http://www.onvif.org/ver20/media/wsdl">` +
		`<tr2:Profiles token="profile-2"><tr2:Name>main</tr2:Name></tr2:Profiles>` +
		`<tr2:Profiles token="profile-3"><tr2:Name>sub</tr2:Name></tr2:Profiles>` +
		`</tr2:GetProfilesResponse>`
}

func oneMedia2Profile(token, name string) string {
	return `<tr2:GetProfilesResponse xmlns:tr2="http://www.onvif.org/ver20/media/wsdl">` +
		`<tr2:Profiles token="` + token + `"><tr2:Name>` + name + `</tr2:Name></tr2:Profiles>` +
		`</tr2:GetProfilesResponse>`
}
