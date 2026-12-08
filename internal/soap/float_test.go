package soap_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/deepch/onvif/internal/soap"
	"github.com/deepch/onvif/schema"
)

const floatAction = "http://www.onvif.org/ver20/ptz/wsdl/AbsoluteMove"

type floatRequest struct {
	X    *float64 `soap:"x,attr,xs:float"`
	Pan  float64  `soap:"Pan,xs:float"`
	Tilt *float64 `soap:"Tilt,xs:float"`
	Zoom float32  `soap:"Zoom,xs:float"`
	Lon  float64  `soap:"Lon,xs:double"`
	Lat  *float64 `soap:"Lat,xs:double"`
}

type floatResponse struct {
	soap.Issues
	Pan  float64 `soap:"Pan,xs:float"`
	Zoom float32 `soap:"Zoom,xs:float"`
}

func TestFloatRoundTrip(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		gotBody = string(body)
		pan, _ := between(gotBody, "<tptz:Pan>", "</tptz:Pan>")
		zoom, _ := between(gotBody, "<tptz:Zoom>", "</tptz:Zoom>")
		w.Header().Set("Content-Type", "application/soap+xml")
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`+
			`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>`+
			`<Reply><Pan>`+pan+`</Pan><Zoom>`+zoom+`</Zoom></Reply>`+
			`</s:Body></s:Envelope>`)
	}))
	defer srv.Close()

	var got floatResponse
	err := new(soap.Transport).Call(context.Background(), testOp(srv.URL, floatAction), floatRequest{
		Pan:  1.5,
		Zoom: 1.5,
		Lon:  2.25,
	}, &got)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<tptz:Pan>1.5</tptz:Pan>`,
		`<tptz:Zoom>1.5</tptz:Zoom>`,
		`<tptz:Lon>2.25</tptz:Lon>`,
	} {
		if !strings.Contains(gotBody, want) {
			t.Errorf("body missing %s\n%s", want, gotBody)
		}
	}
	for _, absent := range []string{"Tilt", "Lat", ` x="`} {
		if strings.Contains(gotBody, absent) {
			t.Errorf("unset float %q was encoded\n%s", absent, gotBody)
		}
	}
	if got.Pan != 1.5 || got.Zoom != 1.5 {
		t.Fatalf("decoded Pan=%v Zoom=%v", got.Pan, got.Zoom)
	}
	if issues := got.DecodeIssues(); len(issues) != 0 {
		t.Fatalf("issues = %+v", issues)
	}
}

func TestFloatAttribute(t *testing.T) {
	type vector struct {
		soap.Issues
		X float64 `soap:"x,attr,xs:float"`
		Y float32 `soap:"y,attr,xs:float"`
	}
	var got vector
	if err := soap.Decode([]byte(`<Vector x="0.25" y=" 0.25 "/>`), &got); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.X != 0.25 || got.Y != 0.25 {
		t.Fatalf("decoded X=%v Y=%v", got.X, got.Y)
	}
	if issues := got.DecodeIssues(); len(issues) != 0 {
		t.Fatalf("issues = %+v", issues)
	}
}

func TestMalformedFloatDoesNotFailResponse(t *testing.T) {
	type box struct {
		soap.Issues
		Speed float64 `soap:"Speed,xs:float"`
		Name  string  `soap:"Name,xs:string"`
	}
	const doc = `<Box><Speed>nope</Speed><Name>cam</Name></Box>`
	var got box
	if err := soap.Decode([]byte(doc), &got); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.Name != "cam" {
		t.Fatalf("Name = %q", got.Name)
	}
	if got.Speed != 0 {
		t.Fatalf("Speed = %v, want unset", got.Speed)
	}
	issues := got.DecodeIssues()
	if len(issues) != 1 {
		t.Fatalf("issues = %+v", issues)
	}
	want := soap.Issue{Path: "Box/Speed", SchemaType: "xs:float", Raw: "nope"}
	if issues[0] != want {
		t.Fatalf("issue = %+v, want %+v", issues[0], want)
	}
}

func TestFloatFieldCompiles(t *testing.T) {
	type cfg struct {
		soap.Issues
		Name    string          `soap:"Name,xs:string"`
		PanTilt schema.Vector2D `soap:"PanTilt"`
	}
	const doc = `<Cfg><Name>main</Name><PanTilt x="0.25" y="-1.5"/></Cfg>`
	var got cfg
	if err := soap.Decode([]byte(doc), &got); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.Name != "main" || got.PanTilt.X == nil || *got.PanTilt.X != 0.25 || got.PanTilt.Y == nil || *got.PanTilt.Y != -1.5 || got.PanTilt.Space != nil {
		t.Fatalf("decoded %+v", got)
	}
	if issues := got.DecodeIssues(); len(issues) != 0 {
		t.Fatalf("issues = %+v", issues)
	}
}

func TestFloatLiterals(t *testing.T) {
	type sample struct {
		soap.Issues
		Value float64 `soap:"Value,xs:float"`
		Name  string  `soap:"Name,xs:string"`
	}
	kept := []struct {
		in   string
		want float64
	}{
		{in: "1.5", want: 1.5},
		{in: "  1.5\n", want: 1.5},
		{in: "-2.5", want: -2.5},
		{in: "+1.5", want: 1.5},
		{in: "1.5e1", want: 15},
		{in: "0", want: 0},
		{in: "0.0", want: 0},
	}
	for _, tc := range kept {
		t.Run("ok "+strconv.Quote(tc.in), func(t *testing.T) {
			doc := `<Box><Value>` + tc.in + `</Value><Name>cam</Name></Box>`
			var got sample
			if err := soap.Decode([]byte(doc), &got); err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if got.Value != tc.want || got.Name != "cam" {
				t.Fatalf("decoded Value=%v Name=%q", got.Value, got.Name)
			}
			if issues := got.DecodeIssues(); len(issues) != 0 {
				t.Fatalf("issues = %+v", issues)
			}
		})
	}

	bad := []string{"", " ", "nope", "NaN", "nan", "INF", "-Inf", "+Infinity", "Infinity", "1.5.5"}
	for _, spelling := range bad {
		t.Run("bad "+strconv.Quote(spelling), func(t *testing.T) {
			doc := `<Box><Value>` + spelling + `</Value><Name>cam</Name></Box>`
			var got sample
			if err := soap.Decode([]byte(doc), &got); err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if got.Name != "cam" || got.Value != 0 {
				t.Fatalf("decoded Value=%v Name=%q", got.Value, got.Name)
			}
			issues := got.DecodeIssues()
			if len(issues) != 1 || issues[0].Path != "Box/Value" || issues[0].SchemaType != "xs:float" || issues[0].Raw != spelling {
				t.Fatalf("issues = %+v", issues)
			}
		})
	}

	t.Run("float32 overflow", func(t *testing.T) {
		type narrow struct {
			soap.Issues
			Value float32 `soap:"Value,xs:float"`
			Name  string  `soap:"Name,xs:string"`
		}
		var got narrow
		if err := soap.Decode([]byte(`<Box><Value>1e40</Value><Name>cam</Name></Box>`), &got); err != nil {
			t.Fatalf("Decode: %v", err)
		}
		if got.Name != "cam" || got.Value != 0 {
			t.Fatalf("decoded %+v", got)
		}
		issues := got.DecodeIssues()
		if len(issues) != 1 || issues[0].Raw != "1e40" || issues[0].SchemaType != "xs:float" {
			t.Fatalf("issues = %+v", issues)
		}
	})

	t.Run("float64 keeps a wide value", func(t *testing.T) {
		var got sample
		if err := soap.Decode([]byte(`<Box><Value>1e40</Value><Name>cam</Name></Box>`), &got); err != nil {
			t.Fatalf("Decode: %v", err)
		}
		if got.Value != 1e40 || got.Name != "cam" || len(got.DecodeIssues()) != 0 {
			t.Fatalf("decoded %+v issues %+v", got, got.DecodeIssues())
		}
	})

	t.Run("xsd aliases", func(t *testing.T) {
		type aliased struct {
			soap.Issues
			Narrow float32 `soap:"Narrow,xsd:float"`
			Wide   float64 `soap:"Wide,xsd:double"`
		}
		var got aliased
		const doc = `<Box><Narrow>1.5</Narrow><Wide>2.25</Wide></Box>`
		if err := soap.Decode([]byte(doc), &got); err != nil {
			t.Fatalf("Decode: %v", err)
		}
		if got.Narrow != 1.5 || got.Wide != 2.25 || len(got.DecodeIssues()) != 0 {
			t.Fatalf("decoded %+v issues %+v", got, got.DecodeIssues())
		}
	})

	t.Run("decimal stays unsupported", func(t *testing.T) {
		type decimalBox struct {
			soap.Issues
			Value float64 `soap:"Value,xs:decimal"`
			Name  string  `soap:"Name,xs:string"`
		}
		var got decimalBox
		err := soap.Decode([]byte(`<Box><Value>1.5</Value><Name>cam</Name></Box>`), &got)
		if err == nil || !strings.Contains(err.Error(), "xs:decimal") {
			t.Fatalf("error = %v", err)
		}
		if got.Name != "" || got.Value != 0 || len(got.DecodeIssues()) != 0 {
			t.Fatalf("value = %+v", got)
		}
	})
}

func between(s, open, close string) (string, bool) {
	i := strings.Index(s, open)
	if i < 0 {
		return "", false
	}
	rest := s[i+len(open):]
	j := strings.Index(rest, close)
	if j < 0 {
		return "", false
	}
	return rest[:j], true
}
