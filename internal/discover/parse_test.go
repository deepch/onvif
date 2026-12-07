package discover_test

import (
	"strings"
	"testing"

	"github.com/deepch/onvif/internal/discover"
)

func TestParseProbeMatchesHelloAndBye(t *testing.T) {
	matches := mustParse(t, probeMatchesXML(
		"1077004800", "", "5",
		"urn:uuid:98190dc2-0890-4ef8-ac9a-5940995e6119",
		"http://127.0.0.1/onvif/device_service http://198.51.100.20/onvif/device_service",
	))
	if matches.Kind != discover.KindProbeMatches {
		t.Fatalf("kind = %s", matches.Kind)
	}
	if matches.RelatesTo != goldenMessageID {
		t.Fatalf("RelatesTo = %q", matches.RelatesTo)
	}
	if !matches.AppSequence.Present || matches.AppSequence.InstanceID != 1077004800 || matches.AppSequence.MessageNumber != 5 {
		t.Fatalf("AppSequence = %+v", matches.AppSequence)
	}
	if len(matches.Matches) != 2 {
		t.Fatalf("matches = %d", len(matches.Matches))
	}
	first := matches.Matches[0]
	if first.Endpoint.Address != "urn:uuid:98190dc2-0890-4ef8-ac9a-5940995e6119" {
		t.Fatalf("address = %q", first.Endpoint.Address)
	}
	if !strings.Contains(first.Endpoint.InnerXML, "ReferenceParameters") || !strings.Contains(first.Endpoint.InnerXML, "kept") {
		t.Fatalf("endpoint reference was dropped: %s", first.Endpoint.InnerXML)
	}
	if strings.Join(first.Types, " ") != "dn:NetworkVideoTransmitter tds:Device" {
		t.Fatalf("types = %#v", first.Types)
	}
	if strings.Join(first.Scopes, " ") != "onvif://www.onvif.org/type/video_encoder onvif://www.onvif.org/Profile/Streaming" {
		t.Fatalf("scopes = %#v", first.Scopes)
	}
	if first.ScopeMatchBy != "http://schemas.xmlsoap.org/ws/2005/04/discovery/rfc3986" {
		t.Fatalf("MatchBy = %q", first.ScopeMatchBy)
	}
	if strings.Join(first.XAddrs, " ") != "http://127.0.0.1/onvif/device_service http://198.51.100.20/onvif/device_service" {
		t.Fatalf("xaddrs = %#v", first.XAddrs)
	}
	if !first.HasMetadata || first.MetadataVersion != 10 {
		t.Fatalf("metadata = %d present=%v", first.MetadataVersion, first.HasMetadata)
	}
	if matches.Matches[1].Endpoint.Address != "urn:uuid:second-device" {
		t.Fatalf("second address = %q", matches.Matches[1].Endpoint.Address)
	}

	hello := mustParse(t, helloXML("1077004800", "urn:uuid:seq", "2", "urn:uuid:98190dc2-0890-4ef8-ac9a-5940995e6119", "http://192.0.2.10/onvif/device_service"))
	if hello.Kind != discover.KindHello {
		t.Fatalf("hello kind = %s", hello.Kind)
	}
	if hello.Action != discover.ActionHello {
		t.Fatalf("hello action = %q", hello.Action)
	}
	if hello.AppSequence.SequenceID != "urn:uuid:seq" || hello.AppSequence.MessageNumber != 2 {
		t.Fatalf("hello sequence = %+v", hello.AppSequence)
	}
	if hello.Matches[0].Endpoint.Address != "urn:uuid:98190dc2-0890-4ef8-ac9a-5940995e6119" {
		t.Fatalf("hello address = %q", hello.Matches[0].Endpoint.Address)
	}
	if len(hello.Matches[0].Types) != 2 || len(hello.Matches[0].Scopes) != 1 || len(hello.Matches[0].XAddrs) != 1 {
		t.Fatalf("hello match = %+v", hello.Matches[0])
	}

	bye := mustParse(t, byeXML("1077004800", "", "6", "urn:uuid:98190dc2-0890-4ef8-ac9a-5940995e6119"))
	if bye.Kind != discover.KindBye {
		t.Fatalf("bye kind = %s", bye.Kind)
	}
	if bye.AppSequence.MessageNumber != 6 {
		t.Fatalf("bye sequence = %+v", bye.AppSequence)
	}
	if bye.Matches[0].Endpoint.Address != "urn:uuid:98190dc2-0890-4ef8-ac9a-5940995e6119" {
		t.Fatalf("bye address = %q", bye.Matches[0].Endpoint.Address)
	}
	if len(bye.Matches[0].Types) != 0 || len(bye.Matches[0].XAddrs) != 0 {
		t.Fatalf("bye carried unexpected fields: %+v", bye.Matches[0])
	}
}

func TestParseEmptyAndMalformed(t *testing.T) {
	if _, err := discover.Parse(nil); err == nil {
		t.Fatal("Parse(nil) succeeded")
	}
	if _, err := discover.Parse([]byte("<not-xml")); err == nil {
		t.Fatal("Parse(malformed) succeeded")
	}
}

func mustParse(t *testing.T, doc string) discover.Message {
	t.Helper()
	msg, err := discover.Parse([]byte(doc))
	if err != nil {
		t.Fatalf("Parse: %v\n%s", err, doc)
	}
	return msg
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
    <a:RelatesTo>` + goldenMessageID + `</a:RelatesTo>
    <a:To>http://schemas.xmlsoap.org/ws/2004/08/addressing/role/anonymous</a:To>
    <a:Action>http://schemas.xmlsoap.org/ws/2005/04/discovery/ProbeMatches</a:Action>
    <d:AppSequence InstanceId="` + instance + `"` + seq + ` MessageNumber="` + number + `"/>
  </env:Header>
  <env:Body>
    <d:ProbeMatches>
      <d:ProbeMatch>
        <a:EndpointReference>
          <a:Address>
            ` + address + `
          </a:Address>
          <a:ReferenceParameters><n:X xmlns:n="http://example.test/n">kept</n:X></a:ReferenceParameters>
        </a:EndpointReference>
        <d:Types>dn:NetworkVideoTransmitter tds:Device</d:Types>
        <d:Scopes MatchBy="http://schemas.xmlsoap.org/ws/2005/04/discovery/rfc3986">onvif://www.onvif.org/type/video_encoder onvif://www.onvif.org/Profile/Streaming</d:Scopes>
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

func byeWithoutSequence(address string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://www.w3.org/2003/05/soap-envelope" xmlns:wsa="http://schemas.xmlsoap.org/ws/2004/08/addressing" xmlns:wsd="http://schemas.xmlsoap.org/ws/2005/04/discovery">
  <soap:Header>
    <wsa:Action>http://schemas.xmlsoap.org/ws/2005/04/discovery/Bye</wsa:Action>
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
