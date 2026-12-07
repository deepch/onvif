package scripted_test

import (
	"bytes"
	"encoding/xml"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deepch/onvif/internal/scripted"
	"github.com/deepch/onvif/internal/soap"
)

func TestGetSystemDateAndTime(t *testing.T) {
	srv := scripted.New()
	defer srv.Close()

	want := time.Date(2020, time.January, 2, 3, 4, 5, 0, time.UTC)
	if !scripted.FixedUTC().Equal(want) || scripted.FixedUTC().Location() != time.UTC {
		t.Fatalf("FixedUTC = %s", scripted.FixedUTC())
	}

	status, header, body := post(t, srv.URL, "GetSystemDateAndTime", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d, body = %s", status, body)
	}
	requireSOAP12(t, header, body)
	assertDateTime(t, body, "UTCDateTime", want)
	assertDateTime(t, body, "LocalDateTime", want)
	if !bytes.Contains(body, []byte("<tt:DateTimeType>Manual</tt:DateTimeType>")) {
		t.Fatalf("body = %s", body)
	}
	if !bytes.Contains(body, []byte("<tt:TZ>UTC</tt:TZ>")) {
		t.Fatalf("body = %s", body)
	}
	if bytes.Contains(body, []byte(`fixed="1"`)) || bytes.Contains(body, []byte(">wide<")) {
		t.Fatal("default response contains the malformed field")
	}

	_, _, again := post(t, srv.URL, "GetSystemDateAndTime", "")
	if !bytes.Equal(body, again) {
		t.Fatal("GetSystemDateAndTime changed between calls")
	}
}

func TestGetServices(t *testing.T) {
	srv := scripted.New()
	defer srv.Close()

	status, header, body := post(t, srv.URL, "GetServices", "<tds:IncludeCapability>true</tds:IncludeCapability>")
	if status != http.StatusOK {
		t.Fatalf("status = %d, body = %s", status, body)
	}
	requireSOAP12(t, header, body)
	if !bytes.Contains(body, []byte(scripted.MediaNamespace)) {
		t.Fatalf("missing Media namespace: %s", body)
	}
	if !bytes.Contains(body, []byte(scripted.Media2Namespace)) {
		t.Fatalf("missing Media2 namespace: %s", body)
	}
	if bytes.Count(body, []byte("<tds:Service>")) != 2 {
		t.Fatalf("service count, body = %s", body)
	}

	namespaces := elementText(t, body, "Namespace")
	if len(namespaces) != 2 || namespaces[0] != scripted.MediaNamespace || namespaces[1] != scripted.Media2Namespace {
		t.Fatalf("namespaces = %#v", namespaces)
	}
	addrs := elementText(t, body, "XAddr")
	if len(addrs) != 2 {
		t.Fatalf("XAddrs = %#v", addrs)
	}
	if addrs[0] == addrs[1] {
		t.Fatalf("XAddrs are not distinct: %s", addrs[0])
	}
	host := hostOf(t, srv.URL)
	if addrs[0] != "http://"+host+scripted.MediaPath || addrs[1] != "http://"+host+scripted.Media2Path {
		t.Fatalf("XAddrs = %#v, host = %s", addrs, host)
	}
}

func TestGetCapabilities(t *testing.T) {
	srv := scripted.New()
	defer srv.Close()

	status, header, body := post(t, srv.URL, "GetCapabilities", "<tds:Category>All</tds:Category>")
	if status != http.StatusOK {
		t.Fatalf("status = %d, body = %s", status, body)
	}
	requireSOAP12(t, header, body)
	if !bytes.Contains(body, []byte("<tds:GetCapabilitiesResponse>")) || !bytes.Contains(body, []byte("<tt:Device>")) {
		t.Fatalf("body = %s", body)
	}
	addrs := elementText(t, body, "XAddr")
	if len(addrs) != 1 || addrs[0] != "http://"+hostOf(t, srv.URL)+scripted.DevicePath {
		t.Fatalf("XAddr = %#v", addrs)
	}
	if bytes.Contains(body, []byte(`fixed="1"`)) || bytes.Contains(body, []byte(">wide<")) {
		t.Fatal("default capabilities contain the malformed field")
	}
	if bytes.Contains(body, []byte("239.255.255.250")) {
		t.Fatal("capabilities contain the discovery multicast address")
	}
}

func TestMalformedField(t *testing.T) {
	srv := scripted.New(scripted.WithMalformedField())
	defer srv.Close()

	status, _, body := post(t, srv.URL, "GetCapabilities", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d, body = %s", status, body)
	}
	if !bytes.Contains(body, []byte(`fixed="1"`)) {
		t.Fatalf("body missing fixed=\"1\": %s", body)
	}
	if !bytes.Contains(body, []byte("<Width>wide</Width>")) {
		t.Fatalf("body missing integer text: %s", body)
	}
	if !bytes.Contains(body, []byte(scripted.MalformedProfile)) {
		t.Fatalf("body missing profile: %s", body)
	}
	if !bytes.Contains(body, []byte("<tt:Device>")) {
		t.Fatal("malformed response dropped the capability document")
	}

	frag := profileFragment(t, body)
	var got struct {
		soap.Issues
		Token      string `soap:"token,attr,xs:string"`
		Fixed      bool   `soap:"fixed,attr,xs:boolean"`
		Resolution struct {
			Width  int `soap:"Width,xs:int"`
			Height int `soap:"Height,xs:int"`
		} `soap:"Resolution"`
	}
	if err := soap.Decode(frag, &got); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.Token != "main" || !got.Fixed || got.Resolution.Width != 0 || got.Resolution.Height != 1080 {
		t.Fatalf("decoded = %+v", got)
	}
	issues := got.DecodeIssues()
	if len(issues) != 1 {
		t.Fatalf("issues = %+v", issues)
	}
	want := soap.Issue{Path: "Profile/Resolution/Width", SchemaType: "xs:int", Raw: "wide"}
	if issues[0] != want {
		t.Fatalf("issue = %+v", issues[0])
	}

	_, _, other := post(t, srv.URL, "GetSystemDateAndTime", "")
	if bytes.Contains(other, []byte(`fixed="1"`)) || bytes.Contains(other, []byte(">wide<")) {
		t.Fatal("malformed field leaked into GetSystemDateAndTime")
	}
}

func TestUnauthorizedOnce(t *testing.T) {
	srv := scripted.New(scripted.WithUnauthorizedOnce())
	defer srv.Close()

	status, header, body := post(t, srv.URL, "GetSystemDateAndTime", "")
	if status != http.StatusUnauthorized {
		t.Fatalf("first status = %d, body = %s", status, body)
	}
	if header.Get("WWW-Authenticate") != `Basic realm="onvif"` {
		t.Fatalf("WWW-Authenticate = %q", header.Get("WWW-Authenticate"))
	}
	if bytes.Contains(body, []byte("GetSystemDateAndTimeResponse")) {
		t.Fatalf("401 body = %s", body)
	}

	status, _, body = post(t, srv.URL, "GetSystemDateAndTime", "")
	if status != http.StatusOK {
		t.Fatalf("second status = %d, body = %s", status, body)
	}
	if !bytes.Contains(body, []byte("<tds:GetSystemDateAndTimeResponse>")) {
		t.Fatalf("body = %s", body)
	}

	status, _, _ = post(t, srv.URL, "GetServices", "")
	if status != http.StatusOK {
		t.Fatalf("third status = %d", status)
	}
}

func TestUnauthorizedOnceAcrossConcurrentCalls(t *testing.T) {
	srv := scripted.New(scripted.WithUnauthorizedOnce())
	defer srv.Close()

	const n = 8
	codes := make([]int, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i], _, _, errs[i] = call(srv.URL, "GetSystemDateAndTime", "")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}

	unauthorized := 0
	for _, status := range codes {
		switch status {
		case http.StatusUnauthorized:
			unauthorized++
		case http.StatusOK:
		default:
			t.Fatalf("status = %d", status)
		}
	}
	if unauthorized != 1 {
		t.Fatalf("401 count = %d, codes = %v", unauthorized, codes)
	}
}

func TestOptionsCompose(t *testing.T) {
	srv := scripted.New(scripted.WithUnauthorizedOnce(), scripted.WithMalformedField())
	defer srv.Close()

	status, _, body := post(t, srv.URL, "GetCapabilities", "")
	if status != http.StatusUnauthorized {
		t.Fatalf("first status = %d, body = %s", status, body)
	}
	status, _, body = post(t, srv.URL, "GetCapabilities", "")
	if status != http.StatusOK {
		t.Fatalf("second status = %d, body = %s", status, body)
	}
	if !bytes.Contains(body, []byte(`fixed="1"`)) || !bytes.Contains(body, []byte("<Width>wide</Width>")) {
		t.Fatalf("body = %s", body)
	}
	if !bytes.Contains(body, []byte("<tt:Device>")) {
		t.Fatal("composed response dropped the capability document")
	}
}

func TestDefaultRequiresNoCredentials(t *testing.T) {
	srv := scripted.New()
	defer srv.Close()

	for _, op := range []string{"GetSystemDateAndTime", "GetServices", "GetCapabilities"} {
		status, header, body := post(t, srv.URL, op, "")
		if status != http.StatusOK {
			t.Fatalf("%s status = %d, body = %s", op, status, body)
		}
		if header.Get("WWW-Authenticate") != "" {
			t.Fatalf("%s challenged with %q", op, header.Get("WWW-Authenticate"))
		}
	}
}

func TestUnsupportedOperation(t *testing.T) {
	srv := scripted.New()
	defer srv.Close()

	status, header, body := post(t, srv.URL+scripted.MediaPath, "GetProfiles", "")
	if status != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", status, body)
	}
	requireSOAP12(t, header, body)
	if !bytes.Contains(body, []byte("<s:Fault>")) || !bytes.Contains(body, []byte("<s:Value>s:Sender</s:Value>")) {
		t.Fatalf("body = %s", body)
	}
	if bytes.Contains(body, []byte("GetProfilesResponse")) {
		t.Fatalf("body = %s", body)
	}
}

func TestRejectsNonSOAP(t *testing.T) {
	srv := scripted.New()
	defer srv.Close()

	status, _, body := postRaw(t, srv.URL, http.MethodGet, "")
	if status != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, body = %s", status, body)
	}

	status, _, body = postRaw(t, srv.URL, http.MethodPost, "<not-soap>")
	if status != http.StatusBadRequest {
		t.Fatalf("bad XML status = %d, body = %s", status, body)
	}
	if !bytes.Contains(body, []byte("<s:Fault>")) {
		t.Fatalf("body = %s", body)
	}
}

func TestLoopbackListener(t *testing.T) {
	srv := scripted.New()
	defer srv.Close()

	host, _, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		t.Fatalf("listener = %s", srv.Listener.Addr())
	}
}

func post(t *testing.T, url, operation, inner string) (int, http.Header, []byte) {
	t.Helper()
	status, header, body, err := call(url, operation, inner)
	if err != nil {
		t.Fatal(err)
	}
	return status, header, body
}

func call(url, operation, inner string) (int, http.Header, []byte, error) {
	payload := `<?xml version="1.0" encoding="UTF-8"?>` +
		`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:tds="http://www.onvif.org/ver10/device/wsdl">` +
		`<s:Header><wsa:To xmlns:wsa="http://www.w3.org/2005/08/addressing">` + url + `</wsa:To></s:Header>` +
		`<s:Body><tds:` + operation + `>` + inner + `</tds:` + operation + `></s:Body>` +
		`</s:Envelope>`
	return callRaw(url, http.MethodPost, payload)
}

func postRaw(t *testing.T, url, method, payload string) (int, http.Header, []byte) {
	t.Helper()
	status, header, body, err := callRaw(url, method, payload)
	if err != nil {
		t.Fatal(err)
	}
	return status, header, body
}

func callRaw(url, method, payload string) (int, http.Header, []byte, error) {
	req, err := http.NewRequest(method, url, strings.NewReader(payload))
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Content-Type", `application/soap+xml; charset=utf-8`)
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			Proxy: nil,
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, nil, err
	}
	return resp.StatusCode, resp.Header.Clone(), body, nil
}

func requireSOAP12(t *testing.T, header http.Header, body []byte) {
	t.Helper()
	ctype := header.Get("Content-Type")
	if !strings.Contains(ctype, "application/soap+xml") {
		t.Fatalf("Content-Type = %q", ctype)
	}
	if bytes.Contains(body, []byte("http://schemas.xmlsoap.org/soap/envelope/")) {
		t.Fatal("response uses SOAP 1.1")
	}
	if !bytes.Contains(body, []byte("http://www.w3.org/2003/05/soap-envelope")) {
		t.Fatalf("body = %s", body)
	}
	dec := xml.NewDecoder(bytes.NewReader(body))
	for {
		_, err := dec.Token()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatalf("XML: %v\n%s", err, body)
		}
	}
}

func assertDateTime(t *testing.T, body []byte, local string, want time.Time) {
	t.Helper()
	open := "<tt:" + local + ">"
	closeTag := "</tt:" + local + ">"
	start := bytes.Index(body, []byte(open))
	end := bytes.Index(body, []byte(closeTag))
	if start < 0 || end < start {
		t.Fatalf("missing %s in %s", local, body)
	}
	chunk := body[start : end+len(closeTag)]
	for _, needle := range []string{
		"<tt:Hour>" + strconv.Itoa(want.Hour()) + "</tt:Hour>",
		"<tt:Minute>" + strconv.Itoa(want.Minute()) + "</tt:Minute>",
		"<tt:Second>" + strconv.Itoa(want.Second()) + "</tt:Second>",
		"<tt:Year>" + strconv.Itoa(want.Year()) + "</tt:Year>",
		"<tt:Month>" + strconv.Itoa(int(want.Month())) + "</tt:Month>",
		"<tt:Day>" + strconv.Itoa(want.Day()) + "</tt:Day>",
	} {
		if !bytes.Contains(chunk, []byte(needle)) {
			t.Fatalf("%s missing %s in %s", local, needle, chunk)
		}
	}
}

func elementText(t *testing.T, body []byte, local string) []string {
	t.Helper()
	dec := xml.NewDecoder(bytes.NewReader(body))
	var out []string
	capture := false
	var buf strings.Builder
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("XML: %v", err)
		}
		switch el := tok.(type) {
		case xml.StartElement:
			if el.Name.Local == local {
				capture = true
				buf.Reset()
			}
		case xml.CharData:
			if capture {
				buf.Write(el)
			}
		case xml.EndElement:
			if capture && el.Name.Local == local {
				out = append(out, buf.String())
				capture = false
			}
		}
	}
}

func profileFragment(t *testing.T, body []byte) []byte {
	t.Helper()
	const end = "</Profile>"
	start := bytes.Index(body, []byte("<Profile"))
	stop := bytes.Index(body, []byte(end))
	if start < 0 || stop < start {
		t.Fatalf("profile not in body: %s", body)
	}
	return body[start : stop+len(end)]
}

func hostOf(t *testing.T, raw string) string {
	t.Helper()
	// srv.URL is http://host:port with no path.
	const prefix = "http://"
	if !strings.HasPrefix(raw, prefix) {
		t.Fatalf("url = %s", raw)
	}
	return strings.TrimPrefix(raw, prefix)
}
