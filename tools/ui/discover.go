package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/deepch/onvif"
)

const (
	discoverBudget    = 20 * time.Second
	discoverMcastWait = 3 * time.Second
	discoverSweepWait = 2 * time.Second
)

var (
	prefixLoopback  = netip.MustParsePrefix("127.0.0.0/8")
	prefixLinkLocal = netip.MustParsePrefix("169.254.0.0/16")
)

// listenFunc opens the one UDP socket a search passes to Probe.
// Probe does not open a socket itself.
type listenFunc func() (onvif.PacketConn, error)

// prefixFunc returns local IPv4 prefixes before the subnet filter runs.
type prefixFunc func() ([]netip.Prefix, error)

func listenUDP4() (onvif.PacketConn, error) {
	conn, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return nil, err
	}
	pc, ok := conn.(onvif.PacketConn)
	if !ok {
		_ = conn.Close()
		return nil, errors.New("udp4 listener cannot probe")
	}
	return pc, nil
}

func closePacket(conn onvif.PacketConn) {
	if c, ok := conn.(io.Closer); ok {
		_ = c.Close()
	}
}

func (a *app) openPacket() (onvif.PacketConn, error) {
	a.mu.Lock()
	fn := a.listen
	a.mu.Unlock()
	if fn == nil {
		fn = listenUDP4
	}
	return fn()
}

func (a *app) localPrefixes() ([]netip.Prefix, error) {
	a.mu.Lock()
	fn := a.prefixes
	a.mu.Unlock()
	if fn == nil {
		fn = hostIPv4Prefixes
	}
	return fn()
}

func (a *app) handleDiscover(w http.ResponseWriter, r *http.Request) {
	if err := decodeJSON(w, r, &struct{}{}); err != nil {
		a.write(w, http.StatusBadRequest, &response{Error: "invalid JSON"}, "")
		return
	}
	start := time.Now()
	conn, err := a.openPacket()
	if err != nil {
		a.record("Listen", start, err, a.currentPassword())
		a.write(w, http.StatusBadGateway, &response{Error: err.Error(), Step: "Listen"}, a.currentPassword())
		return
	}
	defer closePacket(conn)

	prefixes, err := a.localPrefixes()
	if err != nil {
		a.record("Interfaces", start, err, a.currentPassword())
		a.write(w, http.StatusBadGateway, &response{Error: err.Error(), Step: "Interfaces"}, a.currentPassword())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), discoverBudget)
	defer cancel()
	cameras, err := discoverCameras(ctx, conn, prefixes, time.Now)
	a.record("Discover", start, err, a.currentPassword())
	if err != nil {
		a.write(w, http.StatusBadGateway, &response{Error: err.Error(), Step: "Discover"}, a.currentPassword())
		return
	}
	if err := a.updateSaved(func(s *savedFile) { s.Cameras = cameras }); err != nil {
		a.record("Save search", time.Now(), err, a.currentPassword())
	}
	a.write(w, http.StatusOK, &response{Cameras: cameras}, a.currentPassword())
}

// discoverCameras probes once on the WS-Discovery multicast address, then
// sweeps each allowed local prefix on the same socket. It stops when
// discoverBudget has passed since the search started, and it merges
// replies by endpoint.
func discoverCameras(ctx context.Context, conn onvif.PacketConn, prefixes []netip.Prefix, now func() time.Time) ([]cameraView, error) {
	if conn == nil {
		return nil, errors.New("nil packet connection")
	}
	if now == nil {
		now = time.Now
	}
	if ctx == nil {
		ctx = context.Background()
	}
	deadline := now().Add(discoverBudget)
	var all []onvif.Device

	found, err := onvif.Discover{}.Probe(ctx, conn, onvif.DiscoverOptions{
		NAT:  true,
		Wait: discoverMcastWait,
	})
	all = append(all, found...)
	if err != nil && ctx.Err() == nil {
		return mergeCameras(all), err
	}

	for _, prefix := range filterPrefixes(prefixes) {
		if deadline.Sub(now()) < discoverSweepWait {
			break
		}
		found, err = onvif.Discover{}.Probe(ctx, conn, onvif.DiscoverOptions{
			SubnetSweep: true,
			Subnet:      prefix,
			NAT:         true,
			Wait:        discoverSweepWait,
		})
		all = append(all, found...)
		if err != nil && ctx.Err() == nil {
			return mergeCameras(all), err
		}
	}
	return mergeCameras(all), nil
}

func hostIPv4Prefixes() ([]netip.Prefix, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var raw []netip.Prefix
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, addrErr := iface.Addrs()
		if addrErr != nil {
			continue
		}
		for _, addr := range addrs {
			ipnet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			prefix, ok := prefixFromIPNet(ipnet)
			if !ok {
				continue
			}
			raw = append(raw, prefix)
		}
	}
	return filterPrefixes(raw), nil
}

func prefixFromIPNet(n *net.IPNet) (netip.Prefix, bool) {
	if n == nil {
		return netip.Prefix{}, false
	}
	ip4 := n.IP.To4()
	if ip4 == nil {
		return netip.Prefix{}, false
	}
	addr, ok := netip.AddrFromSlice(ip4)
	if !ok {
		return netip.Prefix{}, false
	}
	ones, bits := n.Mask.Size()
	if bits == 128 {
		if ones < 96 {
			return netip.Prefix{}, false
		}
		ones -= 96
		bits = 32
	}
	if bits != 32 || ones < 0 || ones > 32 {
		return netip.Prefix{}, false
	}
	prefix := netip.PrefixFrom(addr, ones)
	if !prefix.IsValid() {
		return netip.Prefix{}, false
	}
	return prefix.Masked(), true
}

// filterPrefixes keeps local IPv4 unicast prefixes a sweep can finish.
// Loopback and 169.254.0.0/16 are dropped. A prefix with fewer than four
// usable hosts, or more than 1024, is dropped. Network and broadcast
// addresses are not counted as hosts.
func filterPrefixes(in []netip.Prefix) []netip.Prefix {
	seen := make(map[netip.Prefix]struct{}, len(in))
	out := make([]netip.Prefix, 0, len(in))
	for _, prefix := range in {
		if !prefix.IsValid() {
			continue
		}
		prefix = prefix.Masked()
		if !keepPrefix(prefix) {
			continue
		}
		if _, ok := seen[prefix]; ok {
			continue
		}
		seen[prefix] = struct{}{}
		out = append(out, prefix)
	}
	slices.SortFunc(out, func(a, b netip.Prefix) int {
		return strings.Compare(a.String(), b.String())
	})
	return out
}

func keepPrefix(prefix netip.Prefix) bool {
	if !prefix.IsValid() {
		return false
	}
	prefix = prefix.Masked()
	addr := prefix.Addr()
	if !addr.Is4() {
		return false
	}
	if addr.IsLoopback() || prefix.Overlaps(prefixLoopback) {
		return false
	}
	if addr.IsLinkLocalUnicast() || prefix.Overlaps(prefixLinkLocal) {
		return false
	}
	if !addr.IsGlobalUnicast() {
		return false
	}
	hosts := usableHosts(prefix)
	return hosts >= 4 && hosts <= 1024
}

func usableHosts(prefix netip.Prefix) uint64 {
	prefix = prefix.Masked()
	if !prefix.IsValid() || !prefix.Addr().Is4() {
		return 0
	}
	bits := prefix.Addr().BitLen() - prefix.Bits()
	if bits < 0 || bits > 32 {
		return 0
	}
	n := uint64(1) << uint(bits)
	if bits >= 2 {
		n -= 2
	}
	return n
}

func mergeCameras(devices []onvif.Device) []cameraView {
	out := make([]cameraView, 0, len(devices))
	index := make(map[string]int, len(devices))
	for _, dev := range devices {
		key := strings.TrimSpace(dev.Endpoint)
		if key == "" {
			continue
		}
		cam := cameraFrom(dev)
		if i, ok := index[key]; ok {
			prev := &out[i]
			if !prev.named && cam.named {
				prev.Name = cam.Name
				prev.named = true
			}
			if prev.Address == "" {
				prev.Address = cam.Address
			}
			if prev.XAddr == "" {
				prev.XAddr = cam.XAddr
			}
			if prev.Name == "" {
				prev.Name = cam.Name
			}
			continue
		}
		index[key] = len(out)
		out = append(out, cam)
	}
	return out
}

func cameraFrom(dev onvif.Device) cameraView {
	addr := ""
	if dev.Source.IsValid() {
		addr = dev.Source.String()
	}
	name := scopeName(dev.Scopes)
	named := name != ""
	if !named {
		name = addr
	}
	if name == "" {
		name = strings.TrimSpace(dev.Endpoint)
	}
	xaddr := firstXAddr(dev.XAddrs)
	if xaddr == "" && addr != "" {
		xaddr = "http://" + bracketHost(addr) + "/onvif/device_service"
	}
	return cameraView{
		Name:     name,
		Address:  addr,
		Endpoint: dev.Endpoint,
		XAddr:    xaddr,
		named:    named,
	}
}

func firstXAddr(addrs []string) string {
	for _, raw := range addrs {
		raw = strings.TrimSpace(raw)
		if raw != "" {
			return raw
		}
	}
	return ""
}

// scopeName returns the ONVIF name scope, with percent-encoding decoded.
// The scope is onvif://www.onvif.org/name/<name>.
func scopeName(scopes []string) string {
	for _, scope := range scopes {
		if name := oneScopeName(scope); name != "" {
			return name
		}
	}
	return ""
}

func oneScopeName(scope string) string {
	u, err := url.Parse(strings.TrimSpace(scope))
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i := 0; i < len(parts); i++ {
		if parts[i] != "name" || i+1 >= len(parts) {
			continue
		}
		name := strings.TrimSpace(strings.Join(parts[i+1:], "/"))
		if name != "" {
			return name
		}
	}
	return ""
}
