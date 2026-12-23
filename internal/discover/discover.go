package discover

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

// PacketConn is the piece of a UDP connection Discover reads and writes.
// Tests inject a fake. Discover does not listen and does not dial.
type PacketConn interface {
	ReadFrom(p []byte) (int, net.Addr, error)
	WriteTo(p []byte, addr net.Addr) (int, error)
	SetReadDeadline(t time.Time) error
}

// Options controls one discovery exchange.
type Options struct {
	// Address is one directed unicast destination, an IP or IP:port.
	// A bare IP uses port 3702. When Address is empty and SubnetSweep is
	// false, Discover sends one Probe to 239.255.255.250:3702.
	Address string

	// SubnetSweep walks Subnet and sends the Probe to each host.
	// The default is false. Discover does not call Sweep unless this is set.
	SubnetSweep bool

	// Subnet is the prefix Sweep walks. It is used only when SubnetSweep
	// is true.
	Subnet netip.Prefix

	// Port is the UDP port Sweep uses. Zero means port 3702.
	// Directed unicast takes its port from Address.
	Port int

	// NAT rewrites every XAddr host to the source address that answered.
	// Loopback and empty hosts are rewritten even when NAT is false.
	NAT bool

	// MessageID is the WS-Addressing message id. Empty generates one.
	MessageID string

	// Wait is how long Discover reads replies after the Probe is sent.
	// Zero means five seconds. A read timeout ends the exchange and is
	// not an error.
	Wait time.Duration
}

const defaultWait = 5 * time.Second

// Discover sends one Probe and collects ProbeMatches, Hello, and Bye.
//
// The Probe goes to Address when that is set. Otherwise it goes once to
// the WS-Discovery multicast address. Sweep is called only when
// opt.SubnetSweep is true, and then it replaces that single send.
// conn is required. Discover does not open a socket.
func Discover(ctx context.Context, conn PacketConn, opt Options) ([]Device, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, errors.New("discover: nil packet connection")
	}
	id := strings.TrimSpace(opt.MessageID)
	if id == "" {
		var err error
		id, err = newMessageID()
		if err != nil {
			return nil, err
		}
	}
	probe, err := BuildProbe(id)
	if err != nil {
		return nil, err
	}
	// The subnet walk is opt-in. The default path sends one datagram.
	if opt.SubnetSweep {
		port := opt.Port
		if port == 0 {
			port = Port
		}
		if err := Sweep(ctx, conn, opt.Subnet, port, probe); err != nil {
			return nil, err
		}
	} else if err := writeOne(conn, probe, opt.Address); err != nil {
		return nil, err
	}
	opt.MessageID = id
	return collect(ctx, conn, opt)
}

func writeOne(conn PacketConn, probe []byte, address string) error {
	var dst net.Addr
	if strings.TrimSpace(address) == "" {
		dst = &net.UDPAddr{IP: net.IP{239, 255, 255, 250}, Port: Port}
	} else {
		var err error
		dst, err = parseUDPAddr(address, Port)
		if err != nil {
			return err
		}
	}
	_, err := conn.WriteTo(probe, dst)
	return err
}

func parseUDPAddr(address string, defaultPort int) (*net.UDPAddr, error) {
	host := address
	port := defaultPort
	if h, p, err := net.SplitHostPort(address); err == nil {
		n, nerr := strconv.Atoi(p)
		if nerr != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("discover: bad port in %q", address)
		}
		host = h
		port = n
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return nil, fmt.Errorf("discover: address %q must be an IP", address)
	}
	return &net.UDPAddr{IP: ip.AsSlice(), Port: port}, nil
}

func collect(ctx context.Context, conn PacketConn, opt Options) ([]Device, error) {
	wait := opt.Wait
	if wait <= 0 {
		wait = defaultWait
	}
	deadline := time.Now().Add(wait)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	if err := conn.SetReadDeadline(deadline); err != nil {
		return nil, err
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { defer close(done); _ = conn.SetReadDeadline(time.Now()) })
	defer func() {
		if !stop() {
			<-done
		}
	}()
	cat := NewCatalog()
	buf := make([]byte, 65535)
	for {
		if err := ctx.Err(); err != nil {
			return cat.Devices(), err
		}
		n, addr, err := conn.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil {
				return cat.Devices(), ctx.Err()
			}
			if readDone(err) {
				if d, ok := ctx.Deadline(); ok && !time.Now().Before(d) {
					return cat.Devices(), context.DeadlineExceeded
				}
				return cat.Devices(), nil
			}
			return cat.Devices(), fmt.Errorf("discover: read: %w", err)
		}
		if n == 0 {
			continue
		}
		msg, err := Parse(buf[:n])
		if err != nil {
			continue
		}
		if msg.Kind == KindProbeMatches && msg.RelatesTo != "" && msg.RelatesTo != opt.MessageID {
			continue
		}
		cat.Observe(msg, addrIP(addr), opt.NAT)
	}
}

func readDone(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func addrIP(addr net.Addr) netip.Addr {
	if addr == nil {
		return netip.Addr{}
	}
	switch v := addr.(type) {
	case *net.UDPAddr:
		return ipFrom(v.IP)
	case *net.IPAddr:
		return ipFrom(v.IP)
	default:
		host := addr.String()
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		ip, err := netip.ParseAddr(host)
		if err != nil {
			return netip.Addr{}
		}
		return ip.Unmap()
	}
}

func ipFrom(ip net.IP) netip.Addr {
	if len(ip) == 0 {
		return netip.Addr{}
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return netip.Addr{}
	}
	return addr.Unmap()
}

// Sweep sends probe to each host of prefix at port.
//
// Discover calls Sweep only when Options.SubnetSweep is set. The default
// discover path does not call Sweep and does not walk a subnet. An IPv4
// prefix shorter than /31 skips the network and broadcast addresses. A
// prefix with more than 1024 addresses is rejected.
func Sweep(ctx context.Context, conn PacketConn, prefix netip.Prefix, port int, probe []byte) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if conn == nil {
		return errors.New("discover: nil packet connection")
	}
	if len(probe) == 0 {
		return errors.New("discover: empty probe")
	}
	if port == 0 {
		port = Port
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("discover: bad port %d", port)
	}
	prefix = prefix.Masked()
	if !prefix.IsValid() {
		return errors.New("discover: subnet sweep requires a prefix")
	}
	// One unreachable host must not cancel the rest of the subnet.
	// Collect still runs when at least one probe was sent.
	sent := 0
	var sendErr error
	err := walk(ctx, prefix, func(ip netip.Addr) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		dst := &net.UDPAddr{IP: ip.AsSlice(), Port: port}
		if _, err := conn.WriteTo(probe, dst); err != nil {
			if sendErr == nil {
				sendErr = fmt.Errorf("discover: sweep %s: %w", ip, err)
			}
			return nil
		}
		sent++
		return nil
	})
	if err != nil {
		return err
	}
	if sent == 0 {
		if sendErr != nil {
			return sendErr
		}
		return errors.New("discover: sweep sent nothing")
	}
	return nil
}

func walk(ctx context.Context, prefix netip.Prefix, fn func(netip.Addr) error) error {
	base := prefix.Addr()
	hostBits := base.BitLen() - prefix.Bits()
	if hostBits < 0 {
		return fmt.Errorf("discover: subnet %s is invalid", prefix)
	}
	if hostBits > 10 {
		return fmt.Errorf("discover: subnet %s has more than 1024 addresses", prefix)
	}
	count := 1 << hostBits
	// IPv4 network and broadcast addresses are not hosts below /31.
	skipEnds := base.Is4() && hostBits >= 2
	for i := 0; i < count; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if skipEnds && (i == 0 || i == count-1) {
			continue
		}
		if err := fn(addOffset(base, i)); err != nil {
			return err
		}
	}
	return nil
}

func addOffset(base netip.Addr, off int) netip.Addr {
	if off == 0 {
		return base
	}
	if base.Is4() {
		b := base.As4()
		n := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
		n += uint32(off)
		var out [4]byte
		out[0] = byte(n >> 24)
		out[1] = byte(n >> 16)
		out[2] = byte(n >> 8)
		out[3] = byte(n)
		return netip.AddrFrom4(out)
	}
	b := base.As16()
	carry := off
	for i := 15; i >= 0 && carry > 0; i-- {
		sum := int(b[i]) + carry
		b[i] = byte(sum)
		carry = sum >> 8
	}
	return netip.AddrFrom16(b)
}
