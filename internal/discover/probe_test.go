package discover_test

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/deepch/onvif/internal/discover"
)

const goldenMessageID = "uuid:00000000-0000-4000-8000-000000000001"

func TestProbeGolden(t *testing.T) {
	got, err := discover.BuildProbe(goldenMessageID)
	if err != nil {
		t.Fatalf("BuildProbe: %v", err)
	}
	want, err := os.ReadFile("testdata/probe.xml")
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("probe does not match testdata/probe.xml\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
	assertProbeContract(t, got)
}

func TestBuildProbeRequiresMessageID(t *testing.T) {
	if _, err := discover.BuildProbe("  "); err == nil {
		t.Fatal("BuildProbe accepted an empty message id")
	}
}

func assertProbeContract(t *testing.T, doc []byte) {
	t.Helper()
	dec := xml.NewDecoder(bytes.NewReader(doc))
	var (
		sawAction bool
		sawTo     bool
		sawProbe  bool
		types     string
	)
	for {
		tok, err := dec.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatalf("token: %v", err)
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "Action":
			if se.Name.Space != discover.NSAddressing {
				t.Fatalf("Action namespace = %s", se.Name.Space)
			}
			if !mustUnderstand(se) {
				t.Fatal("Action mustUnderstand is not set")
			}
			sawAction = true
			if got := strings.TrimSpace(readCharData(t, dec)); got != discover.ActionProbe {
				t.Fatalf("Action = %q", got)
			}
		case "To":
			if se.Name.Space != discover.NSAddressing {
				t.Fatalf("To namespace = %s", se.Name.Space)
			}
			if !mustUnderstand(se) {
				t.Fatal("To mustUnderstand is not set")
			}
			sawTo = true
			if got := strings.TrimSpace(readCharData(t, dec)); got != discover.ToDiscovery {
				t.Fatalf("To = %q", got)
			}
		case "Probe":
			if se.Name.Space != discover.NSDiscovery {
				t.Fatalf("Probe namespace = %s", se.Name.Space)
			}
			sawProbe = true
		case "Types":
			if se.Name.Space != discover.NSDiscovery {
				t.Fatalf("Types namespace = %s", se.Name.Space)
			}
			types = strings.TrimSpace(readCharData(t, dec))
		}
	}
	if !sawAction || !sawTo || !sawProbe {
		t.Fatalf("action=%v to=%v probe=%v", sawAction, sawTo, sawProbe)
	}
	if types != "dn:NetworkVideoTransmitter tds:Device" {
		t.Fatalf("Types = %q", types)
	}
	for _, part := range []string{
		`xmlns:dn="` + discover.NSNetwork + `"`,
		`xmlns:tds="` + discover.NSDevice + `"`,
		`xmlns:soap="` + discover.NSEnvelope + `"`,
		`xmlns:wsa="` + discover.NSAddressing + `"`,
		`xmlns:d="` + discover.NSDiscovery + `"`,
	} {
		if !bytes.Contains(doc, []byte(part)) {
			t.Fatalf("golden document missing %s", part)
		}
	}
}

func mustUnderstand(se xml.StartElement) bool {
	for _, attr := range se.Attr {
		if attr.Name.Local != "mustUnderstand" || attr.Name.Space != discover.NSEnvelope {
			continue
		}
		switch strings.TrimSpace(attr.Value) {
		case "true", "1":
			return true
		}
	}
	return false
}

func readCharData(t *testing.T, dec *xml.Decoder) string {
	t.Helper()
	var b strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			t.Fatalf("chardata: %v", err)
		}
		switch v := tok.(type) {
		case xml.CharData:
			b.Write(v)
		case xml.EndElement:
			return b.String()
		}
	}
}

func TestProbeIsNotAnAnnouncement(t *testing.T) {
	doc, err := discover.BuildProbe(goldenMessageID)
	if err != nil {
		t.Fatalf("BuildProbe: %v", err)
	}
	if _, err := discover.Parse(doc); !errors.Is(err, discover.ErrNotAnnouncement) {
		t.Fatalf("Parse(probe) = %v", err)
	}
}
