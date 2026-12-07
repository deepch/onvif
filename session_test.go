package onvif

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deepch/onvif/internal/soap"
	"github.com/deepch/onvif/svc/device"
)

func TestOpenRejectsBadEndpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("Open contacted the device")
	}))
	defer srv.Close()
	for _, endpoint := range []string{"", "192.0.2.1", "/onvif/device_service", "ftp://192.0.2.1/onvif", "http://"} {
		if _, err := Open(Config{Endpoint: endpoint}); err == nil {
			t.Fatalf("Open(%q) succeeded", endpoint)
		}
	}
	if _, err := Open(Config{Endpoint: "  " + srv.URL + "  "}); err != nil {
		t.Fatal(err)
	}
}

func TestOpenStoresEndpointWithoutDialing(t *testing.T) {
	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
	}))
	defer srv.Close()
	s, err := Open(Config{Endpoint: srv.URL + "/configured"})
	if err != nil {
		t.Fatal(err)
	}
	if hit {
		t.Fatal("Open contacted the device")
	}
	if s.endpoint != srv.URL+"/configured" {
		t.Fatalf("endpoint = %s", s.endpoint)
	}
	if s.tls.InsecureSkipVerify {
		t.Fatal("verification disabled")
	}
	tr := s.transport.HTTP.Transport.(*http.Transport)
	if tr.TLSClientConfig != nil && tr.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("transport skips verification")
	}
}

func TestConnectBindsAdvertisedServices(t *testing.T) {
	cam := newCamera(t, "ok")
	srv := httptest.NewServer(cam)
	defer srv.Close()
	cam.base = srv.URL

	s, err := Open(Config{Endpoint: srv.URL + "/configured"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	cam.mu.Lock()
	hits := append([]hit(nil), cam.hits...)
	cam.mu.Unlock()
	if len(hits) != 3 {
		t.Fatalf("calls = %+v", hits)
	}
	wantActions := []string{
		device.ActionGetSystemDateAndTime,
		device.ActionGetServices,
		device.ActionGetCapabilities,
	}
	for i, action := range wantActions {
		if hits[i].path != "/configured" || hits[i].action != action {
			t.Fatalf("call %d = %+v", i, hits[i])
		}
	}
	if !strings.Contains(hits[1].body, "<u:IncludeCapability>true</u:IncludeCapability>") {
		t.Fatalf("GetServices body = %s", hits[1].body)
	}
	if strings.Contains(hits[1].body, "Header") || hits[1].authorization != "" {
		t.Fatalf("GetServices carried authentication: %s", hits[1].body)
	}

	deviceNS := "http://www.onvif.org/ver10/device/wsdl"
	mediaNS := "http://www.onvif.org/ver10/media/wsdl"
	if s.addrs[deviceNS] != srv.URL+"/advertised" {
		t.Fatalf("device URL = %q", s.addrs[deviceNS])
	}
	if s.addrs[mediaNS] != srv.URL+"/onvif/media" {
		t.Fatalf("media URL = %q", s.addrs[mediaNS])
	}
	if _, ok := s.addrs["http://www.onvif.org/ver20/media/wsdl"]; ok {
		t.Fatal("bound a bad media2 XAddr")
	}
	if _, ok := s.addrs["http://www.onvif.org/ver20/ptz/wsdl"]; ok {
		t.Fatal("bound a relative XAddr")
	}
	if _, ok := s.addrs["http://www.onvif.org/ver10/events/wsdl"]; ok {
		t.Fatal("bound an empty XAddr")
	}
	if s.addrs["http://www.onvif.org/ver20/analytics/wsdl"] != "http://192.0.2.1/onvif/analytics" {
		t.Fatalf("analytics URL = %q", s.addrs["http://www.onvif.org/ver20/analytics/wsdl"])
	}

	var box struct{ soap.Issues }
	if err := s.transport.Call(ctx, "", mediaNS+"/GetProfiles", struct{}{}, &box); err != nil {
		t.Fatal(err)
	}
	if err := s.transport.Call(ctx, "", deviceNS+"/GetHostname", struct{}{}, &box); err != nil {
		t.Fatal(err)
	}
	if err := s.transport.Call(ctx, "", "http://www.onvif.org/ver20/ptz/wsdl/GetNodes", struct{}{}, &box); err == nil {
		t.Fatal("unbound service was called")
	}
	cam.mu.Lock()
	defer cam.mu.Unlock()
	if cam.badPath != "" {
		t.Fatal(cam.badPath)
	}
	var paths []string
	for _, hit := range cam.hits {
		paths = append(paths, hit.path)
	}
	if len(cam.hits) < 5 || cam.hits[3].path != "/onvif/media" || cam.hits[4].path != "/advertised" {
		t.Fatalf("paths = %v", paths)
	}
}

func TestConnectHTTP401(t *testing.T) {
	assertAuthStop(t, "401")
}

func TestConnectNotAuthorizedFault(t *testing.T) {
	assertAuthStop(t, "fault")
}

func TestConnectOtherFaultIsNotSentinel(t *testing.T) {
	cam := newCamera(t, "other-fault")
	srv := httptest.NewServer(cam)
	defer srv.Close()
	cam.base = srv.URL
	s, err := Open(Config{Endpoint: srv.URL + "/configured"})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Connect(context.Background())
	if err == nil || errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("error = %v", err)
	}
	cam.mu.Lock()
	defer cam.mu.Unlock()
	if len(cam.hits) != 1 || cam.hits[0].action != device.ActionGetSystemDateAndTime {
		t.Fatalf("calls = %+v", cam.hits)
	}
}

func TestConnectDoesNotRetryGetServices(t *testing.T) {
	cam := newCamera(t, "services-500")
	srv := httptest.NewServer(cam)
	defer srv.Close()
	cam.base = srv.URL
	s, err := Open(Config{Endpoint: srv.URL + "/configured"})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Connect(context.Background())
	if err == nil || errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("error = %v", err)
	}
	cam.mu.Lock()
	defer cam.mu.Unlock()
	if len(cam.hits) != 2 {
		t.Fatalf("calls = %+v", cam.hits)
	}
	if cam.hits[1].action != device.ActionGetServices {
		t.Fatalf("second call = %+v", cam.hits[1])
	}
	if len(s.addrs) != 0 {
		t.Fatalf("bound %+v", s.addrs)
	}
}

func TestConnectDoesNotBindWhenCapabilitiesFail(t *testing.T) {
	cam := newCamera(t, "capabilities-500")
	srv := httptest.NewServer(cam)
	defer srv.Close()
	cam.base = srv.URL
	s, err := Open(Config{Endpoint: srv.URL + "/configured"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Connect(context.Background()); err == nil {
		t.Fatal("Connect succeeded")
	}
	if len(s.addrs) != 0 {
		t.Fatalf("bound %+v", s.addrs)
	}
	cam.mu.Lock()
	defer cam.mu.Unlock()
	if len(cam.hits) != 3 || cam.hits[2].action != device.ActionGetCapabilities {
		t.Fatalf("calls = %+v", cam.hits)
	}
}

func TestConnectVerifiesTLS(t *testing.T) {
	cam := newCamera(t, "ok")
	srv := httptest.NewTLSServer(cam)
	defer srv.Close()
	cam.base = srv.URL

	s, err := Open(Config{Endpoint: srv.URL + "/configured"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Connect(context.Background()); err == nil || errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("error = %v", err)
	}

	insecure, err := Open(Config{
		Endpoint: srv.URL + "/configured",
		TLS:      TLSConfig{InsecureSkipVerify: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	tr := insecure.transport.HTTP.Transport.(*http.Transport)
	if tr.TLSClientConfig == nil || !tr.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("InsecureSkipVerify was not applied")
	}
	if err := insecure.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if insecure.tls.InsecureSkipVerify != true {
		t.Fatal("session dropped the TLS config")
	}
}

func assertAuthStop(t *testing.T, mode string) {
	t.Helper()
	cam := newCamera(t, mode)
	srv := httptest.NewServer(cam)
	defer srv.Close()
	cam.base = srv.URL
	s, err := Open(Config{Endpoint: srv.URL + "/configured"})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Connect(context.Background())
	if !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("error = %v", err)
	}
	cam.mu.Lock()
	defer cam.mu.Unlock()
	if len(cam.hits) != 1 || cam.hits[0].action != device.ActionGetSystemDateAndTime {
		t.Fatalf("calls = %+v", cam.hits)
	}
}

type hit struct {
	path          string
	action        string
	body          string
	authorization string
}

type camera struct {
	t       *testing.T
	mode    string
	base    string
	mu      sync.Mutex
	hits    []hit
	badPath string
}

func newCamera(t *testing.T, mode string) *camera {
	t.Helper()
	return &camera{t: t, mode: mode}
}

func (c *camera) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		c.t.Errorf("read: %v", err)
		http.Error(w, "read", http.StatusInternalServerError)
		return
	}
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	action := params["action"]
	if err != nil || mediaType != "application/soap+xml" || action == "" {
		c.t.Errorf("content type %q: %v", r.Header.Get("Content-Type"), err)
	}
	if r.Method != http.MethodPost {
		c.t.Errorf("method %s", r.Method)
	}
	if strings.Contains(r.URL.Path, "media_service") || strings.Contains(action, "Subscribe") || strings.Contains(action, "PullMessages") || strings.Contains(action, "CreatePullPoint") {
		c.mu.Lock()
		c.badPath = r.URL.Path + " " + action
		c.mu.Unlock()
	}
	c.mu.Lock()
	c.hits = append(c.hits, hit{
		path:          r.URL.Path,
		action:        action,
		body:          string(body),
		authorization: r.Header.Get("Authorization"),
	})
	n := len(c.hits)
	base := c.base
	mode := c.mode
	c.mu.Unlock()

	switch mode {
	case "401":
		w.WriteHeader(http.StatusUnauthorized)
		return
	case "fault":
		writeFault(w, http.StatusOK, "NotAuthorized")
		return
	case "other-fault":
		writeFault(w, http.StatusInternalServerError, "ActionNotSupported")
		return
	case "services-500":
		if n == 2 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
	case "capabilities-500":
		if n == 3 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
	}
	switch action {
	case device.ActionGetSystemDateAndTime:
		writeEnvelope(w, `<tds:GetSystemDateAndTimeResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema">`+
			`<tds:SystemDateAndTime><tt:DateTimeType>NTP</tt:DateTimeType><tt:DaylightSavings>false</tt:DaylightSavings>`+
			`<tt:UTCDateTime><tt:Time><tt:Hour>1</tt:Hour><tt:Minute>2</tt:Minute><tt:Second>3</tt:Second></tt:Time>`+
			`<tt:Date><tt:Year>2026</tt:Year><tt:Month>12</tt:Month><tt:Day>7</tt:Day></tt:Date></tt:UTCDateTime>`+
			`</tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse>`)
	case device.ActionGetServices:
		writeEnvelope(w, servicesXML(base))
	case device.ActionGetCapabilities:
		writeEnvelope(w, `<tds:GetCapabilitiesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema">`+
			`<tds:Capabilities><tt:Device><tt:XAddr>`+base+`/advertised</tt:XAddr></tt:Device>`+
			`<tt:Media><tt:XAddr>`+base+`/onvif/media</tt:XAddr><tt:StreamingCapabilities><tt:RTPMulticast>false</tt:RTPMulticast></tt:StreamingCapabilities></tt:Media>`+
			`<tt:System><tt:DiscoveryResolve>true</tt:DiscoveryResolve><tt:SupportedVersions><tt:Major>21</tt:Major><tt:Minor>12</tt:Minor></tt:SupportedVersions></tt:System>`+
			`</tds:Capabilities></tds:GetCapabilitiesResponse>`)
	default:
		writeEnvelope(w, `<Reply/>`)
	}
}

func servicesXML(base string) string {
	return `<tds:GetServicesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema">` +
		serviceXML("http://www.onvif.org/ver10/device/wsdl", base+"/advertised") +
		serviceXML("http://www.onvif.org/ver10/device/wsdl", "http://192.0.2.1/other") +
		serviceXML("http://www.onvif.org/ver10/media/wsdl", base+"/onvif/media") +
		serviceXML("http://www.onvif.org/ver20/media/wsdl", "not-a-url") +
		serviceXML("http://www.onvif.org/ver20/ptz/wsdl", "/onvif/media_service") +
		serviceXML("http://www.onvif.org/ver10/events/wsdl", "") +
		serviceXML("http://www.onvif.org/ver20/analytics/wsdl", "http://192.0.2.1/onvif/analytics") +
		`</tds:GetServicesResponse>`
}

func serviceXML(namespace, xaddr string) string {
	return `<tds:Service><tds:Namespace>` + namespace + `</tds:Namespace><tds:XAddr>` + xaddr + `</tds:XAddr>` +
		`<tds:Version><tt:Major>2</tt:Major><tt:Minor>1</tt:Minor></tds:Version></tds:Service>`
}

func writeEnvelope(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/soap+xml")
	_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`+
		`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>`+
		body+`</s:Body></s:Envelope>`)
}

func writeFault(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/soap+xml")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`+
		`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><s:Fault>`+
		`<s:Code><s:Value>s:Sender</s:Value><s:Subcode><s:Value>ter:`+code+`</s:Value></s:Subcode></s:Code>`+
		`<s:Reason><s:Text xml:lang="en">`+code+`</s:Text></s:Reason>`+
		`</s:Fault></s:Body></s:Envelope>`)
}
