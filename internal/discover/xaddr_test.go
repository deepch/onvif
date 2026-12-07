package discover_test

import (
	"net/netip"
	"testing"

	"github.com/deepch/onvif/internal/discover"
)

func TestRewriteLoopbackAndEmptyHost(t *testing.T) {
	v4 := netip.MustParseAddr("192.0.2.15")
	v6 := netip.MustParseAddr("2001:db8::5")
	cases := []struct {
		name   string
		raw    string
		source netip.Addr
		nat    bool
		want   string
	}{
		{
			name:   "loopback",
			raw:    "http://127.0.0.1/onvif/device_service",
			source: v4,
			want:   "http://192.0.2.15/onvif/device_service",
		},
		{
			name:   "loopback with port and query",
			raw:    "http://127.0.0.2:8080/onvif/device_service?x=1",
			source: v4,
			want:   "http://192.0.2.15:8080/onvif/device_service?x=1",
		},
		{
			name:   "localhost",
			raw:    "http://LOCALHOST/onvif/device_service",
			source: v4,
			want:   "http://192.0.2.15/onvif/device_service",
		},
		{
			name:   "ipv6 loopback",
			raw:    "http://[::1]/onvif/device_service",
			source: v4,
			want:   "http://192.0.2.15/onvif/device_service",
		},
		{
			name:   "empty host",
			raw:    "http:///onvif/device_service",
			source: v4,
			want:   "http://192.0.2.15/onvif/device_service",
		},
		{
			name:   "empty host with port",
			raw:    "http://:8080/onvif/device_service",
			source: v4,
			want:   "http://192.0.2.15:8080/onvif/device_service",
		},
		{
			name:   "path only",
			raw:    "/onvif/device_service",
			source: v4,
			want:   "http://192.0.2.15/onvif/device_service",
		},
		{
			name:   "other host stays",
			raw:    "http://198.51.100.20/onvif/device_service",
			source: v4,
			want:   "http://198.51.100.20/onvif/device_service",
		},
		{
			name:   "name stays",
			raw:    "http://camera.local:8080/onvif/device_service",
			source: v4,
			want:   "http://camera.local:8080/onvif/device_service",
		},
		{
			name:   "nat rewrites other host",
			raw:    "http://198.51.100.20:81/onvif/device_service",
			source: v4,
			nat:    true,
			want:   "http://192.0.2.15:81/onvif/device_service",
		},
		{
			name:   "ipv6 source",
			raw:    "http://127.0.0.1:81/x",
			source: v6,
			want:   "http://[2001:db8::5]:81/x",
		},
		{
			name:   "invalid source leaves loopback",
			raw:    "http://127.0.0.1/onvif/device_service",
			source: netip.Addr{},
			want:   "http://127.0.0.1/onvif/device_service",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := discover.RewriteXAddr(tc.raw, tc.source, tc.nat)
			if got != tc.want {
				t.Fatalf("RewriteXAddr = %q, want %q", got, tc.want)
			}
		})
	}
}
