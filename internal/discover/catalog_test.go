package discover_test

import (
	"net/netip"
	"testing"

	"github.com/deepch/onvif/internal/discover"
)

func TestByeDoesNotRemoveNewerAnnouncement(t *testing.T) {
	const addr = "urn:uuid:98190dc2-0890-4ef8-ac9a-5940995e6119"
	src := netip.MustParseAddr("192.0.2.15")
	cases := []struct {
		name string
		bye  string
		keep bool
	}{
		{name: "lower message number", bye: byeXML("1077004800", "", "4", addr), keep: true},
		{name: "same message number", bye: byeXML("1077004800", "", "5", addr), keep: true},
		{name: "higher message number", bye: byeXML("1077004800", "", "6", addr), keep: false},
		{name: "older instance", bye: byeXML("1077004799", "", "99", addr), keep: true},
		{name: "newer instance", bye: byeXML("1077004801", "", "1", addr), keep: false},
		{name: "other sequence", bye: byeXML("1077004800", "urn:uuid:other-seq", "99", addr), keep: true},
		{name: "bye without sequence", bye: byeWithoutSequence(addr), keep: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cat := discover.NewCatalog()
			hello := mustParse(t, helloXML("1077004800", "", "5", addr, "http://127.0.0.1/onvif/device_service http://198.51.100.20/onvif/device_service"))
			cat.Observe(hello, src, false)
			cat.Observe(mustParse(t, tc.bye), src, false)
			got := cat.Devices()
			if tc.keep {
				if len(got) != 1 {
					t.Fatalf("devices = %d, want the newer announcement kept", len(got))
				}
				if got[0].Endpoint.Address != addr {
					t.Fatalf("address = %q", got[0].Endpoint.Address)
				}
				if got[0].AppSequence.MessageNumber != 5 || got[0].AppSequence.InstanceID != 1077004800 {
					t.Fatalf("stored sequence = %+v", got[0].AppSequence)
				}
				if len(got[0].XAddrs) != 2 || got[0].XAddrs[0] != "http://192.0.2.15/onvif/device_service" || got[0].XAddrs[1] != "http://198.51.100.20/onvif/device_service" {
					t.Fatalf("xaddrs = %#v", got[0].XAddrs)
				}
				if got[0].Source != src {
					t.Fatalf("source = %s", got[0].Source)
				}
				return
			}
			if len(got) != 0 {
				t.Fatalf("devices = %+v, want Bye to remove the service", got)
			}
		})
	}
}

func TestOlderHelloDoesNotReplace(t *testing.T) {
	const addr = "urn:uuid:98190dc2-0890-4ef8-ac9a-5940995e6119"
	src := netip.MustParseAddr("192.0.2.15")
	cat := discover.NewCatalog()
	cat.Observe(mustParse(t, helloXML("1077004800", "", "5", addr, "http://198.51.100.20/a")), src, false)
	cat.Observe(mustParse(t, helloXML("1077004800", "", "4", addr, "http://198.51.100.20/b")), src, false)
	got := cat.Devices()
	if len(got) != 1 {
		t.Fatalf("devices = %d", len(got))
	}
	if len(got[0].XAddrs) != 1 || got[0].XAddrs[0] != "http://198.51.100.20/a" {
		t.Fatalf("xaddrs = %#v", got[0].XAddrs)
	}
	cat.Observe(mustParse(t, helloXML("1077004800", "", "6", addr, "http://198.51.100.20/c")), src, false)
	got = cat.Devices()
	if len(got) != 1 {
		t.Fatalf("devices = %d after a newer hello", len(got))
	}
	if len(got[0].XAddrs) != 1 || got[0].XAddrs[0] != "http://198.51.100.20/c" {
		t.Fatalf("newer hello xaddrs = %#v", got[0].XAddrs)
	}
	if got[0].AppSequence.MessageNumber != 6 {
		t.Fatalf("sequence = %+v", got[0].AppSequence)
	}
}

func TestByeRemovesOnlyTheNamedService(t *testing.T) {
	src := netip.MustParseAddr("192.0.2.15")
	cat := discover.NewCatalog()
	cat.Observe(mustParse(t, probeMatchesXML("10", "", "1", "urn:uuid:one", "http://198.51.100.20/onvif/device_service")), src, false)
	cat.Observe(mustParse(t, byeXML("10", "", "2", "urn:uuid:one")), src, false)
	got := cat.Devices()
	if len(got) != 1 {
		t.Fatalf("devices = %d, want the second service", len(got))
	}
	if got[0].Endpoint.Address != "urn:uuid:second-device" {
		t.Fatalf("address = %q", got[0].Endpoint.Address)
	}
}

func TestNATRewritesOtherHost(t *testing.T) {
	const addr = "urn:uuid:98190dc2-0890-4ef8-ac9a-5940995e6119"
	src := netip.MustParseAddr("192.0.2.15")
	cat := discover.NewCatalog()
	cat.Observe(mustParse(t, helloXML("1", "", "1", addr, "http://198.51.100.20/onvif/device_service")), src, true)
	got := cat.Devices()
	if len(got) != 1 || got[0].XAddrs[0] != "http://192.0.2.15/onvif/device_service" {
		t.Fatalf("xaddrs = %#v", got[0].XAddrs)
	}
}
