package onvif_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/deepch/onvif"
	"github.com/deepch/onvif/internal/discover"
)

const probeMessageID = "uuid:00000000-0000-4000-8000-000000000001"

// memConn keeps datagrams in memory. It does not bind a UDP port.
type memConn struct {
	writes   []memPacket
	reads    []memPacket
	rd       int
	deadline time.Time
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

func (c *memConn) SetReadDeadline(t time.Time) error {
	c.deadline = t
	return nil
}

type memTimeout struct{}

func (memTimeout) Error() string   { return "i/o timeout" }
func (memTimeout) Timeout() bool   { return true }
func (memTimeout) Temporary() bool { return true }

func TestProbeDirectedUnicastReturnsHeardDevices(t *testing.T) {
	const (
		target = "192.0.2.10:3702"
		xaddrs = "http://127.0.0.1/onvif/device_service http://198.51.100.20/onvif/device_service"
		epr    = "urn:uuid:98190dc2-0890-4ef8-ac9a-5940995e6119"
	)
	from := &net.UDPAddr{IP: net.ParseIP("192.0.2.15"), Port: 3702}
	conn := &memConn{
		reads: []memPacket{
			{data: []byte("not xml"), addr: from},
			{data: []byte(probeMatchesXML("1077004800", "", "5", epr, xaddrs)), addr: from},
			{data: []byte(byeXML("1077004800", "", "4", epr)), addr: from},
		},
	}
	got, err := probe(t, conn, onvif.DiscoverOptions{
		Address:   target,
		MessageID: probeMessageID,
		Wait:      50 * time.Millisecond,
		// A prefix is present and still must not be walked.
		Subnet: netip.MustParsePrefix("192.0.2.0/29"),
	})
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if len(conn.writes) != 1 {
		t.Fatalf("writes = %d, want one directed probe", len(conn.writes))
	}
	if conn.writes[0].addr.String() != target {
		t.Fatalf("destination = %s, want %s", conn.writes[0].addr, target)
	}
	assertRealProbe(t, conn.writes[0].data)
	if conn.deadline.IsZero() {
		t.Fatal("Probe did not bound the read")
	}
	if len(got) != 2 {
		t.Fatalf("devices = %d, want both services after the older Bye", len(got))
	}
	device := findDevice(t, got, epr)
	if strings.Join(device.Types, " ") != "dn:NetworkVideoTransmitter tds:Device" {
		t.Fatalf("types = %#v", device.Types)
	}
	if len(device.XAddrs) != 2 || device.XAddrs[0] != "http://192.0.2.15/onvif/device_service" || device.XAddrs[1] != "http://198.51.100.20/onvif/device_service" {
		t.Fatalf("xaddrs = %#v", device.XAddrs)
	}
	if device.MetadataVersion != 10 {
		t.Fatalf("metadata = %d", device.MetadataVersion)
	}
	if device.Source != netip.MustParseAddr("192.0.2.15") {
		t.Fatalf("source = %s", device.Source)
	}
	second := findDevice(t, got, "urn:uuid:second-device")
	if len(second.XAddrs) != 1 || second.XAddrs[0] != "http://198.51.100.21/onvif/device_service" {
		t.Fatalf("second xaddrs = %#v", second.XAddrs)
	}
}

func TestProbeDoesNotSweepUnlessAsked(t *testing.T) {
	conn := &memConn{}
	got, err := probe(t, conn, onvif.DiscoverOptions{
		MessageID: probeMessageID,
		Subnet:    netip.MustParsePrefix("192.0.2.0/29"),
	})
	if err != nil {
		t.Fatalf("Probe: %v", err)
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
	assertRealProbe(t, conn.writes[0].data)
}

func TestProbeSubnetSweepUsesInjectedConn(t *testing.T) {
	conn := &memConn{}
	got, err := probe(t, conn, onvif.DiscoverOptions{
		MessageID:   probeMessageID,
		SubnetSweep: true,
		Subnet:      netip.MustParsePrefix("192.0.2.0/30"),
	})
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("devices = %d", len(got))
	}
	if len(conn.writes) != 2 {
		t.Fatalf("writes = %d, want the two hosts in 192.0.2.0/30", len(conn.writes))
	}
	if conn.writes[0].addr.String() != "192.0.2.1:3702" || conn.writes[1].addr.String() != "192.0.2.2:3702" {
		t.Fatalf("destinations = %s %s", conn.writes[0].addr, conn.writes[1].addr)
	}
	for _, pkt := range conn.writes {
		if pkt.addr.String() == "239.255.255.250:3702" {
			t.Fatal("sweep also sent the multicast probe")
		}
		assertRealProbe(t, pkt.data)
	}
}

func TestProbeSweepRequiresPrefix(t *testing.T) {
	conn := &memConn{}
	_, err := probe(t, conn, onvif.DiscoverOptions{SubnetSweep: true})
	if err == nil {
		t.Fatal("sweep without a prefix succeeded")
	}
	if len(conn.writes) != 0 {
		t.Fatalf("writes = %d", len(conn.writes))
	}
}

func TestProbeHelloAndNewerBye(t *testing.T) {
	const (
		kept = "urn:uuid:kept-device"
		gone = "urn:uuid:gone-device"
	)
	from := &net.UDPAddr{IP: net.ParseIP("192.0.2.15"), Port: 3702}
	conn := &memConn{
		reads: []memPacket{
			{data: []byte(helloXML("1", "", "1", gone, "http://192.0.2.15/onvif/device_service")), addr: from},
			{data: []byte(helloXML("1", "", "1", kept, "http://192.0.2.16/onvif/device_service")), addr: from},
			{data: []byte(byeXML("1", "", "2", gone)), addr: from},
		},
	}
	got, err := probe(t, conn, onvif.DiscoverOptions{
		Address:   "192.0.2.10",
		MessageID: probeMessageID,
	})
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if len(conn.writes) != 1 || conn.writes[0].addr.String() != "192.0.2.10:3702" {
		t.Fatalf("writes = %+v", conn.writes)
	}
	if len(got) != 1 || got[0].Endpoint != kept {
		t.Fatalf("devices = %+v", got)
	}
	if len(got[0].XAddrs) != 1 || got[0].XAddrs[0] != "http://192.0.2.16/onvif/device_service" {
		t.Fatalf("xaddrs = %#v", got[0].XAddrs)
	}
}

func TestProbeNATUsesSourceAddress(t *testing.T) {
	const epr = "urn:uuid:98190dc2-0890-4ef8-ac9a-5940995e6119"
	from := &net.UDPAddr{IP: net.ParseIP("192.0.2.15"), Port: 3702}
	conn := &memConn{
		reads: []memPacket{{
			data: []byte(helloXML("1", "", "1", epr, "http://198.51.100.20:81/onvif/device_service")),
			addr: from,
		}},
	}
	got, err := probe(t, conn, onvif.DiscoverOptions{
		Address:   "192.0.2.10",
		MessageID: probeMessageID,
		NAT:       true,
	})
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if len(got) != 1 || got[0].XAddrs[0] != "http://192.0.2.15:81/onvif/device_service" {
		t.Fatalf("xaddrs = %#v", got[0].XAddrs)
	}
}

func TestProbeNilConn(t *testing.T) {
	done := make(chan error, 1)
	go func() {
		_, err := onvif.Discover{}.Probe(context.Background(), nil, onvif.DiscoverOptions{})
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "nil packet connection") {
			t.Fatalf("Probe error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Probe did not return")
	}
}

func TestProbeCancelledContextSendsNothing(t *testing.T) {
	conn := &memConn{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	go func() {
		_, err := onvif.Discover{}.Probe(ctx, conn, onvif.DiscoverOptions{MessageID: probeMessageID})
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Probe error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Probe did not return")
	}
	if len(conn.writes) != 0 {
		t.Fatalf("cancelled Probe sent %d datagrams", len(conn.writes))
	}
}

func probe(t *testing.T, conn onvif.PacketConn, opt onvif.DiscoverOptions) ([]onvif.Device, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	type result struct {
		devs []onvif.Device
		err  error
	}
	done := make(chan result, 1)
	go func() {
		devs, err := onvif.Discover{}.Probe(ctx, conn, opt)
		done <- result{devs, err}
	}()
	select {
	case got := <-done:
		return got.devs, got.err
	case <-time.After(3 * time.Second):
		t.Fatal("Probe did not return")
	}
	return nil, nil
}

func findDevice(t *testing.T, devices []onvif.Device, endpoint string) onvif.Device {
	t.Helper()
	for _, dev := range devices {
		if dev.Endpoint == endpoint {
			return dev
		}
	}
	t.Fatalf("missing endpoint %s", endpoint)
	return onvif.Device{}
}

func assertRealProbe(t *testing.T, payload []byte) {
	t.Helper()
	want, err := discover.BuildProbe(probeMessageID)
	if err != nil {
		t.Fatalf("BuildProbe: %v", err)
	}
	if !bytes.Equal(payload, want) {
		t.Fatalf("probe was not built by internal/discover\n%s", payload)
	}
	if !bytes.Contains(payload, []byte("dn:NetworkVideoTransmitter")) || !bytes.Contains(payload, []byte("tds:Device")) || !bytes.Contains(payload, []byte("mustUnderstand")) {
		t.Fatalf("probe contract missing\n%s", payload)
	}
}

func probeMatchesXML(instance, sequence, number, address, xaddrs string) string {
	seq := ""
	if sequence != "" {
		seq = ` SequenceId="` + sequence + `"`
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<env:Envelope xmlns:env="http://www.w3.org/2003/05/soap-envelope" xmlns:a="http://schemas.xmlsoap.org/ws/2004/08/addressing" xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery">
  <env:Header>
    <a:MessageID>urn:uuid:e32e6863-ea5e-4ee4-997e-69539d1ff2cc</a:MessageID>
    <a:RelatesTo>` + probeMessageID + `</a:RelatesTo>
    <a:To>http://schemas.xmlsoap.org/ws/2004/08/addressing/role/anonymous</a:To>
    <a:Action>http://schemas.xmlsoap.org/ws/2005/04/discovery/ProbeMatches</a:Action>
    <d:AppSequence InstanceId="` + instance + `"` + seq + ` MessageNumber="` + number + `"/>
  </env:Header>
  <env:Body>
    <d:ProbeMatches>
      <d:ProbeMatch>
        <a:EndpointReference>
          <a:Address>` + address + `</a:Address>
        </a:EndpointReference>
        <d:Types>dn:NetworkVideoTransmitter tds:Device</d:Types>
        <d:Scopes>onvif://www.onvif.org/type/video_encoder onvif://www.onvif.org/Profile/Streaming</d:Scopes>
        <d:XAddrs>` + xaddrs + `</d:XAddrs>
        <d:MetadataVersion>10</d:MetadataVersion>
      </d:ProbeMatch>
      <d:ProbeMatch>
        <a:EndpointReference>
          <a:Address>urn:uuid:second-device</a:Address>
        </a:EndpointReference>
        <d:Types>tds:Device</d:Types>
        <d:Scopes>onvif://www.onvif.org/type/audio_encoder</d:Scopes>
        <d:XAddrs>http://198.51.100.21/onvif/device_service</d:XAddrs>
        <d:MetadataVersion>1</d:MetadataVersion>
      </d:ProbeMatch>
    </d:ProbeMatches>
  </env:Body>
</env:Envelope>`
}

func helloXML(instance, sequence, number, address, xaddrs string) string {
	seq := ""
	if sequence != "" {
		seq = ` SequenceId="` + sequence + `"`
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:w="http://schemas.xmlsoap.org/ws/2004/08/addressing" xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery">
  <s:Header>
    <w:Action>http://schemas.xmlsoap.org/ws/2005/04/discovery/Hello</w:Action>
    <w:MessageID>uuid:73948edc-3204-4455-bae2-7c7d0ff6c37c</w:MessageID>
    <w:To>urn:schemas-xmlsoap-org:ws:2005:04:discovery</w:To>
    <d:AppSequence InstanceId="` + instance + `"` + seq + ` MessageNumber="` + number + `"/>
  </s:Header>
  <s:Body>
    <d:Hello>
      <w:EndpointReference>
        <w:Address>` + address + `</w:Address>
      </w:EndpointReference>
      <d:Types>dn:NetworkVideoTransmitter tds:Device</d:Types>
      <d:Scopes>onvif://www.onvif.org/name/lobby</d:Scopes>
      <d:XAddrs>` + xaddrs + `</d:XAddrs>
      <d:MetadataVersion>75965</d:MetadataVersion>
    </d:Hello>
  </s:Body>
</s:Envelope>`
}

func byeXML(instance, sequence, number, address string) string {
	seq := ""
	if sequence != "" {
		seq = ` SequenceId="` + sequence + `"`
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://www.w3.org/2003/05/soap-envelope" xmlns:wsa="http://schemas.xmlsoap.org/ws/2004/08/addressing" xmlns:wsd="http://schemas.xmlsoap.org/ws/2005/04/discovery">
  <soap:Header>
    <wsa:Action>http://schemas.xmlsoap.org/ws/2005/04/discovery/Bye</wsa:Action>
    <wsa:MessageID>uuid:337497fa-3b10-43a5-95c2-186461d72c9e</wsa:MessageID>
    <wsa:To>urn:schemas-xmlsoap-org:ws:2005:04:discovery</wsa:To>
    <wsd:AppSequence InstanceId="` + instance + `"` + seq + ` MessageNumber="` + number + `"/>
  </soap:Header>
  <soap:Body>
    <wsd:Bye>
      <wsa:EndpointReference>
        <wsa:Address>` + address + `</wsa:Address>
      </wsa:EndpointReference>
    </wsd:Bye>
  </soap:Body>
</soap:Envelope>`
}
