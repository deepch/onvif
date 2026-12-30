package virtual_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/deepch/onvif"
	"github.com/deepch/onvif/virtual"
)

type sample struct {
	HeapBytes       uint64
	Goroutines, FDs int
}

func measure() sample {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	fd := -1
	for _, path := range []string{"/proc/self/fd", "/dev/fd"} {
		if files, e := os.ReadDir(path); e == nil {
			fd = len(files)
			break
		}
	}
	return sample{m.HeapAlloc, runtime.NumGoroutine(), fd}
}

func settled(t *testing.T, before sample) {
	t.Helper()
	var after sample
	for range 40 {
		after = measure()
		if after.Goroutines <= before.Goroutines+5 && (before.FDs < 0 || after.FDs <= before.FDs+5) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Logf("before=%+v settled=%+v", before, after)
	if after.Goroutines > before.Goroutines+5 || before.FDs >= 0 && after.FDs > before.FDs+5 {
		t.Fatal("resources did not settle")
	}
}

// TestNetworkLoad uses a distinct loopback listener per camera and a bounded
// pool of clients. Listeners remain live until each batch is complete.
func TestNetworkLoad(t *testing.T) {
	if os.Getenv("ONVIF_LOAD") != "1" {
		t.Skip("set ONVIF_LOAD=1 for 100 and 1000 loopback cameras")
	}
	for _, size := range []int{100, 1000} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			requireSockets(t, size+128)
			before := measure()
			servers := make([]*httptest.Server, 0, size)
			defer func() {
				for _, server := range servers {
					server.Close()
				}
			}()
			for i := range size {
				server := httptest.NewServer(virtual.Camera{Model: fmt.Sprint(i)}.Handler())
				servers = append(servers, server)
			}
			start := time.Now()
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			var wg sync.WaitGroup
			var count atomic.Int32
			jobs := make(chan *httptest.Server, size)
			for _, server := range servers {
				jobs <- server
			}
			close(jobs)
			for range 32 {
				wg.Go(func() {
					for server := range jobs {
						s, e := onvif.Open(onvif.Config{Endpoint: server.URL + "/onvif/device_service"})
						if e != nil {
							t.Error(e)
							return
						}
						e = s.Connect(ctx)
						if e == nil {
							var c onvif.Compatibility
							c, e = s.Diagnose(ctx)
							if e == nil && (!c.Events || c.Profiles != 1) {
								e = errors.New("unexpected services")
							}
						}
						s.Close()
						if e != nil {
							t.Error(e)
							return
						}
						count.Add(1)
					}
				})
			}
			wg.Wait()
			elapsed := time.Since(start)
			t.Logf("sessions=%d parallelism=32 elapsed=%v listenersOpen=%+v", count.Load(), elapsed, measure())
			if int(count.Load()) != size {
				t.Error("incomplete batch")
			}
			for _, server := range servers {
				server.Close()
			}
			servers = nil
			settled(t, before)
		})
	}
}

func TestRecoverySoak(t *testing.T) {
	if os.Getenv("ONVIF_SOAK") != "1" {
		t.Skip("set ONVIF_SOAK=1 for two minutes of TLS reconnects")
	}
	duration := 2 * time.Minute
	if value := os.Getenv("ONVIF_SOAK_DURATION"); value != "" {
		var err error
		duration, err = time.ParseDuration(value)
		if err != nil || duration < 2*time.Minute {
			t.Fatal("ONVIF_SOAK_DURATION must be at least 2m")
		}
	}
	before := measure()
	const clients = 8
	var round, opens, gaps, events atomic.Int32
	handler := virtual.Camera{Authorize: func(r *http.Request) bool {
		_, password, ok := r.BasicAuth()
		return ok && password == fmt.Sprint(round.Load())
	}}.Handler()
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), duration)
	defer cancel()
	var wg sync.WaitGroup
	for range clients {
		wg.Go(func() {
			e := onvif.FollowEvents(ctx, func(context.Context) (*onvif.Session, error) {
				opens.Add(1)
				client := &http.Client{Transport: server.Client().Transport.(*http.Transport).Clone()}
				return onvif.Open(onvif.Config{Endpoint: server.URL, Username: "test", Password: fmt.Sprint(round.Load())}, onvif.WithHTTPClient(client), onvif.WithAuth(onvif.AuthHTTPBasic))
			}, onvif.SubscriptionConfig{}, func(r onvif.PullResult) error {
				if r.Gap {
					gaps.Add(1)
				}
				events.Add(1)
				time.Sleep(50 * time.Millisecond)
				return nil
			})
			if !errors.Is(e, context.DeadlineExceeded) {
				t.Error(e)
			}
		})
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-tick.C:
			n := round.Add(1)
			if n%2 == 0 {
				server.CloseClientConnections()
			}
			if n%20 == 0 {
				t.Logf("round=%d sessions=%d gaps=%d events=%d sample=%+v", n, opens.Load(), gaps.Load(), events.Load(), measure())
			}
		}
	}
	wg.Wait()
	server.Close()
	t.Logf("rounds=%d opens=%d gaps=%d events=%d", round.Load(), opens.Load(), gaps.Load(), events.Load())
	if gaps.Load() < 100 || events.Load() < 1000 {
		t.Error("recovery stopped")
	}
	settled(t, before)
}

// Leave room for both sides of 32 connections and runtime descriptors.
func requireSockets(t *testing.T, n int) {
	t.Helper()
	var listeners []net.Listener
	defer func() {
		for _, l := range listeners {
			l.Close()
		}
	}()
	for range n {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Skipf("insufficient loopback sockets for %d listeners: %v", n, err)
		}
		listeners = append(listeners, l)
	}
}
