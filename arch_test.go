package onvif

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deepch/onvif/svc/device"
	"github.com/deepch/onvif/svc/deviceio"
)

// fakeCam is a camera made of canned answers, keyed by the local name of
// the request's body element. Each request is recorded.
type fakeCam struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	reqs     []camReq
	answers  map[string]func(w http.ResponseWriter, r camReq)
	services func(base string) string
}

type camReq struct {
	host    string
	path    string
	element xml.Name
	body    string
	authz   string
}

func newFakeCam(t *testing.T) *fakeCam {
	t.Helper()
	c := &fakeCam{t: t, answers: map[string]func(http.ResponseWriter, camReq){}}
	c.srv = httptest.NewServer(http.HandlerFunc(c.serve))
	t.Cleanup(c.srv.Close)
	c.answers["GetSystemDateAndTime"] = func(w http.ResponseWriter, _ camReq) {
		writeEnvelope(w, timeResponse(time.Now()))
	}
	c.answers["GetCapabilities"] = func(w http.ResponseWriter, _ camReq) {
		writeEnvelope(w, `<tds:GetCapabilitiesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl"><tds:Capabilities/></tds:GetCapabilitiesResponse>`)
	}
	c.answers["GetServices"] = func(w http.ResponseWriter, _ camReq) {
		writeEnvelope(w, c.services(c.srv.URL))
	}
	return c
}

func (c *fakeCam) serve(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	req := camReq{host: r.Host, path: r.URL.Path, body: string(b), authz: r.Header.Get("Authorization")}
	req.element = soapBodyElement(string(b))
	c.mu.Lock()
	c.reqs = append(c.reqs, req)
	answer := c.answers[req.element.Local]
	c.mu.Unlock()
	if answer == nil {
		writeEnvelope(w, replyFor(req.element.Local))
		return
	}
	answer(w, req)
}

// replyFor is an empty reply to the operation whose request element is
// local, named as the WSDL output elements are.
func replyFor(local string) string {
	return "<" + local + "Response/>"
}

func (c *fakeCam) requests() []camReq {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]camReq(nil), c.reqs...)
}

func (c *fakeCam) last(local string) (camReq, bool) {
	reqs := c.requests()
	for i := len(reqs) - 1; i >= 0; i-- {
		if reqs[i].element.Local == local {
			return reqs[i], true
		}
	}
	return camReq{}, false
}

func soapBodyElement(doc string) xml.Name {
	dec := xml.NewDecoder(strings.NewReader(doc))
	inBody := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return xml.Name{}
		}
		if start, ok := tok.(xml.StartElement); ok {
			if inBody {
				return start.Name
			}
			inBody = start.Name.Local == "Body"
		}
	}
}

func servicesList(entries ...[2]string) string {
	var b strings.Builder
	b.WriteString(`<tds:GetServicesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl">`)
	for _, e := range entries {
		fmt.Fprintf(&b, `<tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>%s</tds:XAddr><tds:Version><tt:Major xmlns:tt="http://www.onvif.org/ver10/schema">2</tt:Major><tt:Minor xmlns:tt="http://www.onvif.org/ver10/schema">0</tt:Minor></tds:Version></tds:Service>`, e[0], e[1])
	}
	b.WriteString(`</tds:GetServicesResponse>`)
	return b.String()
}

func connectFake(t *testing.T, cam *fakeCam, cfg Config, opts ...Option) *Session {
	t.Helper()
	if cfg.Endpoint == "" {
		cfg.Endpoint = cam.srv.URL + "/onvif/device_service"
	}
	s, err := Open(cfg, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	return s
}

// Cameras spell the DeviceIO namespace deviceIO or deviceio. Both route
// to the advertised address, and the request uses the spelling the
// camera advertised.
func TestDeviceIOSpellings(t *testing.T) {
	for _, spelling := range []string{
		"http://www.onvif.org/ver10/deviceIO/wsdl",
		"http://www.onvif.org/ver10/deviceio/wsdl",
	} {
		t.Run(spelling, func(t *testing.T) {
			cam := newFakeCam(t)
			cam.services = func(base string) string {
				return servicesList(
					[2]string{NamespaceDevice, base + "/onvif/device_service"},
					[2]string{spelling, base + "/onvif/io"},
				)
			}
			s := connectFake(t, cam, Config{})
			if xaddr, ok := s.XAddr(NamespaceDeviceIO); !ok || xaddr != cam.srv.URL+"/onvif/io" {
				t.Fatalf("XAddr = %q %v", xaddr, ok)
			}
			if _, err := deviceio.GetVideoOutputs(context.Background(), s, deviceio.GetVideoOutputsRequest{}); err != nil {
				t.Fatal(err)
			}
			req, ok := cam.last("GetVideoOutputs")
			if !ok {
				t.Fatal("GetVideoOutputs was not sent")
			}
			if req.path != "/onvif/io" {
				t.Fatalf("sent to %s", req.path)
			}
			if req.element.Space != spelling {
				t.Fatalf("body namespace = %q, want %q", req.element.Space, spelling)
			}

			// GetRelayOutputs is a device-service operation that the
			// DeviceIO WSDL lists. It goes to the device address.
			if _, err := deviceio.GetRelayOutputs(context.Background(), s, device.GetRelayOutputsRequest{}); err != nil {
				t.Fatal(err)
			}
			relay, ok := cam.last("GetRelayOutputs")
			if !ok || relay.path != "/onvif/device_service" || relay.element.Space != NamespaceDevice {
				t.Fatalf("relay request = %+v", relay)
			}
		})
	}
}

func TestMissingServiceFailsClearly(t *testing.T) {
	cam := newFakeCam(t)
	cam.services = func(base string) string {
		return servicesList([2]string{NamespaceDevice, base + "/onvif/device_service"})
	}
	s := connectFake(t, cam, Config{})
	before := len(cam.requests())
	_, err := deviceio.GetVideoOutputs(context.Background(), s, deviceio.GetVideoOutputsRequest{})
	if !errors.Is(err, ErrNoService) {
		t.Fatalf("error = %v", err)
	}
	if len(cam.requests()) != before {
		t.Fatal("a request was sent for a service the camera did not advertise")
	}
}

func TestExplicitXAddrReachesDevice(t *testing.T) {
	cam := newFakeCam(t)
	cam.services = func(base string) string {
		return servicesList(
			[2]string{NamespaceDevice, base + "/onvif/device_service"},
			[2]string{NamespaceDeviceIO, "http://192.0.2.77/onvif/io"},
		)
	}
	s := connectFake(t, cam, Config{}, WithXAddr(NamespaceDeviceIO, cam.srv.URL+"/explicit/io"))
	if _, err := deviceio.GetVideoOutputs(context.Background(), s, deviceio.GetVideoOutputsRequest{}); err != nil {
		t.Fatal(err)
	}
	if req, ok := cam.last("GetVideoOutputs"); !ok || req.path != "/explicit/io" {
		t.Fatalf("request = %+v", req)
	}
	if _, err := deviceio.GetVideoOutputs(context.Background(), At(s, cam.srv.URL+"/given"), deviceio.GetVideoOutputsRequest{}); err != nil {
		t.Fatal(err)
	}
	if req, ok := cam.last("GetVideoOutputs"); !ok || req.path != "/given" {
		t.Fatalf("request = %+v", req)
	}
}

const actionNotSupported = `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:ter="http://www.onvif.org/ver10/error"><s:Body><s:Fault>` +
	`<s:Code><s:Value>s:Receiver</s:Value><s:Subcode><s:Value>ter:ActionNotSupported</s:Value></s:Subcode></s:Code>` +
	`<s:Reason><s:Text xml:lang="en">Optional Action Not Implemented</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`

// A real ter:ActionNotSupported fault on the wire is ErrActionNotSupported,
// and the media facade falls back from Media2 to Media on it.
func TestActionNotSupportedOnTheWireFallsBack(t *testing.T) {
	cam := newFakeCam(t)
	cam.services = func(base string) string {
		return servicesList(
			[2]string{NamespaceDevice, base + "/onvif/device_service"},
			[2]string{NamespaceMedia2, base + "/onvif/media2"},
			[2]string{NamespaceMedia, base + "/onvif/media"},
		)
	}
	cam.answers["GetProfiles"] = func(w http.ResponseWriter, r camReq) {
		if r.path == "/onvif/media2" {
			w.Header().Set("Content-Type", "application/soap+xml")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, actionNotSupported)
			return
		}
		writeEnvelope(w, `<trt:GetProfilesResponse xmlns:trt="http://www.onvif.org/ver10/media/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema">`+
			`<trt:Profiles token="p1" fixed="true"><tt:Name>main</tt:Name></trt:Profiles></trt:GetProfilesResponse>`)
	}
	s := connectFake(t, cam, Config{})

	list, err := s.Profiles(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if list.Service != NamespaceMedia || len(list.Profiles) != 1 || list.Profiles[0].Token != "p1" {
		t.Fatalf("profiles = %+v", list)
	}

	// The same fault returned to a direct call.
	cam.answers["GetDeviceInformation"] = func(w http.ResponseWriter, _ camReq) {
		w.Header().Set("Content-Type", "application/soap+xml")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, actionNotSupported)
	}
	_, err = device.GetDeviceInformation(context.Background(), s, device.GetDeviceInformationRequest{})
	if !errors.Is(err, ErrActionNotSupported) {
		t.Fatalf("error = %v", err)
	}
	var fault *Fault
	if !errors.As(err, &fault) || !fault.Has("ActionNotSupported") || fault.Reason != "Optional Action Not Implemented" {
		t.Fatalf("fault = %+v", fault)
	}
}

func TestNotAuthorizedFaultOnTheWire(t *testing.T) {
	cam := newFakeCam(t)
	cam.services = func(base string) string {
		return servicesList([2]string{NamespaceDevice, base + "/onvif/device_service"})
	}
	s := connectFake(t, cam, Config{})
	cam.answers["GetDeviceInformation"] = func(w http.ResponseWriter, _ camReq) {
		writeFault(w, http.StatusBadRequest, "NotAuthorized")
	}
	_, err := device.GetDeviceInformation(context.Background(), s, device.GetDeviceInformationRequest{})
	if !errors.Is(err, ErrNotAuthorized) || errors.Is(err, ErrActionNotSupported) {
		t.Fatalf("error = %v", err)
	}
}

func TestEmptyStreamURIFails(t *testing.T) {
	cam := newFakeCam(t)
	cam.services = func(base string) string {
		return servicesList(
			[2]string{NamespaceDevice, base + "/onvif/device_service"},
			[2]string{NamespaceMedia2, base + "/onvif/media2"},
		)
	}
	cam.answers["GetStreamUri"] = func(w http.ResponseWriter, _ camReq) {
		writeEnvelope(w, `<tr2:GetStreamUriResponse xmlns:tr2="http://www.onvif.org/ver20/media/wsdl"><tr2:Uri> </tr2:Uri></tr2:GetStreamUriResponse>`)
	}
	s := connectFake(t, cam, Config{})
	_, err := s.Stream(context.Background(), Profile{Token: "p", Service: NamespaceMedia2})
	if !errors.Is(err, ErrEmptyStreamURI) {
		t.Fatalf("error = %v", err)
	}
}

func TestDecodeIssuesReachTheCaller(t *testing.T) {
	cam := newFakeCam(t)
	cam.services = func(base string) string {
		return servicesList(
			[2]string{NamespaceDevice, base + "/onvif/device_service"},
			[2]string{NamespaceMedia, base + "/onvif/media"},
		)
	}
	cam.answers["GetStreamUri"] = func(w http.ResponseWriter, _ camReq) {
		writeEnvelope(w, `<trt:GetStreamUriResponse xmlns:trt="http://www.onvif.org/ver10/media/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema"><trt:MediaUri>`+
			`<tt:Uri>rtsp://cam/main</tt:Uri><tt:InvalidAfterConnect>yes</tt:InvalidAfterConnect><tt:InvalidAfterReboot>false</tt:InvalidAfterReboot><tt:Timeout>PT0S</tt:Timeout>`+
			`</trt:MediaUri></trt:GetStreamUriResponse>`)
	}
	s := connectFake(t, cam, Config{})
	stream, err := s.Stream(context.Background(), Profile{Token: "p", Service: NamespaceMedia})
	if err != nil {
		t.Fatal(err)
	}
	if stream.Uri != "rtsp://cam/main" || len(stream.Issues) != 1 || !strings.HasSuffix(stream.Issues[0].Path, "InvalidAfterConnect") {
		t.Fatalf("stream = %+v", stream)
	}
}

// Credentials go only to the configured host. A service the camera
// places on another host name gets the call without them.
func TestCredentialsStayOnConfiguredHost(t *testing.T) {
	cam := newFakeCam(t)
	u, _ := url.Parse(cam.srv.URL)
	other := "http://localhost:" + u.Port()
	cam.services = func(base string) string {
		return servicesList(
			[2]string{NamespaceDevice, base + "/onvif/device_service"},
			[2]string{NamespaceDeviceIO, other + "/onvif/io"},
		)
	}
	s := connectFake(t, cam, Config{Username: "admin", Password: "secret"})
	if _, err := deviceio.GetVideoOutputs(context.Background(), s, deviceio.GetVideoOutputsRequest{}); err != nil {
		t.Fatal(err)
	}
	req, ok := cam.last("GetVideoOutputs")
	if !ok {
		t.Fatal("not sent")
	}
	if strings.Contains(req.body, "UsernameToken") || req.authz != "" || strings.Contains(req.body, "admin") {
		t.Fatalf("credentials went to %s: %+v", req.host, req)
	}
	dev, _ := cam.last("GetServices")
	if !strings.Contains(dev.body, "UsernameToken") {
		t.Fatalf("configured host got no credentials: %s", dev.body)
	}
}

func TestRedirectToAnotherHostIsNotFollowed(t *testing.T) {
	var leaked bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "UsernameToken") || r.Header.Get("Authorization") != "" {
			leaked = true
		}
		writeEnvelope(w, `<Reply/>`)
	}))
	defer other.Close()
	ou, _ := url.Parse(other.URL)
	target := "http://localhost:" + ou.Port() + "/elsewhere"

	cam := newFakeCam(t)
	cam.services = func(base string) string {
		return servicesList([2]string{NamespaceDevice, base + "/onvif/device_service"})
	}
	s := connectFake(t, cam, Config{Username: "admin", Password: "secret"})
	cam.answers["GetDeviceInformation"] = func(w http.ResponseWriter, _ camReq) {
		w.Header().Set("Location", target)
		w.WriteHeader(http.StatusTemporaryRedirect)
	}
	_, err := device.GetDeviceInformation(context.Background(), s, device.GetDeviceInformationRequest{})
	if err == nil {
		t.Fatal("redirect to another host succeeded")
	}
	if leaked {
		t.Fatal("credentials followed the redirect")
	}
}

// The clock used for Created comes from the authenticated answer when
// the anonymous one differs.
func TestAuthenticatedClockWins(t *testing.T) {
	anon := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	real := time.Date(2030, 6, 1, 12, 0, 0, 0, time.UTC)
	cam := newFakeCam(t)
	cam.services = func(base string) string {
		return servicesList([2]string{NamespaceDevice, base + "/onvif/device_service"})
	}
	cam.answers["GetSystemDateAndTime"] = func(w http.ResponseWriter, r camReq) {
		if strings.Contains(r.body, "UsernameToken") {
			writeEnvelope(w, timeResponse(real))
			return
		}
		writeEnvelope(w, timeResponse(anon))
	}
	connectFake(t, cam, Config{Username: "admin", Password: "secret"})
	req, ok := cam.last("GetServices")
	if !ok {
		t.Fatal("GetServices not sent")
	}
	created, err := time.Parse(time.RFC3339, elementText(req.body, "Created"))
	if err != nil {
		t.Fatal(err)
	}
	if created.Sub(real) < 0 || created.Sub(real) > 5*time.Second {
		t.Fatalf("Created = %s, want the authenticated clock %s", created, real)
	}
}

func TestSessionCloseAndTimeout(t *testing.T) {
	release := make(chan struct{})
	cam := newFakeCam(t)
	cam.services = func(base string) string {
		return servicesList([2]string{NamespaceDevice, base + "/onvif/device_service"})
	}
	s := connectFake(t, cam, Config{}, WithTimeout(200*time.Millisecond))
	cam.answers["GetDeviceInformation"] = func(w http.ResponseWriter, _ camReq) {
		select {
		case <-release:
		case <-time.After(5 * time.Second):
		}
		writeEnvelope(w, replyFor("GetDeviceInformation"))
	}
	defer close(release)

	start := time.Now()
	_, err := device.GetDeviceInformation(context.Background(), s, device.GetDeviceInformationRequest{})
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("default timeout: error %v after %s", err, time.Since(start))
	}

	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := device.GetDeviceInformation(ctx, s, device.GetDeviceInformationRequest{})
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("call in flight: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not cancel the call in flight")
	}
	if _, err := device.GetDeviceInformation(context.Background(), s, device.GetDeviceInformationRequest{}); !errors.Is(err, ErrClosed) {
		t.Fatalf("after Close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestZonelessDeviceTime(t *testing.T) {
	got := parseDeviceTime("2026-12-08T14:43:55")
	want := time.Date(2026, 12, 8, 14, 43, 55, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("time = %s", got)
	}
	if got := parseDeviceTime("2026-12-08T14:43:55.5+02:00"); !got.Equal(time.Date(2026, 12, 8, 12, 43, 55, 5e8, time.UTC)) {
		t.Fatalf("zoned time = %s", got)
	}
}
