package onvif

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deepch/onvif/internal/scripted"
)

func TestScriptedSessionFlow(t *testing.T) {
	cap := newFlowCapture()
	srv := scripted.New()
	defer srv.Close()
	cap.install(srv)

	s := openFlow(t, srv.URL+scripted.DevicePath, "", "")
	ctx := context.Background()
	if err := s.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	for _, hit := range cap.snapshot() {
		if strings.Contains(hit.body, "UsernameToken") || hit.authorization != "" {
			t.Fatalf("Connect sent credentials: %+v", hit)
		}
	}
	if n := cap.count("GetProfiles"); n != 0 {
		t.Fatalf("Connect sent %d GetProfiles: %s", n, cap.operations())
	}

	before := cap.len()
	first, err := s.Profiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if first.Service != NamespaceMedia2 || len(first.Profiles) != 1 {
		t.Fatalf("profiles = %+v", first)
	}
	if first.Profiles[0].Token != "media2-token" || first.Profiles[0].Service != NamespaceMedia2 {
		t.Fatalf("profile = %+v", first.Profiles[0])
	}
	if cap.count("GetProfiles") != 1 || cap.len() != before+1 {
		t.Fatalf("GetProfiles calls = %d, requests = %s", cap.count("GetProfiles"), cap.operations())
	}
	if hit := cap.last("GetProfiles"); hit.path != scripted.Media2Path {
		t.Fatalf("GetProfiles path = %s", hit.path)
	}

	atCache := cap.len()
	second, err := s.Profiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cap.len() != atCache {
		t.Fatalf("second Profiles sent HTTP: %s", cap.operations())
	}
	if len(second.Profiles) != 1 || second.Profiles[0].Token != "media2-token" {
		t.Fatalf("cached profiles = %+v", second)
	}

	profiles := cap.count("GetProfiles")
	stream, err := s.Stream(ctx, second.Profiles[0])
	if err != nil {
		t.Fatal(err)
	}
	if stream.Uri != "rtsp://example.test/media2" || stream.Service != NamespaceMedia2 {
		t.Fatalf("stream = %+v", stream)
	}
	if cap.count("GetProfiles") != profiles {
		t.Fatalf("Stream sent GetProfiles: %s", cap.operations())
	}
	uri := cap.last("GetStreamUri")
	if uri.path != scripted.Media2Path || uri.op != "GetStreamUri" {
		t.Fatalf("GetStreamUri = %+v", uri)
	}

	const pullTimeout = 30 * time.Second
	sub, err := NewSubscription(s, SubscriptionConfig{
		Endpoint:    srv.URL + "/onvif/events",
		PullTimeout: pullTimeout,
	})
	if err != nil {
		t.Fatal(err)
	}
	created, err := sub.Create(ctx)
	if err != nil {
		t.Fatalf("Create: %v; requests: %s", err, cap.operations())
	}
	if !sameFlowServer(srv.URL, created.Address) {
		t.Fatalf("pull point = %s", created.Address)
	}
	started := time.Now()
	if _, err := sub.Pull(ctx); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	elapsed := time.Since(started)
	if elapsed >= pullTimeout {
		t.Fatalf("Pull blocked for %s, timeout %s", elapsed, pullTimeout)
	}
	if err := sub.Unsubscribe(ctx); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"CreatePullPointSubscriptionRequest", "PullMessagesRequest", "UnsubscribeRequest"} {
		hit := cap.last(op)
		if hit.op != op || !sameFlowServer(srv.URL, "http://"+hit.host+hit.path) {
			t.Fatalf("%s = %+v", op, hit)
		}
	}
}

func TestScriptedConnectAuthorizesAfterUnauthorized(t *testing.T) {
	cap := newFlowCapture()
	srv := scripted.New(scripted.WithUnauthorizedOnce())
	defer srv.Close()
	cap.install(srv)

	const user = "operator"
	const pass = "s3cret-value"
	s := openFlow(t, srv.URL+scripted.DevicePath, user, pass)
	ctx := context.Background()
	if err := s.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v; requests: %s", err, cap.operations())
	}
	hits := cap.snapshot()
	if len(hits) < 2 || hits[0].op != "GetSystemDateAndTime" {
		t.Fatalf("requests = %s", cap.operations())
	}
	if strings.Contains(hits[0].body, "UsernameToken") || hits[0].authorization != "" {
		t.Fatalf("first call was authenticated: %+v", hits[0])
	}
	authed := false
	for _, hit := range hits[1:] {
		if strings.Contains(hit.body, pass) {
			t.Fatalf("request contains the password: %s", hit.op)
		}
		if strings.Contains(hit.body, "UsernameToken") || hit.authorization != "" {
			authed = true
		}
	}
	if !authed {
		t.Fatal("Connect succeeded without using the authentication ladder")
	}
	if _, err := s.Profiles(ctx); err != nil {
		t.Fatal(err)
	}
	profile := cap.last("GetProfiles")
	if profile.op != "GetProfiles" || !strings.Contains(profile.body, "UsernameToken") {
		t.Fatalf("later call was not authorized: %+v", profile)
	}
}

func openFlow(t *testing.T, endpoint, user, pass string) *Session {
	t.Helper()
	s, err := Open(Config{Endpoint: endpoint, Username: user, Password: pass})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

type flowHit struct {
	host          string
	path          string
	op            string
	body          string
	authorization string
}

type flowCapture struct {
	mu   sync.Mutex
	hits []flowHit
}

func newFlowCapture() *flowCapture {
	return &flowCapture{}
}

func (c *flowCapture) install(srv *httptest.Server) {
	inner := srv.Config.Handler
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		c.mu.Lock()
		c.hits = append(c.hits, flowHit{
			host:          r.Host,
			path:          r.URL.Path,
			op:            flowOperation(body),
			body:          string(body),
			authorization: r.Header.Get("Authorization"),
		})
		c.mu.Unlock()
		inner.ServeHTTP(w, r)
	})
}

func (c *flowCapture) snapshot() []flowHit {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]flowHit, len(c.hits))
	copy(out, c.hits)
	return out
}

func (c *flowCapture) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.hits)
}

func (c *flowCapture) count(op string) int {
	n := 0
	for _, hit := range c.snapshot() {
		if hit.op == op {
			n++
		}
	}
	return n
}

func (c *flowCapture) last(op string) flowHit {
	var found flowHit
	for _, hit := range c.snapshot() {
		if hit.op == op {
			found = hit
		}
	}
	return found
}

func (c *flowCapture) operations() string {
	hits := c.snapshot()
	ops := make([]string, len(hits))
	for i, hit := range hits {
		ops[i] = hit.op
	}
	return strings.Join(ops, ",")
}

func flowOperation(body []byte) string {
	dec := xml.NewDecoder(bytes.NewReader(body))
	depth := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if depth == 0 {
				if t.Name.Local == "Body" {
					depth = 1
				}
				continue
			}
			depth++
			if depth == 2 {
				return t.Name.Local
			}
		case xml.EndElement:
			if depth > 0 {
				depth--
			}
		}
	}
}

func sameFlowServer(server, raw string) bool {
	base, err := url.Parse(server)
	if err != nil {
		return false
	}
	got, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return base.Scheme == got.Scheme && base.Host == got.Host
}
