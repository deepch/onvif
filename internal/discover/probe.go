package discover

import (
	"bytes"
	"crypto/rand"
	"encoding/xml"
	"errors"
	"fmt"
	"strings"
)

const (
	// NSEnvelope is the SOAP 1.2 envelope namespace.
	NSEnvelope = "http://www.w3.org/2003/05/soap-envelope"

	// NSAddressing is the WS-Addressing 2004/08 namespace.
	NSAddressing = "http://schemas.xmlsoap.org/ws/2004/08/addressing"

	// NSDiscovery is the WS-Discovery April 2005 namespace.
	NSDiscovery = "http://schemas.xmlsoap.org/ws/2005/04/discovery"

	// NSNetwork is the ONVIF network service namespace. The Probe uses the
	// prefix dn for this namespace.
	NSNetwork = "http://www.onvif.org/ver10/network/wsdl"

	// NSDevice is the ONVIF device service namespace. The Probe uses the
	// prefix tds for this namespace.
	NSDevice = "http://www.onvif.org/ver10/device/wsdl"

	// ActionProbe is the WS-Discovery Probe action.
	ActionProbe = NSDiscovery + "/Probe"

	// ActionProbeMatches is the WS-Discovery ProbeMatches action.
	ActionProbeMatches = NSDiscovery + "/ProbeMatches"

	// ActionHello is the WS-Discovery Hello action.
	ActionHello = NSDiscovery + "/Hello"

	// ActionBye is the WS-Discovery Bye action.
	ActionBye = NSDiscovery + "/Bye"

	// ToDiscovery is the WS-Discovery well-known address.
	ToDiscovery = "urn:schemas-xmlsoap-org:ws:2005:04:discovery"

	// Anonymous is the WS-Addressing 2004/08 anonymous role.
	Anonymous = "http://schemas.xmlsoap.org/ws/2004/08/addressing/role/anonymous"

	// Port is the WS-Discovery UDP port.
	Port = 3702

	// MulticastIPv4 is the WS-Discovery IPv4 multicast group.
	MulticastIPv4 = "239.255.255.250"
)

// probeTemplate is the Probe body. The only substitution is the message id.
// Attribute order, prefixes, and whitespace are part of the golden document.
const probeTemplate = `<soap:Envelope xmlns:soap="http://www.w3.org/2003/05/soap-envelope" xmlns:wsa="http://schemas.xmlsoap.org/ws/2004/08/addressing" xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery" xmlns:dn="http://www.onvif.org/ver10/network/wsdl" xmlns:tds="http://www.onvif.org/ver10/device/wsdl">
  <soap:Header>
    <wsa:Action soap:mustUnderstand="true">http://schemas.xmlsoap.org/ws/2005/04/discovery/Probe</wsa:Action>
    <wsa:MessageID>%s</wsa:MessageID>
    <wsa:ReplyTo>
      <wsa:Address>http://schemas.xmlsoap.org/ws/2004/08/addressing/role/anonymous</wsa:Address>
    </wsa:ReplyTo>
    <wsa:To soap:mustUnderstand="true">urn:schemas-xmlsoap-org:ws:2005:04:discovery</wsa:To>
  </soap:Header>
  <soap:Body>
    <d:Probe>
      <d:Types>dn:NetworkVideoTransmitter tds:Device</d:Types>
    </d:Probe>
  </soap:Body>
</soap:Envelope>
`

// BuildProbe returns one WS-Discovery Probe.
//
// The document is SOAP 1.2 and WS-Addressing 2004/08. mustUnderstand is set
// on Action and To. The Types list is dn:NetworkVideoTransmitter and
// tds:Device. messageID is the WS-Addressing MessageID, including the
// "uuid:" prefix when the caller uses that form.
func BuildProbe(messageID string) ([]byte, error) {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return nil, errors.New("discover: message id is required")
	}
	var esc bytes.Buffer
	if err := xml.EscapeText(&esc, []byte(messageID)); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString(xml.Header)
	fmt.Fprintf(&b, probeTemplate, esc.String())
	return b.Bytes(), nil
}

func newMessageID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("uuid:%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
