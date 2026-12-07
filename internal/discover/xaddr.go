package discover

import (
	"net/netip"
	"net/url"
	"strings"
)

// RewriteXAddr replaces the host of one XAddr with source when that host is
// loopback or empty. Any other host is returned unchanged unless nat is set,
// in which case that host is replaced too. The scheme, port, path, and query
// are kept. An empty scheme becomes http.
//
// source is the address that answered, not the address that was probed.
// An invalid source leaves the XAddr unchanged.
func RewriteXAddr(raw string, source netip.Addr, nat bool) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return raw
	}
	if !strings.Contains(raw, "://") && !strings.HasPrefix(raw, "/") {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if !nat && !loopbackOrEmpty(u.Hostname()) {
		return raw
	}
	if !source.IsValid() {
		return raw
	}
	source = source.Unmap()
	if source.Zone() != "" {
		source = source.WithZone("")
	}
	if u.Scheme == "" {
		u.Scheme = "http"
	}
	u.Host = joinHost(source, u.Port())
	return u.String()
}

func loopbackOrEmpty(host string) bool {
	host = strings.TrimSuffix(host, ".")
	if host == "" || strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return ip.Unmap().IsLoopback()
}

func joinHost(ip netip.Addr, port string) string {
	host := ip.String()
	if ip.Is6() {
		host = "[" + host + "]"
	}
	if port == "" {
		return host
	}
	return host + ":" + port
}
