package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deepch/onvif"
)

func TestDiscoverUsesFakeConn(t *testing.T) {
	app := newApp()
	app.open = func(onvif.Config) (*onvif.Session, error) {
		t.Fatal("Open was called")
		return nil, nil
	}
	app.dial = refuseDial(t)
	app.password = "pw-9f3c2a"
	fake := &fakeConn{}
	opens := 0
	app.listen = func() (onvif.PacketConn, error) {
		opens++
		return fake, nil
	}
	srv := testServer(t, app)
	res, body := postJSON(t, srv.URL+"/api/discover", `{}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d body %s", res.StatusCode, body)
	}
	writes, reads, firstN, firstAddr := fake.snapshot()
	if reads < 1 || writes < 1 {
		t.Fatal("Probe was not asked to run")
	}
	if opens != 1 {
		t.Fatalf("sockets opened %d", opens)
	}
	if firstN != 1 || firstAddr != "239.255.255.250:3702" {
		t.Fatalf("first probe writes %d addr %q", firstN, firstAddr)
	}
	for _, addr := range fake.addrs() {
		ip := addrIP(addr)
		if !ip.IsValid() {
			continue
		}
		if ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			t.Fatalf("probe sent to %s", addr)
		}
	}
	if strings.Contains(string(body), "pw-9f3c2a") {
		t.Fatalf("password leaked: %s", body)
	}
}

func TestPrefixFilterDropsLoopbackAndLinkLocal(t *testing.T) {
	in := []netip.Prefix{
		netip.MustParsePrefix("127.0.0.1/8"),
		netip.MustParsePrefix("127.0.0.0/24"),
		netip.MustParsePrefix("169.254.12.1/16"),
		netip.MustParsePrefix("169.254.1.20/24"),
		netip.MustParsePrefix("192.0.2.10/24"),
		netip.MustParsePrefix("192.0.2.20/24"),
		netip.MustParsePrefix("10.1.2.3/29"),
		netip.MustParsePrefix("10.8.0.1/22"),
		netip.MustParsePrefix("10.0.0.1/30"),
		netip.MustParsePrefix("10.0.0.1/31"),
		netip.MustParsePrefix("10.0.0.1/32"),
		netip.MustParsePrefix("10.4.0.1/21"),
		netip.MustParsePrefix("0.0.0.0/24"),
		netip.MustParsePrefix("224.0.0.1/24"),
		netip.MustParsePrefix("2001:db8::/64"),
	}
	got := prefixStrings(filterPrefixes(in))
	want := []string{"10.1.2.0/29", "10.8.0.0/22", "192.0.2.0/24"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("prefixes = %v, want %v", got, want)
	}
}

func TestDiscoverStopsAtBudget(t *testing.T) {
	start := time.Unix(1_700_000_000, 0)
	n := 0
	now := func() time.Time {
		n++
		if n <= 2 {
			return start
		}
		return start.Add(discoverBudget)
	}
	fake := &fakeConn{}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := discoverCameras(ctx, fake, []netip.Prefix{
		netip.MustParsePrefix("192.0.2.0/29"),
		netip.MustParsePrefix("198.51.100.0/29"),
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	_, reads, _, _ := fake.snapshot()
	if reads != 2 {
		t.Fatalf("probes %d, want multicast plus one sweep", reads)
	}
	for _, addr := range fake.addrs() {
		ip := addrIP(addr)
		if netip.MustParsePrefix("198.51.100.0/29").Contains(ip) {
			t.Fatalf("swept %s after the budget", addr)
		}
	}
}

func TestMergeCamerasUsesNameScope(t *testing.T) {
	src := netip.MustParseAddr("192.0.2.15")
	other := netip.MustParseAddr("192.0.2.16")
	got := mergeCameras([]onvif.Device{
		{
			Endpoint: "urn:uuid:cam",
			Scopes:   []string{"onvif://www.onvif.org/type/video_encoder"},
			XAddrs:   []string{"http://192.0.2.15/onvif/device_service"},
			Source:   src,
		},
		{
			Endpoint: "urn:uuid:cam",
			Scopes:   []string{"onvif://www.onvif.org/name/Front%20Door"},
			XAddrs:   []string{"http://192.0.2.15/onvif/device_service"},
			Source:   src,
		},
		{
			Endpoint: "urn:uuid:other",
			XAddrs:   []string{"http://192.0.2.16/onvif/device_service"},
			Source:   other,
		},
	})
	if len(got) != 2 {
		t.Fatalf("cameras %d", len(got))
	}
	if got[0].Name != "Front Door" || got[0].Address != "192.0.2.15" {
		t.Fatalf("first camera %+v", got[0])
	}
	if got[0].XAddr != "http://192.0.2.15/onvif/device_service" {
		t.Fatalf("xaddr %q", got[0].XAddr)
	}
	if got[1].Name != "192.0.2.16" || got[1].Endpoint != "urn:uuid:other" {
		t.Fatalf("second camera %+v", got[1])
	}
}

func TestHostPrefixesSkipLoopback(t *testing.T) {
	got, err := hostIPv4Prefixes()
	if err != nil {
		t.Fatal(err)
	}
	for _, prefix := range got {
		if prefix.Overlaps(prefixLoopback) || prefix.Overlaps(prefixLinkLocal) {
			t.Fatalf("kept %s", prefix)
		}
		hosts := usableHosts(prefix)
		if hosts < 4 || hosts > 1024 {
			t.Fatalf("kept %s with %d hosts", prefix, hosts)
		}
	}
}

func prefixStrings(in []netip.Prefix) []string {
	out := make([]string, len(in))
	for i, prefix := range in {
		out[i] = prefix.String()
	}
	return out
}

func addrIP(addr net.Addr) netip.Addr {
	if addr == nil {
		return netip.Addr{}
	}
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		host = addr.String()
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return ip.Unmap()
}

// fakeConn records Probe writes. It does not bind a UDP port.
type fakeConn struct {
	mu        sync.Mutex
	writes    []net.Addr
	reads     int
	firstN    int
	firstAddr string
}

func (f *fakeConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	f.mu.Lock()
	f.writes = append(f.writes, addr)
	f.mu.Unlock()
	return len(p), nil
}

func (f *fakeConn) ReadFrom(p []byte) (int, net.Addr, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if f.reads == 1 {
		f.firstN = len(f.writes)
		if len(f.writes) > 0 {
			f.firstAddr = f.writes[0].String()
		}
	}
	return 0, nil, fakeTimeout{}
}

func (f *fakeConn) SetReadDeadline(time.Time) error { return nil }

func (f *fakeConn) snapshot() (writes, reads, firstN int, firstAddr string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.writes), f.reads, f.firstN, f.firstAddr
}

func (f *fakeConn) addrs() []net.Addr {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]net.Addr, len(f.writes))
	copy(out, f.writes)
	return out
}

type fakeTimeout struct{}

func (fakeTimeout) Error() string   { return "i/o timeout" }
func (fakeTimeout) Timeout() bool   { return true }
func (fakeTimeout) Temporary() bool { return true }

func TestPageIsSearchScreen(t *testing.T) {
	srv := testServer(t, newApp())
	res, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d", res.StatusCode)
	}
	buf, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	page := string(buf)
	headerEnd := strings.Index(page, "</header>")
	if headerEnd < 0 {
		t.Fatal("page has no header")
	}
	header := page[:headerEnd]
	if !strings.Contains(header, ">onvif<") {
		t.Fatal("header has no program name")
	}
	if !strings.Contains(header, "Debug log") || !strings.Contains(header, "Full test") {
		t.Fatal("debug and full test are not in the top bar")
	}
	if strings.Contains(header, `type="password"`) {
		t.Fatal("password field is in the header")
	}
	bodyStart := strings.Index(page, "<body")
	if bodyStart < 0 {
		t.Fatal("page has no body")
	}
	bodyClose := strings.Index(page[bodyStart:], ">")
	body := strings.TrimSpace(page[bodyStart+bodyClose+1:])
	if !strings.HasPrefix(body, "<header") {
		t.Fatal("page does not start with the header")
	}
	asideStart := strings.Index(page, "<aside")
	asideEnd := strings.Index(page, "</aside>")
	if asideStart < 0 || asideEnd < asideStart {
		t.Fatal("devices column is missing")
	}
	aside := page[asideStart:asideEnd]
	if !strings.Contains(aside, ">Search<") || !strings.Contains(aside, `type="password"`) {
		t.Fatal("search and login are not beside the cameras")
	}
	if strings.Contains(page, "<h2>Services</h2>") || strings.Contains(page, "GetSystemDateAndTime") || strings.Contains(page, "GetCapabilities") {
		t.Fatal("page dumps services")
	}
	if !strings.Contains(page, `type="password"`) {
		t.Fatal("password field is missing")
	}
	if !strings.Contains(page, "Searching…") {
		t.Fatal("searching label is missing")
	}
	if !strings.Contains(page, `id="search-empty"`) || !strings.Contains(page, "Search the local network.") || !strings.Contains(page, "Pick a camera") || !strings.Contains(page, "No cameras found.") {
		t.Fatal("empty states are missing")
	}
	if strings.Index(page, `id="cameras"`) > strings.Index(page, `for="address"`) {
		t.Fatal("address is above the camera list")
	}
	cardStart := strings.Index(page, `class="card"`)
	cardEnd := strings.Index(page, "</section>")
	if cardStart < 0 || cardEnd < cardStart {
		t.Fatal("card is missing")
	}
	card := page[cardStart:cardEnd]
	if strings.Contains(card, "<pre") || strings.Contains(strings.ToLower(card), "json") {
		t.Fatal("card contains JSON")
	}
	if !strings.Contains(page, "<details") || !strings.Contains(page, ">Details<") {
		t.Fatal("details are missing")
	}
	if strings.Contains(page, "<details open") {
		t.Fatal("details start open")
	}
	if strings.Contains(page, "rtsp://") {
		t.Fatal("page embeds a stream URL")
	}
}

func TestStylesheet(t *testing.T) {
	srv := testServer(t, newApp())
	res, err := http.Get(srv.URL + "/app.css")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d", res.StatusCode)
	}
	if got := res.Header.Get("Content-Type"); got != "text/css; charset=utf-8" {
		t.Fatalf("content type %q", got)
	}
	buf, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	css := string(buf)
	for _, needle := range []string{"#f4f6f9", "#1d2733", "#2563eb", "56px", "16 / 9", "1380px"} {
		if !strings.Contains(css, needle) {
			t.Fatalf("css missing %s", needle)
		}
	}
}
