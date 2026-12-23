package onvif

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"

	"github.com/deepch/onvif/internal/discover"
)

var errNilPacketConn = errors.New("onvif: nil packet connection")

// PacketConn is the piece of a UDP connection Discover reads and writes.
// Tests inject a fake. Probe does not listen and does not dial.
type PacketConn interface {
	ReadFrom(p []byte) (int, net.Addr, error)
	WriteTo(p []byte, addr net.Addr) (int, error)
	SetReadDeadline(t time.Time) error
}

// DiscoverOptions controls one discovery exchange.
type DiscoverOptions struct {
	// Address is one directed unicast destination, an IP or IP:port.
	// A bare IP uses port 3702. When Address is empty and SubnetSweep is
	// false, Probe sends one Probe to 239.255.255.250:3702.
	Address string

	// SubnetSweep walks Subnet and sends the Probe to each host.
	// The default is false. Probe does not sweep unless this is set.
	SubnetSweep bool

	// Subnet is the prefix the sweep walks. It is used only when
	// SubnetSweep is true.
	Subnet netip.Prefix

	// Port is the UDP port the sweep uses. Zero means port 3702.
	// Directed unicast takes its port from Address.
	Port int

	// NAT rewrites every XAddr host to the source address that answered.
	// Loopback and empty hosts are rewritten even when NAT is false.
	NAT bool

	// MessageID is the WS-Addressing message id. Empty generates one.
	MessageID string

	// Wait is how long Probe reads replies after the Probe is sent.
	// Zero means five seconds. A read timeout ends the exchange and is
	// not an error.
	Wait time.Duration
}

// Device is one target service learned from Hello or ProbeMatches.
// A Bye with a strictly newer application sequence removes that service
// before Probe returns.
type Device struct {
	// Endpoint is the WS-Addressing endpoint reference address.
	Endpoint string

	Types  []string
	Scopes []string

	// XAddrs are the device service URLs. A loopback or empty host is
	// rewritten to Source. Any other host is left as the camera wrote
	// it unless DiscoverOptions.NAT is set.
	XAddrs []string

	MetadataVersion uint64

	// Source is the address that answered, not the address that was probed.
	Source netip.Addr
}

// Discover is the WS-Discovery client.
//
// Probe speaks WS-Discovery April 2005 over SOAP 1.2 with WS-Addressing
// 2004/08, and sets mustUnderstand on Action and To. It probes
// dn:NetworkVideoTransmitter and tds:Device, and listens for Hello and
// Bye. Directed unicast targets one address. A subnet sweep exists only
// as an option and is off by default. Loopback and empty hosts are
// rewritten to the address that answered. Other hosts are left as the
// camera wrote them unless the caller opts into NAT rewrite.
type Discover struct{}

// Probe sends one Probe and returns the devices it heard.
//
// The Probe names dn:NetworkVideoTransmitter and tds:Device. conn is
// required. Probe does not open a socket and does not bind UDP 3702.
// Directed unicast sends to opt.Address when that is set and the sweep
// is off. The subnet sweep runs only when opt.SubnetSweep is set, and
// then it replaces that single send. Devices are ordered by endpoint
// address. When ctx ends during the read, Probe returns the devices
// already heard and the context error. Probe owns the read deadline until
// it returns. Set a new deadline before reusing conn. Replies with an
// explicit RelatesTo for a different exchange are ignored.
func (Discover) Probe(ctx context.Context, conn PacketConn, opt DiscoverOptions) ([]Device, error) {
	if conn == nil {
		return nil, errNilPacketConn
	}
	got, err := discover.Discover(ctx, packetConn{conn}, discover.Options{
		Address:     opt.Address,
		SubnetSweep: opt.SubnetSweep,
		Subnet:      opt.Subnet,
		Port:        opt.Port,
		NAT:         opt.NAT,
		MessageID:   opt.MessageID,
		Wait:        opt.Wait,
	})
	return toDevices(got), wrapErr(err)
}

// packetConn adapts the public connection to internal/discover.
// A nil PacketConn is rejected before this wrapper is built. A typed
// nil would panic on use, the same as a nil UDP connection.
type packetConn struct{ PacketConn }

func toDevices(in []discover.Device) []Device {
	if len(in) == 0 {
		return nil
	}
	out := make([]Device, len(in))
	for i, dev := range in {
		out[i] = Device{
			Endpoint:        dev.Endpoint.Address,
			Types:           copyStrings(dev.Types),
			Scopes:          copyStrings(dev.Scopes),
			XAddrs:          copyStrings(dev.XAddrs),
			MetadataVersion: dev.MetadataVersion,
			Source:          dev.Source,
		}
	}
	return out
}

func copyStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func wrapErr(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("onvif: %w", err)
}
