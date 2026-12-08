package soap_test

import (
	"strings"
	"testing"

	"github.com/deepch/onvif/internal/soap"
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
