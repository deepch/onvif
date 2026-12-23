package discover_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/deepch/onvif/internal/discover"
)

// memConn keeps datagrams in memory. It does not bind a UDP port.
type memConn struct {
	writes []memPacket
	reads  []memPacket
	rd     int
}

type memPacket struct {
	data []byte
	addr net.Addr
}

func (c *memConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	c.writes = append(c.writes, memPacket{data: append([]byte(nil), p...), addr: addr})
	return len(p), nil
}

func (c *memConn) ReadFrom(p []byte) (int, net.Addr, error) {
	if c.rd >= len(c.reads) {
		return 0, nil, memTimeout{}
	}
	in := c.reads[c.rd]
	c.rd++
	if len(p) < len(in.data) {
		return 0, in.addr, errors.New("short buffer")
	}
	copy(p, in.data)
	return len(in.data), in.addr, nil
}

func (c *memConn) SetReadDeadline(time.Time) error { return nil }

type memTimeout struct{}

func (memTimeout) Error() string   { return "i/o timeout" }
func (memTimeout) Timeout() bool   { return true }
func (memTimeout) Temporary() bool { return true }

func TestDirectedUnicastUsesInjectedConn(t *testing.T) {
	const (
		target = "192.0.2.10:3702"
		xaddrs = "http://127.0.0.1/onvif/device_service http://198.51.100.20/onvif/device_service"
		epr    = "urn:uuid:98190dc2-0890-4ef8-ac9a-5940995e6119"
	)
	// The reply is from a different address than the probed target, so the
	// rewrite has to use the sender and not the destination.
	from := &net.UDPAddr{IP: net.ParseIP("192.0.2.15"), Port: discover.Port}
	conn := &memConn{
		reads: []memPacket{
			{data: []byte("not xml"), addr: from},
			{data: []byte(probeMatchesXML("1077004800", "", "5", epr, xaddrs)), addr: from},
			{data: []byte(byeXML("1077004800", "", "4", epr)), addr: from},
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got, err := discover.Discover(ctx, conn, discover.Options{
		Address:   target,
		MessageID: goldenMessageID,
		// A prefix is present and still must not be walked.
		Subnet: netip.MustParsePrefix("192.0.2.0/29"),
	})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(conn.writes) != 1 {
		t.Fatalf("writes = %d, want one directed probe", len(conn.writes))
	}
	if conn.writes[0].addr.String() != target {
		t.Fatalf("destination = %s, want %s", conn.writes[0].addr, target)
	}
	want, err := discover.BuildProbe(goldenMessageID)
	if err != nil {
		t.Fatalf("BuildProbe: %v", err)
	}
	if !bytes.Equal(conn.writes[0].data, want) {
		t.Fatalf("probe payload mismatch\n%s", conn.writes[0].data)
	}
	if len(got) != 2 {
		t.Fatalf("devices = %d, want both services after the older Bye", len(got))
	}
	var device discover.Device
	for _, dev := range got {
		if dev.Endpoint.Address == epr {
			device = dev
		}
	}
	if device.Endpoint.Address == "" {
		t.Fatal("missing endpoint")
	}
	if len(device.XAddrs) != 2 || device.XAddrs[0] != "http://192.0.2.15/onvif/device_service" || device.XAddrs[1] != "http://198.51.100.20/onvif/device_service" {
		t.Fatalf("xaddrs = %#v", device.XAddrs)
	}
	if !strings.Contains(device.Endpoint.InnerXML, "ReferenceParameters") {
		t.Fatalf("endpoint reference dropped: %s", device.Endpoint.InnerXML)
	}
	if device.AppSequence.MessageNumber != 5 {
		t.Fatalf("sequence = %+v", device.AppSequence)
	}
}

func TestDiscoverDoesNotSweepUnlessAsked(t *testing.T) {
	conn := &memConn{}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got, err := discover.Discover(ctx, conn, discover.Options{
		MessageID: goldenMessageID,
		Subnet:    netip.MustParsePrefix("192.0.2.0/29"),
	})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("devices = %d", len(got))
	}
	if len(conn.writes) != 1 {
		t.Fatalf("writes = %d, want one multicast probe", len(conn.writes))
	}
	if conn.writes[0].addr.String() != "239.255.255.250:3702" {
		t.Fatalf("destination = %s", conn.writes[0].addr)
	}
}

type failHostConn struct {
	memConn
	bad string
}

func (c *failHostConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	if addr != nil && addr.String() == c.bad {
		return 0, errors.New("no route to host")
	}
	return c.memConn.WriteTo(p, addr)
}

func TestSweepContinuesAfterSendError(t *testing.T) {
	conn := &failHostConn{bad: "192.0.2.1:3702"}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := discover.Discover(ctx, conn, discover.Options{
		SubnetSweep: true,
		Subnet:      netip.MustParsePrefix("192.0.2.0/30"),
		MessageID:   goldenMessageID,
		Wait:        time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(conn.writes) != 1 || conn.writes[0].addr.String() != "192.0.2.2:3702" {
		t.Fatalf("writes = %+v", conn.writes)
	}
}

func TestSweepErrorsWhenEverySendFails(t *testing.T) {
	conn := &failHostConn{bad: "192.0.2.1:3702"}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// A /32 has one host, so a failed send fails the sweep.
	_, err := discover.Discover(ctx, conn, discover.Options{
		SubnetSweep: true,
		Subnet:      netip.MustParsePrefix("192.0.2.1/32"),
		MessageID:   goldenMessageID,
		Wait:        time.Millisecond,
	})
	if err == nil || !strings.Contains(err.Error(), "192.0.2.1") {
		t.Fatalf("Discover err = %v", err)
	}
	if len(conn.writes) != 0 {
		t.Fatalf("writes = %d", len(conn.writes))
	}
}

func TestDiscoverNATUsesSourceAddress(t *testing.T) {
	const epr = "urn:uuid:98190dc2-0890-4ef8-ac9a-5940995e6119"
	from := &net.UDPAddr{IP: net.ParseIP("192.0.2.15"), Port: discover.Port}
	conn := &memConn{
		reads: []memPacket{{
			data: []byte(helloXML("1", "", "1", epr, "http://198.51.100.20:81/onvif/device_service")),
			addr: from,
		}},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got, err := discover.Discover(ctx, conn, discover.Options{
		Address:   "192.0.2.10",
		MessageID: goldenMessageID,
		NAT:       true,
	})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(conn.writes) != 1 || conn.writes[0].addr.String() != "192.0.2.10:3702" {
		t.Fatalf("writes = %+v", conn.writes)
	}
	if len(got) != 1 || got[0].XAddrs[0] != "http://192.0.2.15:81/onvif/device_service" {
		t.Fatalf("xaddrs = %#v", got[0].XAddrs)
	}
}

func TestIgnorePreviousProbe(t *testing.T) {
	conn := &memConn{reads: []memPacket{{data: []byte(probeMatchesXML("1", "", "1", "urn:uuid:old", "http://192.0.2.1/")), addr: &net.UDPAddr{IP: net.ParseIP("192.0.2.1")}}}}
	got, err := discover.Discover(t.Context(), conn, discover.Options{MessageID: "urn:uuid:new"})
	if err != nil || len(got) != 0 {
		t.Fatalf("%v %v", got, err)
	}
}
