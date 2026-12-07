package soap_test

import (
	"bytes"
	"errors"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/deepch/onvif/internal/soap"
)

type resolution struct {
	Width  int `soap:"Width,xs:int"`
	Height int `soap:"Height,xs:int"`
}

type profile struct {
	soap.Issues
	Token      string     `soap:"token,attr,xs:string"`
	Fixed      bool       `soap:"fixed,attr,xs:boolean"`
	Resolution resolution `soap:"Resolution"`
}

func TestBooleanOneAndTrue(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{in: "1", want: true},
		{in: "true", want: true},
		{in: "0", want: false},
		{in: "false", want: false},
		{in: "  true\n", want: true},
		{in: "\t0\r\n", want: false},
	}
	for _, tc := range cases {
		t.Run(strconv.Quote(tc.in), func(t *testing.T) {
			doc := `<Profile token="main" fixed="` + tc.in + `"/>`
			var got profile
			if err := soap.Decode([]byte(doc), &got); err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if got.Fixed != tc.want {
				t.Fatalf("Fixed = %v, want %v", got.Fixed, tc.want)
			}
			if got.Token != "main" {
				t.Fatalf("Token = %q", got.Token)
			}
			if issues := got.DecodeIssues(); len(issues) != 0 {
				t.Fatalf("DecodeIssues = %+v, want none", issues)
			}
		})
	}
}

func TestMalformedFieldDoesNotFailResponse(t *testing.T) {
	const doc = `<Profile token="main" fixed="1">` +
		`<Resolution><Width>wide</Width><Height>1080</Height></Resolution>` +
		`</Profile>`
	var got profile
	if err := soap.Decode([]byte(doc), &got); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.Token != "main" {
		t.Fatalf("Token = %q", got.Token)
	}
	if !got.Fixed {
		t.Fatal("Fixed = false, want true")
	}
	if got.Resolution.Width != 0 {
		t.Fatalf("Width = %d, want unset", got.Resolution.Width)
	}
	if got.Resolution.Height != 1080 {
		t.Fatalf("Height = %d", got.Resolution.Height)
	}
	issues := got.DecodeIssues()
	if len(issues) != 1 {
		t.Fatalf("DecodeIssues = %+v", issues)
	}
	want := soap.Issue{
		Path:       "Profile/Resolution/Width",
		SchemaType: "xs:int",
		Raw:        "wide",
	}
	if issues[0] != want {
		t.Fatalf("issue = %+v, want %+v", issues[0], want)
	}
}

func TestDecodeCapsStillFail(t *testing.T) {
	if soap.MaxElements != 65536 || soap.MaxDepth != 64 || soap.MaxDocumentBytes != 4*1024*1024 {
		t.Fatalf("caps elements=%d depth=%d bytes=%d", soap.MaxElements, soap.MaxDepth, soap.MaxDocumentBytes)
	}

	t.Run("elements", func(t *testing.T) {
		doc := manyElements(65537)
		if !bytes.Contains(doc, []byte(`fixed="1"`)) {
			t.Fatal("fixture missing fixed=\"1\"")
		}
		requireRejected(t, doc, soap.ErrTooManyElements)
	})

	t.Run("depth", func(t *testing.T) {
		doc := nested(65)
		if !bytes.Contains(doc, []byte(`fixed="1"`)) {
			t.Fatal("fixture missing fixed=\"1\"")
		}
		requireRejected(t, doc, soap.ErrTooDeep)
	})

	t.Run("bytes", func(t *testing.T) {
		doc := documentOfSize(4*1024*1024 + 1)
		if !bytes.Contains(doc, []byte(`fixed="1"`)) {
			t.Fatal("fixture missing fixed=\"1\"")
		}
		requireRejected(t, doc, soap.ErrDocumentTooLarge)
	})
}

func TestDecodeWithinCaps(t *testing.T) {
	t.Run("elements", func(t *testing.T) {
		var got profile
		if err := soap.Decode(manyElements(65536), &got); err != nil {
			t.Fatalf("Decode: %v", err)
		}
		if !got.Fixed || len(got.DecodeIssues()) != 0 {
			t.Fatalf("Fixed=%v issues=%+v", got.Fixed, got.DecodeIssues())
		}
	})
	t.Run("depth", func(t *testing.T) {
		var got profile
		if err := soap.Decode(nested(64), &got); err != nil {
			t.Fatalf("Decode: %v", err)
		}
		if !got.Fixed || len(got.DecodeIssues()) != 0 {
			t.Fatalf("Fixed=%v issues=%+v", got.Fixed, got.DecodeIssues())
		}
	})
	t.Run("bytes", func(t *testing.T) {
		var got profile
		if err := soap.Decode(documentOfSize(4*1024*1024), &got); err != nil {
			t.Fatalf("Decode: %v", err)
		}
		if !got.Fixed || got.Token != "main" || len(got.DecodeIssues()) != 0 {
			t.Fatalf("decoded %+v issues %+v", got, got.DecodeIssues())
		}
	})
}

func TestMalformedBooleanSpellings(t *testing.T) {
	spellings := []string{"TRUE", "yes", "t", "True", "T", "FALSE", ""}
	for _, spelling := range spellings {
		t.Run("attr "+strconv.Quote(spelling), func(t *testing.T) {
			doc := `<Profile token="main" fixed="` + spelling + `"/>`
			var got profile
			if err := soap.Decode([]byte(doc), &got); err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if got.Fixed {
				t.Fatal("Fixed = true for a malformed boolean")
			}
			if got.Token != "main" {
				t.Fatalf("Token = %q", got.Token)
			}
			issues := got.DecodeIssues()
			if len(issues) != 1 {
				t.Fatalf("DecodeIssues = %+v", issues)
			}
			if issues[0].Path != "Profile@fixed" || issues[0].SchemaType != "xs:boolean" || issues[0].Raw != spelling {
				t.Fatalf("issue = %+v", issues[0])
			}
		})
	}

	t.Run("empty element", func(t *testing.T) {
		const doc = `<Profile token="main"><Fixed/></Profile>`
		var got elementFlag
		if err := soap.Decode([]byte(doc), &got); err != nil {
			t.Fatalf("Decode: %v", err)
		}
		if got.Fixed || got.Token != "main" {
			t.Fatalf("decoded %+v", got)
		}
		issues := got.DecodeIssues()
		if len(issues) != 1 {
			t.Fatalf("DecodeIssues = %+v", issues)
		}
		want := soap.Issue{Path: "Profile/Fixed", SchemaType: "xs:boolean", Raw: ""}
		if issues[0] != want {
			t.Fatalf("issue = %+v", issues[0])
		}
	})
}

func TestUnknownElementIgnored(t *testing.T) {
	const doc = `<tt:Profile xmlns:tt="http://www.onvif.org/ver10/schema" token="main" fixed="true">` +
		`<VendorSomething>nope</VendorSomething>` +
		`<tt:Resolution><tt:Width>1920</tt:Width><Extra>1</Extra><tt:Height>1080</tt:Height></tt:Resolution>` +
		`</tt:Profile>`
	var got profile
	if err := soap.Decode([]byte(doc), &got); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.Token != "main" || !got.Fixed || got.Resolution.Width != 1920 || got.Resolution.Height != 1080 {
		t.Fatalf("decoded %+v", got)
	}
	if issues := got.DecodeIssues(); len(issues) != 0 {
		t.Fatalf("DecodeIssues = %+v", issues)
	}
}

func TestValueKeptWhenFacetWouldReject(t *testing.T) {
	const doc = `<Profile token="  main  " fixed="0">` +
		`<Resolution><Width>999999</Width><Height>0001080</Height></Resolution>` +
		`</Profile>`
	var got profile
	if err := soap.Decode([]byte(doc), &got); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.Fixed {
		t.Fatal("Fixed = true, want false")
	}
	if got.Token != "  main  " {
		t.Fatalf("Token = %q, want the raw text", got.Token)
	}
	if got.Resolution.Width != 999999 || got.Resolution.Height != 1080 {
		t.Fatalf("resolution = %+v", got.Resolution)
	}
	if issues := got.DecodeIssues(); len(issues) != 0 {
		t.Fatalf("DecodeIssues = %+v", issues)
	}

	const tokenDoc = `<Named><Token>  main  </Token></Named>`
	var named namedToken
	if err := soap.Decode([]byte(tokenDoc), &named); err != nil {
		t.Fatalf("Decode token: %v", err)
	}
	if named.Token != "  main  " {
		t.Fatalf("Token = %q, want uncollapsed text", named.Token)
	}
	if issues := named.DecodeIssues(); len(issues) != 0 {
		t.Fatalf("DecodeIssues = %+v", issues)
	}
}

func TestIssuesStayOnTheValue(t *testing.T) {
	badDoc := []byte(`<Profile token="bad" fixed="1"><Resolution><Width>wide</Width><Height>1</Height></Resolution></Profile>`)
	goodDoc := []byte(`<Profile token="good" fixed="0"><Resolution><Width>1920</Width><Height>1080</Height></Resolution></Profile>`)

	var bad profile
	if err := soap.Decode(badDoc, &bad); err != nil {
		t.Fatalf("bad Decode: %v", err)
	}
	var good profile
	if err := soap.Decode(goodDoc, &good); err != nil {
		t.Fatalf("good Decode: %v", err)
	}
	if len(bad.DecodeIssues()) != 1 {
		t.Fatalf("bad issues = %+v", bad.DecodeIssues())
	}
	if good.Fixed || good.Resolution.Width != 1920 || len(good.DecodeIssues()) != 0 {
		t.Fatalf("good = %+v issues %+v", good, good.DecodeIssues())
	}
	if len(bad.DecodeIssues()) != 1 {
		t.Fatal("bad value lost its issue after another decode")
	}
}

func TestIssueRawOmitsSecurityHeader(t *testing.T) {
	secret := "s3cret"
	cases := []struct {
		name string
		text string
		want string
	}{
		{
			name: "nested header",
			text: `wide<wsse:Security><Password>` + secret + `</Password></wsse:Security>`,
			want: "wide",
		},
		{
			name: "unclosed header",
			text: `wide<wsse:Security><Password>` + secret,
			want: "wide",
		},
		{
			name: "quoted angle",
			text: `wide<Security attr=">">` + secret + `</Security>`,
			want: "wide",
		},
		{
			name: "nested twice",
			text: `wide<Security><Security>` + secret + `</Security></Security>`,
			want: "wide",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := `<Profile token="cam" fixed="1"><Resolution><Width>` + xmlText(tc.text) + `</Width><Height>1080</Height></Resolution></Profile>`
			var got profile
			if err := soap.Decode([]byte(doc), &got); err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if !got.Fixed || got.Resolution.Height != 1080 {
				t.Fatalf("decoded %+v", got)
			}
			issues := got.DecodeIssues()
			if len(issues) != 1 {
				t.Fatalf("DecodeIssues = %+v", issues)
			}
			if issues[0].Raw != tc.want || strings.Contains(issues[0].Raw, secret) || strings.Contains(issues[0].Raw, "Security") {
				t.Fatalf("raw = %q", issues[0].Raw)
			}
		})
	}

	t.Run("path inside security", func(t *testing.T) {
		doc := `<Envelope><Security><Password>` + secret + `</Password></Security></Envelope>`
		var got envelope
		if err := soap.Decode([]byte(doc), &got); err != nil {
			t.Fatalf("Decode: %v", err)
		}
		issues := got.DecodeIssues()
		if len(issues) != 1 {
			t.Fatalf("DecodeIssues = %+v", issues)
		}
		if issues[0].Path != "Envelope/Security/Password" || issues[0].SchemaType != "xs:int" || issues[0].Raw != "" {
			t.Fatalf("issue = %+v", issues[0])
		}
		if strings.Contains(issues[0].Path+issues[0].Raw, secret) {
			t.Fatalf("issue leaked the secret: %+v", issues[0])
		}
	})

	t.Run("does not strip security token", func(t *testing.T) {
		const text = "<SecurityToken>12"
		doc := `<Profile token="cam" fixed="1"><Resolution><Width>` + xmlText(text) + `</Width><Height>1</Height></Resolution></Profile>`
		var got profile
		if err := soap.Decode([]byte(doc), &got); err != nil {
			t.Fatalf("Decode: %v", err)
		}
		issues := got.DecodeIssues()
		if len(issues) != 1 || issues[0].Raw != text {
			t.Fatalf("issue = %+v", issues)
		}
	})
}

func TestIssueRawIsTruncated(t *testing.T) {
	t.Run("fits", func(t *testing.T) {
		raw := strings.Repeat("a", 64)
		issue := decodeWidthIssue(t, raw)
		if issue.Raw != raw {
			t.Fatalf("raw len %d", len(issue.Raw))
		}
	})
	t.Run("cuts at 64", func(t *testing.T) {
		raw := strings.Repeat("a", 65)
		issue := decodeWidthIssue(t, raw)
		if issue.Raw != strings.Repeat("a", 64) {
			t.Fatalf("raw = %q", issue.Raw)
		}
	})
	t.Run("utf-8 boundary", func(t *testing.T) {
		raw := strings.Repeat("a", 63) + "你" + "b"
		issue := decodeWidthIssue(t, raw)
		if issue.Raw != strings.Repeat("a", 63) || !utf8.ValidString(issue.Raw) {
			t.Fatalf("raw = %q", issue.Raw)
		}
	})
}

func TestRepeatedElements(t *testing.T) {
	type item struct {
		Name string `soap:"Name,xs:string"`
	}
	type box struct {
		soap.Issues
		Item []item `soap:"Item"`
		N    []int  `soap:"N,xs:int"`
	}
	const doc = `<Box>` +
		`<Item><Name>a</Name></Item>` +
		`<Item><Name>b</Name></Item>` +
		`<N>1</N><N>nope</N><N>3</N>` +
		`</Box>`
	var got box
	if err := soap.Decode([]byte(doc), &got); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if len(got.Item) != 2 || got.Item[0].Name != "a" || got.Item[1].Name != "b" {
		t.Fatalf("Item = %+v", got.Item)
	}
	if len(got.N) != 2 || got.N[0] != 1 || got.N[1] != 3 {
		t.Fatalf("N = %v", got.N)
	}
	issues := got.DecodeIssues()
	if len(issues) != 1 || issues[0].Path != "Box/N" || issues[0].Raw != "nope" || issues[0].SchemaType != "xs:int" {
		t.Fatalf("DecodeIssues = %+v", issues)
	}
}

func TestBrokenXMLFailsTheDocument(t *testing.T) {
	var got profile
	err := soap.Decode([]byte(`<Profile fixed="1"><Resolution></Profile>`), &got)
	if err == nil {
		t.Fatal("expected an error")
	}
	if got.Fixed || got.Token != "" || len(got.DecodeIssues()) != 0 {
		t.Fatalf("value = %+v issues %+v", got, got.DecodeIssues())
	}
}

func TestDestinationShape(t *testing.T) {
	if err := soap.Decode([]byte(`<Profile/>`), nil); err == nil {
		t.Fatal("nil destination accepted")
	}
	var n int
	if err := soap.Decode([]byte(`<N>1</N>`), &n); err == nil {
		t.Fatal("non-struct destination accepted")
	}
	var bare struct {
		Fixed bool `soap:"fixed,attr,xs:boolean"`
	}
	if err := soap.Decode([]byte(`<Profile fixed="1"/>`), &bare); err == nil {
		t.Fatal("destination without Issues accepted")
	}
	if bare.Fixed {
		t.Fatal("rejected decode wrote the destination")
	}
}

type elementFlag struct {
	soap.Issues
	Token string `soap:"token,attr,xs:string"`
	Fixed bool   `soap:"Fixed,xs:boolean"`
}

type namedToken struct {
	soap.Issues
	Token string `soap:"Token,xs:token"`
}

type secretBox struct {
	Password int `soap:"Password,xs:int"`
}

type envelope struct {
	soap.Issues
	Security secretBox `soap:"Security"`
}

func decodeWidthIssue(t *testing.T, raw string) soap.Issue {
	t.Helper()
	doc := `<Profile token="cam" fixed="1"><Resolution><Width>` + xmlText(raw) + `</Width><Height>1</Height></Resolution></Profile>`
	var got profile
	if err := soap.Decode([]byte(doc), &got); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	issues := got.DecodeIssues()
	if len(issues) != 1 {
		t.Fatalf("DecodeIssues = %+v", issues)
	}
	if got.Resolution.Height != 1 || !got.Fixed {
		t.Fatalf("decoded %+v", got)
	}
	return issues[0]
}

func requireRejected(t *testing.T, doc []byte, sentinel error) {
	t.Helper()
	var got profile
	err := soap.Decode(doc, &got)
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want %v", err, sentinel)
	}
	if got.Fixed || got.Token != "" || got.Resolution.Width != 0 || got.Resolution.Height != 0 || len(got.DecodeIssues()) != 0 {
		t.Fatalf("value = %+v issues %+v", got, got.DecodeIssues())
	}
}

func manyElements(n int) []byte {
	var b strings.Builder
	b.Grow(len(`<Profile token="main" fixed="1"></Profile>`) + n*4)
	b.WriteString(`<Profile token="main" fixed="1">`)
	for i := 1; i < n; i++ {
		b.WriteString("<e/>")
	}
	b.WriteString(`</Profile>`)
	return []byte(b.String())
}

func nested(depth int) []byte {
	var b strings.Builder
	b.Grow(len(`<Profile token="main" fixed="1"></Profile>`) + depth*7)
	b.WriteString(`<Profile token="main" fixed="1">`)
	for i := 1; i < depth; i++ {
		b.WriteString("<e>")
	}
	for i := 1; i < depth; i++ {
		b.WriteString("</e>")
	}
	b.WriteString(`</Profile>`)
	return []byte(b.String())
}

func documentOfSize(n int) []byte {
	const prefix = `<Profile token="main" fixed="1"><Note>`
	const suffix = `</Note></Profile>`
	if n < len(prefix)+len(suffix) {
		panic("documentOfSize: n too small")
	}
	buf := bytes.Repeat([]byte("x"), n)
	copy(buf, prefix)
	copy(buf[n-len(suffix):], suffix)
	return buf
}

func xmlText(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return s
}
