package onvif_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/deepch/onvif"
)

func TestOpenDoesNotTouchTheNetwork(t *testing.T) {
	done := make(chan struct {
		s   *onvif.Session
		err error
	}, 1)
	go func() {
		s, err := onvif.Open(onvif.Config{
			Endpoint: "http://192.0.2.1/onvif/device_service",
		})
		done <- struct {
			s   *onvif.Session
			err error
		}{s, err}
	}()
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("Open error = %v", got.err)
		}
		if got.s == nil {
			t.Fatal("Open returned a nil session")
		}
	case <-time.After(time.Second):
		t.Fatal("Open did not return")
	}
}

func TestConnectDoesNotTouchTheNetwork(t *testing.T) {
	done := make(chan error, 1)
	go func() {
		done <- new(onvif.Session).Connect(context.Background())
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Connect on an unopened session succeeded")
		}
		if errors.Is(err, onvif.ErrNotImplemented) {
			t.Fatal("Connect is still a stub")
		}
	case <-time.After(time.Second):
		t.Fatal("Connect did not return")
	}
}

func TestStubNames(t *testing.T) {
	var (
		_ = onvif.Discover{}
		_ = onvif.Media{}
		_ = onvif.Subscription{}
		_ = onvif.Report{}
		_ = onvif.Config{}
		_ = onvif.TLSConfig{}
	)
	if onvif.ErrNotImplemented == nil || onvif.ErrNotAuthorized == nil || onvif.ErrActionNotSupported == nil {
		t.Fatal("missing sentinel")
	}
	if errors.Is(onvif.ErrNotAuthorized, onvif.ErrNotImplemented) {
		t.Fatal("sentinels are not distinct")
	}
}
