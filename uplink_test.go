package onvif

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/deepch/onvif/uplink"
)

func TestUplinkCamera(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	links := make(chan *http.ClientConn, 2)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cc, e := uplink.Accept(w, r, func(r *http.Request) bool { return r.Header.Get("Authorization") == "Bearer valid" })
		if e == nil {
			links <- cc
		}
	}))
	defer srv.Close()
	pull := newPullCam(t)
	cam := workflowCam(t)
	cam.services = func(_ string) string {
		return servicesList([2]string{NamespaceRecording, "http://device.invalid/rec"}, [2]string{NamespaceEvents, "http://device.invalid/events"})
	}
	var active atomic.Bool
	cam.answers["SetRecordingJobMode"] = func(w http.ResponseWriter, r camReq) {
		if !strings.Contains(r.body, ">job1<") {
			t.Error("wrong job")
		}
		active.Store(strings.Contains(r.body, ">Active<"))
		writeEnvelope(w, replyFor("SetRecordingJobMode"))
	}
	cam.answers["GetRecordingJobState"] = func(w http.ResponseWriter, r camReq) {
		state := "Idle"
		if active.Load() {
			state = "Active"
		}
		writeEnvelope(w, "<GetRecordingJobStateResponse><State><RecordingToken>rec1</RecordingToken><State>"+state+"</State></State></GetRecordingJobStateResponse>")
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 || r.Header.Get("Authorization") != "" {
			t.Error("unexpected inner request")
		}
		switch r.URL.Path {
		case "/events", "/pull/1":
			pull.srv.Config.Handler.ServeHTTP(w, r)
		case "/wait":
			<-r.Context().Done()
		case "/echo":
			io.Copy(w, r.Body)
		default:
			cam.serve(w, r)
		}
	})
	d := uplink.Device{URL: "wss" + srv.URL[5:], Handler: handler, TLS: srv.Client().Transport.(*http.Transport).TLSClientConfig}
	var calls atomic.Int32
	d.Token = func(context.Context) (string, error) { calls.Add(1); return "valid", nil }
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx, nil) }()
	next := func() *http.ClientConn {
		select {
		case cc := <-links:
			t.Cleanup(func() { cc.Close() })
			return cc
		case <-ctx.Done():
			t.Fatal("no uplink")
		}
		return nil
	}
	cc := next()
	client := &http.Client{Transport: cc}
	s, e := Open(Config{Endpoint: "http://device.invalid/onvif/device_service"}, WithHTTPClient(client))
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if e = s.Connect(ctx); e != nil {
		t.Fatal(e)
	}
	for _, on := range []bool{true, false} {
		if e = s.SetRecordingActive(ctx, "job1", on); e != nil {
			t.Fatal(e)
		}
		state, e := s.RecordingJobState(ctx, "job1")
		if e != nil || state.RecordingToken != "rec1" || (state.State == "Active") != on {
			t.Fatal(state, e)
		}
	}
	stop := errors.New("received event")
	e = s.WatchEvents(ctx, SubscriptionConfig{}, func(r PullResult) error {
		if len(r.Notifications) != 1 || r.Notifications[0].NormalizedTopic() != "RuleEngine/CellMotionDetector/Motion" {
			t.Error("event missing")
		}
		return stop
	})
	if !errors.Is(e, stop) || pull.last("Unsubscribe") == "" {
		t.Fatal("event cleanup", e)
	}
	body := strings.Repeat("data", 65536)
	req, _ := http.NewRequestWithContext(ctx, "POST", "http://device.invalid/echo", strings.NewReader(body))
	resp, e := client.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	data, e := io.ReadAll(resp.Body)
	resp.Body.Close()
	if e != nil || string(data) != body {
		t.Fatal("fragmented payload", len(data), e)
	}
	short, stopReq := context.WithTimeout(ctx, 60*time.Millisecond)
	defer stopReq()
	req, _ = http.NewRequestWithContext(short, "GET", "http://device.invalid/wait", nil)
	if _, e = client.Do(req); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	if _, e = s.RecordingJobState(ctx, "job1"); e != nil {
		t.Fatal(e)
	}
	cc.Close()
	second := next()
	probe, _ := http.NewRequestWithContext(ctx, "GET", "http://device.invalid/echo", nil)
	res, e := second.RoundTrip(probe)
	if e != nil || calls.Load() < 2 {
		t.Fatal("reconnect", e)
	}
	res.Body.Close()
	cancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("device blocked")
	}
}

func TestUplinkReject(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cc, e := uplink.Accept(w, r, func(*http.Request) bool { return false }); e == nil {
			cc.Close()
			t.Error("accepted invalid token")
		}
	}))
	defer srv.Close()
	d := uplink.Device{URL: "wss" + srv.URL[5:], Handler: http.NotFoundHandler(), Token: func(context.Context) (string, error) { return "invalid", nil }}
	for _, cfg := range []*tls.Config{nil, {InsecureSkipVerify: true}, srv.Client().Transport.(*http.Transport).TLSClientConfig} {
		d.TLS = cfg
		if e := d.Serve(t.Context()); e == nil {
			t.Error("untrusted connection")
		}
	}
	d.URL = "ws://device.invalid"
	if e := d.Serve(t.Context()); e == nil {
		t.Error("insecure transport")
	}
}

func TestUplinkMutualTLS(t *testing.T) {
	pub, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(17), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, e := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, key)
	if e != nil {
		t.Fatal(e)
	}
	leaf, e := x509.ParseCertificate(der)
	if e != nil {
		t.Fatal(e)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	links := make(chan *http.ClientConn, 1)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cc, e := uplink.Accept(w, r, func(r *http.Request) bool {
			return len(r.TLS.VerifiedChains) > 0 && r.TLS.VerifiedChains[0][0].Equal(leaf) && r.Header.Get("Authorization") == ""
		})
		if e == nil {
			links <- cc
		}
	}))
	server.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool}
	server.StartTLS()
	defer server.Close()
	cfg := server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	cfg.Certificates = []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}
	device := uplink.Device{URL: "wss" + server.URL[5:], TLS: cfg, Handler: http.NotFoundHandler()}
	done := make(chan error, 1)
	go func() { done <- device.Serve(ctx) }()
	select {
	case cc := <-links:
		defer cc.Close()
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://device.invalid/", nil)
		resp, e := cc.RoundTrip(req)
		if e != nil {
			t.Fatal(e)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Fatal(resp.StatusCode)
		}
	case e := <-done:
		t.Fatal(e)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("device did not stop")
	}
}
