package onvif

import (
	"context"
	"errors"
	"github.com/deepch/onvif/svc/event"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

type cancelConn struct {
	cancel context.CancelFunc
	wake   chan struct{}
}

func (c *cancelConn) SetReadDeadline(d time.Time) error {
	if !d.After(time.Now()) {
		close(c.wake)
	}
	return nil
}
func (c *cancelConn) WriteTo(b []byte, _ net.Addr) (int, error) { return len(b), nil }
func (c *cancelConn) ReadFrom([]byte) (int, net.Addr, error) {
	c.cancel()
	select {
	case <-c.wake:
	case <-time.After(time.Second):
	}
	return 0, nil, context.DeadlineExceeded
}
func TestProbeInterrupt(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	start := time.Now()
	_, err := Discover{}.Probe(ctx, &cancelConn{cancel, make(chan struct{})}, DiscoverOptions{})
	if !errors.Is(err, context.Canceled) || time.Since(start) > 800*time.Millisecond {
		t.Fatal(err)
	}
}
func TestAlternatingLimits(t *testing.T) {
	var srv *httptest.Server
	var n atomic.Int32
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		readPullBody(t, r)
		if soapActionOf(r) == event.ActionCreatePullPointSubscription {
			writePullXML(w, 200, createPullPointXML(srv.URL+"/sub"))
			return
		}
		i := n.Add(1)
		if i >= 30 {
			writePullXML(w, 200, pullMessagesXML())
			return
		}
		writePullXML(w, 500, pullMessagesFaultXML("PT10S", int(i%2+1)))
	}))
	defer srv.Close()
	sub := newPullSubscription(t, srv.URL)
	if _, err := sub.Create(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, err := sub.Pull(t.Context())
	var f *Fault
	if !errors.As(err, &f) || n.Load() > 4 {
		t.Fatalf("%v after %d", err, n.Load())
	}
}
func TestProfileCacheLifecycle(t *testing.T) {
	c := newFakeCam(t)
	c.services = func(base string) string { return servicesList([2]string{NamespaceMedia, base + "/media"}) }
	var n atomic.Int32
	c.answers["GetProfiles"] = func(w http.ResponseWriter, r camReq) { n.Add(1); writeEnvelope(w, "<GetProfilesResponse/>") }
	s := connectFake(t, c, Config{}, WithDestinationPolicy(func(u *url.URL) bool { return u.Hostname() == "127.0.0.1" }))
	if _, _, e := s.Snapshot(t.Context(), "https://other.invalid/example"); !errors.Is(e, ErrDestination) {
		t.Fatal(e)
	}
	for round := 1; round <= 2; round++ {
		if round == 2 {
			if e := s.Connect(t.Context()); e != nil {
				t.Fatal(e)
			}
		}
		done := make(chan error, 100)
		for range 100 {
			go func() { _, e := s.Profiles(t.Context()); done <- e }()
		}
		for range 100 {
			if e := <-done; e != nil {
				t.Fatal(e)
			}
		}
		if int(n.Load()) != round {
			t.Fatal(n.Load())
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	done := make(chan error, 1000)
	for range 1000 {
		go func() { _, e := s.Profiles(ctx); done <- e }()
	}
	for range 1000 {
		if e := <-done; !errors.Is(e, context.Canceled) {
			t.Fatalf("canceled cache read: %v", e)
		}
	}
	if _, e := s.Profiles(t.Context()); e != nil {
		t.Fatal(e)
	}
	s.Close()
	if _, e := s.Profiles(t.Context()); !errors.Is(e, ErrClosed) {
		t.Fatal(e)
	}
}
