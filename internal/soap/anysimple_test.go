package soap_test

import (
	"strings"
	"testing"

	"github.com/deepch/onvif/internal/soap"
	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/media2"
)

func TestSimpleItemAnySimpleType(t *testing.T) {
	const doc = `<GetProfilesResponse>` +
		`<Profiles token="main">` +
		`<Configurations>` +
		`<Analytics token="va">` +
		`<AnalyticsEngineConfiguration>` +
		`<AnalyticsModule Name="CellMotion" Type="tt:CellMotionEngine">` +
		`<Parameters>` +
		`<SimpleItem Value="false" Name="Enable"/>` +
		`</Parameters>` +
		`</AnalyticsModule>` +
		`</AnalyticsEngineConfiguration>` +
		`</Analytics>` +
		`</Configurations>` +
		`</Profiles>` +
		`</GetProfilesResponse>`

	var got media2.GetProfilesResponse
	if err := soap.Decode([]byte(doc), &got); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if issues := got.DecodeIssues(); len(issues) != 0 {
		t.Fatalf("DecodeIssues = %+v", issues)
	}
	if len(got.Profiles) != 1 || got.Profiles[0].Token != "main" {
		t.Fatalf("Profiles = %+v", got.Profiles)
	}
	modules := got.Profiles[0].Configurations.Analytics.AnalyticsEngineConfiguration.AnalyticsModule
	if len(modules) != 1 || len(modules[0].Parameters.SimpleItem) != 1 {
		t.Fatalf("AnalyticsModule = %+v", modules)
	}
	item := modules[0].Parameters.SimpleItem[0]
	if item.Name != "Enable" || item.Value != "false" {
		t.Fatalf("SimpleItem = %+v", item)
	}
}

func TestAnySimpleTypeKeepsLexicalValue(t *testing.T) {
	type item struct {
		soap.Issues
		Value string `soap:"Value,attr,xsd:anySimpleType"`
	}
	var got item
	if err := soap.Decode([]byte(`<SimpleItem Value=" false "/>`), &got); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.Value != " false " {
		t.Fatalf("Value = %q", got.Value)
	}
	if issues := got.DecodeIssues(); len(issues) != 0 {
		t.Fatalf("DecodeIssues = %+v", issues)
	}
}

func TestAnySimpleTypeRequiresStringField(t *testing.T) {
	type item struct {
		soap.Issues
		Value int `soap:"Value,attr,xs:anySimpleType"`
	}
	var got item
	err := soap.Decode([]byte(`<SimpleItem Value="false"/>`), &got)
	if err == nil || !strings.Contains(err.Error(), "xs:anySimpleType requires a string field") {
		t.Fatalf("Decode: %v", err)
	}
}

func TestAnyTypeKeepsLexicalText(t *testing.T) {
	type doc struct {
		soap.Issues
		Color schema.ColorDescriptor `soap:"ColorDescriptor"`
	}
	const raw = "not-a-type"
	var got doc
	err := soap.Decode([]byte(`<Appearance><ColorDescriptor><Extension>`+raw+`</Extension></ColorDescriptor></Appearance>`), &got)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if issues := got.DecodeIssues(); len(issues) != 0 {
		t.Fatalf("DecodeIssues = %+v", issues)
	}
	if got.Color.Extension == nil || *got.Color.Extension != raw {
		t.Fatalf("Extension = %v", got.Color.Extension)
	}
}

func TestDurationKeepsLexicalText(t *testing.T) {
	type doc struct {
		soap.Issues
		Video schema.VideoEncoderConfiguration `soap:"VideoEncoderConfiguration"`
	}
	const raw = "not-a-duration"
	var got doc
	err := soap.Decode([]byte(`<Profile><VideoEncoderConfiguration><SessionTimeout>`+raw+`</SessionTimeout></VideoEncoderConfiguration></Profile>`), &got)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if issues := got.DecodeIssues(); len(issues) != 0 {
		t.Fatalf("DecodeIssues = %+v", issues)
	}
	if got.Video.SessionTimeout != raw {
		t.Fatalf("SessionTimeout = %q", got.Video.SessionTimeout)
	}
}

func TestHexBinaryKeepsLexicalText(t *testing.T) {
	type doc struct {
		soap.Issues
		Net schema.Dot11AvailableNetworks `soap:"Dot11AvailableNetworks"`
	}
	const raw = "zz"
	var got doc
	err := soap.Decode([]byte(`<Wifi><Dot11AvailableNetworks><SSID>`+raw+`</SSID></Dot11AvailableNetworks></Wifi>`), &got)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if issues := got.DecodeIssues(); len(issues) != 0 {
		t.Fatalf("DecodeIssues = %+v", issues)
	}
	if got.Net.SSID != raw {
		t.Fatalf("SSID = %q", got.Net.SSID)
	}
}

func TestBase64BinaryKeepsLexicalText(t *testing.T) {
	type doc struct {
		soap.Issues
		Motion schema.MotionInCells `soap:"MotionInCells"`
	}
	const raw = "!!!!"
	var got doc
	err := soap.Decode([]byte(`<Frame><MotionInCells Cells="`+raw+`"/></Frame>`), &got)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if issues := got.DecodeIssues(); len(issues) != 0 {
		t.Fatalf("DecodeIssues = %+v", issues)
	}
	if got.Motion.Cells != raw {
		t.Fatalf("Cells = %q", got.Motion.Cells)
	}
}

func TestXSDLexicalAliases(t *testing.T) {
	type doc struct {
		soap.Issues
		Any string `soap:"Any,xsd:anyType"`
		Dur string `soap:"Dur,xsd:duration"`
		Hex string `soap:"Hex,xsd:hexBinary"`
		B64 string `soap:"B64,attr,xsd:base64Binary"`
	}
	var got doc
	const docXML = `<Box B64="!!!!"><Any>not-a-type</Any><Dur>not-a-duration</Dur><Hex>zz</Hex></Box>`
	if err := soap.Decode([]byte(docXML), &got); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if issues := got.DecodeIssues(); len(issues) != 0 {
		t.Fatalf("DecodeIssues = %+v", issues)
	}
	if got.Any != "not-a-type" || got.Dur != "not-a-duration" || got.Hex != "zz" || got.B64 != "!!!!" {
		t.Fatalf("decoded %+v", got)
	}
}

func TestDurationRequiresStringField(t *testing.T) {
	type doc struct {
		soap.Issues
		SessionTimeout int `soap:"SessionTimeout,xs:duration"`
	}
	var got doc
	err := soap.Decode([]byte(`<VideoEncoderConfiguration><SessionTimeout>PT1H</SessionTimeout></VideoEncoderConfiguration>`), &got)
	if err == nil || !strings.Contains(err.Error(), "xs:duration requires a string field") {
		t.Fatalf("Decode: %v", err)
	}
}
