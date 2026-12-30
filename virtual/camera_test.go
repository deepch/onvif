package virtual_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/deepch/onvif"
	"github.com/deepch/onvif/virtual"
)

func ExampleCamera() {
	camera := httptest.NewServer(virtual.Camera{Model: "Lab"}.Handler())
	defer camera.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	session, err := onvif.Open(onvif.Config{Endpoint: camera.URL + "/onvif/device_service"})
	if err != nil {
		panic(err)
	}
	defer session.Close()
	if err = session.Connect(ctx); err != nil {
		panic(err)
	}
	c, err := session.Diagnose(ctx)
	if err != nil {
		panic(err)
	}
	fmt.Println(c.Media2, c.Events, c.Profiles)
	// Output: true true 1
}
func TestRecovery(t *testing.T) {
	var credential atomic.Int32
	credential.Store(1)
	var released atomic.Int32
	handler := virtual.Camera{Authorize: func(r *http.Request) bool {
		_, password, ok := r.BasicAuth()
		return ok && password == fmt.Sprint(credential.Load())
	}}.Handler()
	cam := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Content-Type"), "Unsubscribe") {
			released.Add(1)
		}
		handler.ServeHTTP(w, r)
	}))
	defer cam.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	n, received := 0, 0
	stop := errors.New("stop")
	e := onvif.FollowEvents(ctx, func(context.Context) (*onvif.Session, error) {
		n++
		return onvif.Open(onvif.Config{Endpoint: cam.URL, Username: "operator", Password: fmt.Sprint(credential.Load())}, onvif.WithHTTPClient(cam.Client()), onvif.WithAuth(onvif.AuthHTTPBasic))
	}, onvif.SubscriptionConfig{}, func(r onvif.PullResult) error {
		received++
		if len(r.Notifications) != 1 {
			t.Error("event missing")
		}
		if received == 1 {
			credential.Store(2)
			return nil
		}
		if !r.Gap {
			t.Error("missing gap")
		}
		return stop
	})
	if !errors.Is(e, stop) || n != 2 || released.Load() == 0 {
		t.Fatal(e, n, received, released.Load())
	}
}
func TestRecoveryCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	e := onvif.FollowEvents(ctx, func(context.Context) (*onvif.Session, error) { cancel(); return nil, errors.New("offline") }, onvif.SubscriptionConfig{}, func(onvif.PullResult) error { return nil })
	if !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func FuzzCamera(f *testing.F) {
	f.Add(`<Envelope xmlns="http://www.w3.org/2003/05/soap-envelope"><Body><GetServices xmlns="http://www.onvif.org/ver10/device/wsdl"/></Body></Envelope>`)
	f.Add("<bad>")
	handler := virtual.Camera{}.Handler()
	f.Fuzz(func(t *testing.T, b string) {
		if len(b) > 65536 {
			return
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("POST", "http://camera/", strings.NewReader(b)))
		if w.Code != 200 && w.Code != 400 {
			t.Fatal(w.Code)
		}
	})
}
func TestSessionCleanup(t *testing.T) {
	if testing.Short() {
		t.Skip("repeated sessions")
	}
	server := httptest.NewServer(virtual.Camera{}.Handler())
	defer server.Close()
	baseline := runtime.NumGoroutine()
	for range 100 {
		s, e := onvif.Open(onvif.Config{Endpoint: server.URL})
		if e != nil {
			t.Fatal(e)
		}
		if e = s.Connect(t.Context()); e != nil {
			t.Fatal(e)
		}
		s.Close()
	}
	server.Close()
	for i := 0; i < 100 && runtime.NumGoroutine() > baseline+4; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if runtime.NumGoroutine() > baseline+4 {
		t.Fatal("goroutines remain")
	}
}
func BenchmarkCameras(b *testing.B) {
	for _, n := range []int{100, 1000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			handlers := make([]http.Handler, n)
			for i := range handlers {
				handlers[i] = virtual.Camera{Model: fmt.Sprint(i)}.Handler()
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				for _, h := range handlers {
					req := httptest.NewRequest("POST", "http://camera/onvif/device_service", strings.NewReader(`<Envelope xmlns="http://www.w3.org/2003/05/soap-envelope"><Body><GetServices xmlns="http://www.onvif.org/ver10/device/wsdl"/></Body></Envelope>`))
					w := httptest.NewRecorder()
					h.ServeHTTP(w, req)
					if w.Code != 200 {
						b.Fatal(w.Code)
					}
				}
			}
		})
	}
}
