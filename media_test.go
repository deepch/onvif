package onvif_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/deepch/onvif"
	"github.com/deepch/onvif/internal/soap"
	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/media"
	"github.com/deepch/onvif/svc/media2"
)

const (
	media2XAddr = "http://192.0.2.20/onvif/media_service"
	mediaXAddr  = "http://192.0.2.10/onvif/media_service"
	deviceNS    = "http://www.onvif.org/ver10/device/wsdl"
)

type recordedCall struct {
	endpoint string
	action   string
	request  any
}

type fakeCaller struct {
	calls    []recordedCall
	handlers map[string]func(request, response any) error
}

func (f *fakeCaller) Call(ctx context.Context, op onvif.Operation, request, response any) error {
	endpoint, action := op.Endpoint, op.Action
	if ctx == nil {
		return errors.New("nil context")
	}
	f.calls = append(f.calls, recordedCall{endpoint: endpoint, action: action, request: request})
	handle, ok := f.handlers[action]
	if !ok {
		return fmt.Errorf("unexpected action %s", action)
	}
	return handle(request, response)
}

func newMedia(t *testing.T, caller soap.Caller, services []onvif.Service) *onvif.Media {
	t.Helper()
	m, err := onvif.NewMedia(caller, services)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func bothServices() []onvif.Service {
	return []onvif.Service{
		{Namespace: deviceNS, XAddr: "http://192.0.2.1/onvif/device_service"},
		{Namespace: onvif.NamespaceMedia, XAddr: mediaXAddr},
		{Namespace: onvif.NamespaceMedia2, XAddr: media2XAddr},
	}
}

func requireCalls(t *testing.T, f *fakeCaller, want []recordedCall) {
	t.Helper()
	if len(f.calls) != len(want) {
		t.Fatalf("got %d calls, want %d: %+v", len(f.calls), len(want), f.calls)
	}
	for i, w := range want {
		got := f.calls[i]
		if got.action != w.action || got.endpoint != w.endpoint {
			t.Fatalf("call %d = %s %s, want %s %s", i, got.endpoint, got.action, w.endpoint, w.action)
		}
	}
}

func TestMedia2Success(t *testing.T) {
	f := &fakeCaller{handlers: map[string]func(any, any) error{
		media2.ActionGetProfiles: func(request, response any) error {
			response.(*media2.GetProfilesResponse).Profiles = []media2.MediaProfile{{
				Token: "profile-2",
				Name:  "main",
			}}
			return nil
		},
		media2.ActionGetStreamUri: func(request, response any) error {
			req := request.(media2.GetStreamUriRequest)
			if req.ProfileToken != "profile-2" {
				t.Fatalf("token = %q", req.ProfileToken)
			}
			if req.Protocol != "RTSP" {
				t.Fatalf("protocol = %q", req.Protocol)
			}
			response.(*media2.GetStreamUriResponse).Uri = "rtsp://192.0.2.20/main"
			return nil
		},
	}}
	m := newMedia(t, f, bothServices())
	got, err := m.GetProfiles(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Service != onvif.NamespaceMedia2 {
		t.Fatalf("service = %s", got.Service)
	}
	if len(got.Profiles) != 1 {
		t.Fatalf("profiles = %+v", got.Profiles)
	}
	p := got.Profiles[0]
	if p.Token != "profile-2" || p.Name != "main" || p.Service != onvif.NamespaceMedia2 {
		t.Fatalf("profile = %+v", p)
	}
	stream, err := m.GetStreamUri(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if stream.Uri != "rtsp://192.0.2.20/main" || stream.Service != onvif.NamespaceMedia2 {
		t.Fatalf("stream = %+v", stream)
	}
	if stream.InvalidAfterConnect || stream.InvalidAfterReboot || stream.Timeout != "" {
		t.Fatalf("media2 stream carried MediaUri fields: %+v", stream)
	}
	requireCalls(t, f, []recordedCall{
		{endpoint: media2XAddr, action: media2.ActionGetProfiles},
		{endpoint: media2XAddr, action: media2.ActionGetStreamUri},
	})
}

func TestMediaOnlyDevice(t *testing.T) {
	f := &fakeCaller{handlers: map[string]func(any, any) error{
		media.ActionGetProfiles: func(request, response any) error {
			response.(*media.GetProfilesResponse).Profiles = []schema.Profile{{
				Token: "profile-1",
				Name:  "sub",
			}}
			return nil
		},
		media.ActionGetStreamUri: func(request, response any) error {
			req := request.(media.GetStreamUriRequest)
			if req.ProfileToken != "profile-1" {
				t.Fatalf("token = %q", req.ProfileToken)
			}
			if req.StreamSetup.Stream != "RTP-Unicast" || req.StreamSetup.Transport.Protocol != "RTSP" {
				t.Fatalf("setup = %+v", req.StreamSetup)
			}
			resp := response.(*media.GetStreamUriResponse)
			resp.MediaUri.Uri = "rtsp://192.0.2.10/sub"
			resp.MediaUri.InvalidAfterConnect = true
			resp.MediaUri.InvalidAfterReboot = false
			resp.MediaUri.Timeout = "PT60S"
			return nil
		},
	}}
	m := newMedia(t, f, []onvif.Service{
		{Namespace: onvif.NamespaceMedia, XAddr: mediaXAddr},
	})
	got, err := m.GetProfiles(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Service != onvif.NamespaceMedia || len(got.Profiles) != 1 {
		t.Fatalf("profiles = %+v", got)
	}
	p := got.Profiles[0]
	if p.Service != onvif.NamespaceMedia || p.Token != "profile-1" || p.Name != "sub" {
		t.Fatalf("profile = %+v", p)
	}
	stream, err := m.GetStreamUri(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if stream.Uri != "rtsp://192.0.2.10/sub" || stream.Service != onvif.NamespaceMedia {
		t.Fatalf("stream = %+v", stream)
	}
	if !stream.InvalidAfterConnect || stream.InvalidAfterReboot || stream.Timeout != "PT60S" {
		t.Fatalf("media uri fields = %+v", stream)
	}
	requireCalls(t, f, []recordedCall{
		{endpoint: mediaXAddr, action: media.ActionGetProfiles},
		{endpoint: mediaXAddr, action: media.ActionGetStreamUri},
	})
}

func TestActionNotSupportedFallsThrough(t *testing.T) {
	f := &fakeCaller{handlers: map[string]func(any, any) error{
		media2.ActionGetProfiles: func(request, response any) error {
			return fmt.Errorf("media2: %w", onvif.ErrActionNotSupported)
		},
		media.ActionGetProfiles: func(request, response any) error {
			response.(*media.GetProfilesResponse).Profiles = []schema.Profile{{
				Token: "profile-1",
				Name:  "legacy",
			}}
			return nil
		},
		media.ActionGetStreamUri: func(request, response any) error {
			req := request.(media.GetStreamUriRequest)
			if req.ProfileToken != "profile-1" {
				t.Fatalf("token = %q", req.ProfileToken)
			}
			response.(*media.GetStreamUriResponse).MediaUri.Uri = "rtsp://192.0.2.10/legacy"
			return nil
		},
	}}
	m := newMedia(t, f, bothServices())
	got, err := m.GetProfiles(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Service != onvif.NamespaceMedia || len(got.Profiles) != 1 {
		t.Fatalf("profiles = %+v", got)
	}
	p := got.Profiles[0]
	if p.Service != onvif.NamespaceMedia {
		t.Fatalf("profile service = %s", p.Service)
	}
	stream, err := m.GetStreamUri(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if stream.Uri != "rtsp://192.0.2.10/legacy" || stream.Service != onvif.NamespaceMedia {
		t.Fatalf("stream = %+v", stream)
	}
	requireCalls(t, f, []recordedCall{
		{endpoint: media2XAddr, action: media2.ActionGetProfiles},
		{endpoint: mediaXAddr, action: media.ActionGetProfiles},
		{endpoint: mediaXAddr, action: media.ActionGetStreamUri},
	})
}

func TestOtherFaultStopsTheLadder(t *testing.T) {
	fault := errors.New("ActionNotSupported")
	f := &fakeCaller{handlers: map[string]func(any, any) error{
		media2.ActionGetProfiles: func(request, response any) error {
			return fault
		},
		media.ActionGetProfiles: func(request, response any) error {
			t.Fatal("Media was called after a hard fault")
			return nil
		},
	}}
	m := newMedia(t, f, bothServices())
	_, err := m.GetProfiles(context.Background())
	if !errors.Is(err, fault) {
		t.Fatalf("error = %v", err)
	}
	if errors.Is(err, onvif.ErrActionNotSupported) {
		t.Fatal("plain text matched the sentinel")
	}
	requireCalls(t, f, []recordedCall{
		{endpoint: media2XAddr, action: media2.ActionGetProfiles},
	})
}

func TestMedia2TokenIsNotSentToMedia(t *testing.T) {
	t.Run("action not supported", func(t *testing.T) {
		f := &fakeCaller{handlers: map[string]func(any, any) error{
			media2.ActionGetStreamUri: func(request, response any) error {
				req := request.(media2.GetStreamUriRequest)
				if req.ProfileToken != "profile-2" {
					t.Fatalf("token = %q", req.ProfileToken)
				}
				return onvif.ErrActionNotSupported
			},
			media.ActionGetStreamUri: func(request, response any) error {
				t.Fatal("Media received a Media2 token")
				return nil
			},
		}}
		m := newMedia(t, f, bothServices())
		_, err := m.GetStreamUri(context.Background(), onvif.Profile{
			Token:   "profile-2",
			Service: onvif.NamespaceMedia2,
		})
		if !errors.Is(err, onvif.ErrActionNotSupported) {
			t.Fatalf("error = %v", err)
		}
		requireCalls(t, f, []recordedCall{
			{endpoint: media2XAddr, action: media2.ActionGetStreamUri},
		})
	})

	t.Run("media2 not bound", func(t *testing.T) {
		f := &fakeCaller{handlers: map[string]func(any, any) error{}}
		m := newMedia(t, f, []onvif.Service{
			{Namespace: onvif.NamespaceMedia, XAddr: mediaXAddr},
		})
		_, err := m.GetStreamUri(context.Background(), onvif.Profile{
			Token:   "profile-2",
			Service: onvif.NamespaceMedia2,
		})
		if !errors.Is(err, onvif.ErrProfileService) {
			t.Fatalf("error = %v", err)
		}
		if len(f.calls) != 0 {
			t.Fatalf("calls = %+v", f.calls)
		}
	})
}

func TestMedia2EmptyListDoesNotFallThrough(t *testing.T) {
	f := &fakeCaller{handlers: map[string]func(any, any) error{
		media2.ActionGetProfiles: func(request, response any) error {
			return nil
		},
		media.ActionGetProfiles: func(request, response any) error {
			t.Fatal("empty Media2 answer fell through")
			return nil
		},
	}}
	m := newMedia(t, f, bothServices())
	got, err := m.GetProfiles(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Service != onvif.NamespaceMedia2 || len(got.Profiles) != 0 {
		t.Fatalf("profiles = %+v", got)
	}
	requireCalls(t, f, []recordedCall{
		{endpoint: media2XAddr, action: media2.ActionGetProfiles},
	})
}

func TestActionNotSupportedWithoutMedia(t *testing.T) {
	f := &fakeCaller{handlers: map[string]func(any, any) error{
		media2.ActionGetProfiles: func(request, response any) error {
			return onvif.ErrActionNotSupported
		},
	}}
	m := newMedia(t, f, []onvif.Service{
		{Namespace: onvif.NamespaceMedia2, XAddr: media2XAddr},
	})
	_, err := m.GetProfiles(context.Background())
	if !errors.Is(err, onvif.ErrActionNotSupported) {
		t.Fatalf("error = %v", err)
	}
	requireCalls(t, f, []recordedCall{
		{endpoint: media2XAddr, action: media2.ActionGetProfiles},
	})
}

func TestNoMediaService(t *testing.T) {
	f := &fakeCaller{handlers: map[string]func(any, any) error{}}
	m := newMedia(t, f, []onvif.Service{
		{Namespace: deviceNS, XAddr: "http://192.0.2.1/onvif/device_service"},
	})
	_, err := m.GetProfiles(context.Background())
	if !errors.Is(err, onvif.ErrNoMediaService) {
		t.Fatalf("error = %v", err)
	}
	if len(f.calls) != 0 {
		t.Fatalf("calls = %+v", f.calls)
	}
}

func TestNilCaller(t *testing.T) {
	m, err := onvif.NewMedia(nil, nil)
	if err == nil || m != nil {
		t.Fatalf("NewMedia = %v, %v", m, err)
	}
	_, err = new(onvif.Media).GetProfiles(context.Background())
	if err == nil {
		t.Fatal("zero Media GetProfiles returned nil error")
	}
	_, err = new(onvif.Media).GetStreamUri(context.Background(), onvif.Profile{
		Token:   "profile-1",
		Service: onvif.NamespaceMedia,
	})
	if err == nil {
		t.Fatal("zero Media GetStreamUri returned nil error")
	}
}
