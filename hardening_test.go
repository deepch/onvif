package onvif

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/deepch/onvif/internal/auth"
	"github.com/deepch/onvif/svc/device"
	"github.com/deepch/onvif/svc/event"
	"github.com/deepch/onvif/svc/media2"
)

const deviceInfoReply = `<tds:GetDeviceInformationResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl">` +
	`<tds:Manufacturer>Acme</tds:Manufacturer><tds:Model>M1</tds:Model><tds:FirmwareVersion>1.0</tds:FirmwareVersion>` +
	`<tds:SerialNumber>42</tds:SerialNumber><tds:HardwareId>h1</tds:HardwareId></tds:GetDeviceInformationResponse>`

// envelopeOf is a SOAP 1.2 envelope around body, as writeEnvelope sends it.
func envelopeOf(body string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>` +
		`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>` +
		body + `</s:Body></s:Envelope>`
}

// paddedEnvelope is envelopeOf(body) padded with an XML comment inside
// the Body to exactly size bytes.
func paddedEnvelope(t *testing.T, body string, size int) string {
	t.Helper()
	bare := envelopeOf("<!---->" + body)
	pad := size - len(bare)
	if pad < 0 {
		t.Fatalf("size %d is below the bare envelope, %d bytes", size, len(bare))
	}
	doc := envelopeOf("<!--" + strings.Repeat("x", pad) + "-->" + body)
	if len(doc) != size {
		t.Fatalf("padded envelope is %d bytes, want %d", len(doc), size)
	}
	return doc
}

// scriptCam answers every POST with reply, and records request bodies.
type scriptCam struct {
	srv   *httptest.Server
	reply func(r *http.Request, body string) (int, string)

	mu     sync.Mutex
	bodies []string
}

func newScriptCam(t *testing.T, reply func(r *http.Request, body string) (int, string)) *scriptCam {
	t.Helper()
	c := &scriptCam{reply: reply}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		c.bodies = append(c.bodies, string(b))
		c.mu.Unlock()
		status, doc := c.reply(r, string(b))
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, doc)
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *scriptCam) lastBody() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.bodies) == 0 {
		return ""
	}
	return c.bodies[len(c.bodies)-1]
}

func (c *scriptCam) open(t *testing.T, cfg Config, opts ...Option) *Session {
	t.Helper()
	cfg.Endpoint = c.srv.URL + "/onvif/device_service"
	s, err := Open(cfg, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func faultBody(code string) string {
	return `<s:Fault><s:Code><s:Value>s:Sender</s:Value><s:Subcode><s:Value>ter:` + code + `</s:Value></s:Subcode></s:Code>` +
		`<s:Reason><s:Text xml:lang="en">` + code + `</s:Text></s:Reason></s:Fault>`
}

func faultDoc(code string) string { return envelopeOf(faultBody(code)) }

func TestResponseElementCheck(t *testing.T) {
	creds := Config{Username: "admin", Password: "secret"}
	tests := []struct {
		name   string
		cfg    Config
		opts   []Option
		status int
		doc    string
		check  func(t *testing.T, resp *device.GetDeviceInformationResponse, err error)
	}{
		{
			name: "expected element", status: 200, doc: envelopeOf(deviceInfoReply),
			check: func(t *testing.T, resp *device.GetDeviceInformationResponse, err error) {
				if err != nil || resp.Manufacturer != "Acme" || resp.HardwareId != "h1" {
					t.Fatalf("resp = %+v, err = %v", resp, err)
				}
			},
		},
		{
			name: "expected element through the auth ladder", cfg: creds, opts: []Option{WithAuth(AuthPasswordDigest)},
			status: 200, doc: envelopeOf(deviceInfoReply),
			check: func(t *testing.T, resp *device.GetDeviceInformationResponse, err error) {
				if err != nil || resp.Model != "M1" {
					t.Fatalf("resp = %+v, err = %v", resp, err)
				}
			},
		},
		{
			name: "other namespace, same local name", status: 200,
			doc: envelopeOf(`<x:GetDeviceInformationResponse xmlns:x="urn:other"><x:Model>M2</x:Model></x:GetDeviceInformationResponse>`),
			check: func(t *testing.T, resp *device.GetDeviceInformationResponse, err error) {
				if err != nil || resp.Model != "M2" {
					t.Fatalf("resp = %+v, err = %v", resp, err)
				}
			},
		},
		{
			name: "other element", status: 200, doc: envelopeOf(`<Other/>`),
			check: func(t *testing.T, resp *device.GetDeviceInformationResponse, err error) {
				if resp != nil || !errors.Is(err, ErrUnexpectedResponse) {
					t.Fatalf("resp = %+v, err = %v", resp, err)
				}
				var ue *UnexpectedResponseError
				if !errors.As(err, &ue) {
					t.Fatalf("error %T is not an *UnexpectedResponseError", err)
				}
				want := xml.Name{Space: NamespaceDevice, Local: "GetDeviceInformationResponse"}
				if ue.Operation != "GetDeviceInformation" || ue.Expected != want || ue.Got != (xml.Name{Local: "Other"}) {
					t.Fatalf("error = %+v", ue)
				}
				if msg := err.Error(); !strings.Contains(msg, "Other") || !strings.Contains(msg, "GetDeviceInformationResponse") {
					t.Fatalf("message = %q", msg)
				}
			},
		},
		{
			name: "other element through the auth ladder", cfg: creds, opts: []Option{WithAuth(AuthPasswordDigest)},
			status: 200, doc: envelopeOf(`<tds:GetSystemDateAndTimeResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl"/>`),
			check: func(t *testing.T, resp *device.GetDeviceInformationResponse, err error) {
				var ue *UnexpectedResponseError
				if !errors.As(err, &ue) || ue.Got.Local != "GetSystemDateAndTimeResponse" || ue.Got.Space != NamespaceDevice {
					t.Fatalf("err = %v", err)
				}
			},
		},
		{
			name: "check off", opts: []Option{WithoutResponseCheck()}, status: 200, doc: envelopeOf(`<Other><Model>M3</Model></Other>`),
			check: func(t *testing.T, resp *device.GetDeviceInformationResponse, err error) {
				// The pre-check behaviour: fields are read by local name
				// from whatever element arrived.
				if err != nil || resp.Model != "M3" {
					t.Fatalf("resp = %+v, err = %v", resp, err)
				}
			},
		},
		{
			name: "fault on HTTP 500", status: 500, doc: faultDoc("InvalidArgVal"),
			check: func(t *testing.T, _ *device.GetDeviceInformationResponse, err error) {
				var f *Fault
				if !errors.As(err, &f) || f.Status != 500 || errors.Is(err, ErrUnexpectedResponse) {
					t.Fatalf("err = %v", err)
				}
			},
		},
		{
			name: "fault on HTTP 200", status: 200, doc: faultDoc("ActionNotSupported"),
			check: func(t *testing.T, _ *device.GetDeviceInformationResponse, err error) {
				var f *Fault
				if !errors.As(err, &f) || !errors.Is(err, ErrActionNotSupported) || errors.Is(err, ErrUnexpectedResponse) {
					t.Fatalf("err = %v", err)
				}
			},
		},
		{
			name: "error status with another element", status: 503, doc: envelopeOf(`<Other/>`),
			check: func(t *testing.T, _ *device.GetDeviceInformationResponse, err error) {
				var se *HTTPStatusError
				if !errors.As(err, &se) || se.StatusCode != 503 || errors.Is(err, ErrUnexpectedResponse) {
					t.Fatalf("err = %v", err)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cam := newScriptCam(t, func(*http.Request, string) (int, string) { return tt.status, tt.doc })
			s := cam.open(t, tt.cfg, tt.opts...)
			resp, err := device.GetDeviceInformation(context.Background(), s, device.GetDeviceInformationRequest{})
			tt.check(t, resp, err)
		})
	}
}

// media2 SetEQPreset names its output element SetEQPresetConfigurationResponse
// in the WSDL. The conventional SetEQPresetResponse is accepted too.
func TestResponseElementWSDLIrregularName(t *testing.T) {
	if got := media2.OpSetEQPreset.Output.Local; got != "SetEQPresetConfigurationResponse" {
		t.Fatalf("Output = %s", got)
	}
	for _, reply := range []string{"SetEQPresetConfigurationResponse", "SetEQPresetResponse"} {
		cam := newScriptCam(t, func(*http.Request, string) (int, string) {
			return 200, envelopeOf(`<tr2:` + reply + ` xmlns:tr2="http://www.onvif.org/ver20/media/wsdl"/>`)
		})
		s := cam.open(t, Config{})
		if _, err := media2.SetEQPreset(context.Background(), At(s, cam.srv.URL), media2.SetEQPresetConfiguration{}); err != nil {
			t.Fatalf("%s: %v", reply, err)
		}
	}
}

func TestGeneratedOperationsNameTheirOutput(t *testing.T) {
	for _, tt := range []struct {
		op   Operation
		want xml.Name
	}{
		{device.OpGetDeviceInformation, xml.Name{Space: NamespaceDevice, Local: "GetDeviceInformationResponse"}},
		{media2.OpGetStreamUri, xml.Name{Space: NamespaceMedia2, Local: "GetStreamUriResponse"}},
		{event.OpRenew, xml.Name{Space: "http://docs.oasis-open.org/wsn/b-2", Local: "RenewResponse"}},
		{event.OpPullMessages, xml.Name{Space: NamespaceEvents, Local: "PullMessagesResponse"}},
	} {
		if tt.op.Output != tt.want {
			t.Errorf("%s: Output = %v, want %v", tt.op.Name, tt.op.Output, tt.want)
		}
	}
	// A hand-written operation without Output is not checked.
	cam := newScriptCam(t, func(*http.Request, string) (int, string) { return 200, envelopeOf(`<Anything/>`) })
	s := cam.open(t, Config{})
	var resp device.GetDeviceInformationResponse
	if err := s.Call(context.Background(), actionOp(cam.srv.URL, device.ActionGetDeviceInformation), struct{}{}, &resp); err != nil {
		t.Fatal(err)
	}
}

func TestMaxResponseSize(t *testing.T) {
	creds := Config{Username: "admin", Password: "secret"}
	digestOnly := WithAuth(AuthPasswordDigest)
	const small = 2048
	tests := []struct {
		name    string
		cfg     Config
		opts    []Option
		size    int
		status  int
		wantErr func(error) bool
	}{
		{"default limit, exactly at it", Config{}, nil, DefaultMaxResponseSize, 200, isNil},
		{"default limit, one byte over", Config{}, nil, DefaultMaxResponseSize + 1, 200, isTooLarge},
		{"custom limit, exactly at it", Config{}, []Option{WithMaxResponseSize(small)}, small, 200, isNil},
		{"custom limit, one byte over", Config{}, []Option{WithMaxResponseSize(small)}, small + 1, 200, isTooLarge},
		{"zero uses the default", Config{}, []Option{WithMaxResponseSize(0)}, DefaultMaxResponseSize + 1, 200, isTooLarge},
		{"custom limit above the default", Config{}, []Option{WithMaxResponseSize(DefaultMaxResponseSize + 64)}, DefaultMaxResponseSize + 64, 200, isNil},
		{"auth path, default limit, exactly at it", creds, []Option{digestOnly}, DefaultMaxResponseSize, 200, isNil},
		{"auth path, default limit, one byte over", creds, []Option{digestOnly}, DefaultMaxResponseSize + 1, 200, isTooLarge},
		{"auth path, custom limit, exactly at it", creds, []Option{digestOnly, WithMaxResponseSize(small)}, small, 200, isNil},
		{"auth path, custom limit, one byte over", creds, []Option{digestOnly, WithMaxResponseSize(small)}, small + 1, 200, isTooLarge},
		{"error status over the limit", Config{}, []Option{WithMaxResponseSize(small)}, small + 1, 500, isStatus(500)},
		{"auth path, error status over the limit", creds, []Option{digestOnly, WithMaxResponseSize(small)}, small + 1, 500, isStatus(500)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc := paddedEnvelope(t, deviceInfoReply, tt.size)
			cam := newScriptCam(t, func(*http.Request, string) (int, string) { return tt.status, doc })
			s := cam.open(t, tt.cfg, tt.opts...)
			resp, err := device.GetDeviceInformation(context.Background(), s, device.GetDeviceInformationRequest{})
			if !tt.wantErr(err) {
				t.Fatalf("err = %v", err)
			}
			if err == nil && resp.Manufacturer != "Acme" {
				t.Fatalf("resp = %+v", resp)
			}
			if tt.cfg.Username != "" && !strings.Contains(cam.lastBody(), "UsernameToken") {
				t.Fatal("the call did not go through the authentication ladder")
			}
		})
	}
}

func isNil(err error) bool      { return err == nil }
func isTooLarge(err error) bool { return errors.Is(err, ErrResponseTooLarge) }
func isStatus(code int) func(error) bool {
	return func(err error) bool {
		var se *HTTPStatusError
		return errors.As(err, &se) && se.StatusCode == code && !errors.Is(err, ErrResponseTooLarge)
	}
}

// An oversized HTTP 401 on the ladder is dropped; the status alone moves
// the ladder on, and the call ends as not authorized.
func TestMaxResponseSizeOversizedUnauthorizedOnTheLadder(t *testing.T) {
	big := paddedEnvelope(t, faultBody("NotAuthorized"), 4096)
	cam := newScriptCam(t, func(*http.Request, string) (int, string) { return http.StatusUnauthorized, big })
	s := cam.open(t, Config{Username: "admin", Password: "secret"}, WithMaxResponseSize(1024))
	_, err := device.GetDeviceInformation(context.Background(), s, device.GetDeviceInformationRequest{})
	if !errors.Is(err, ErrNotAuthorized) || errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("err = %v", err)
	}
	cam.mu.Lock()
	all := strings.Join(cam.bodies, "\n")
	cam.mu.Unlock()
	if !strings.Contains(all, "PasswordDigest") {
		t.Fatal("the ladder did not run")
	}
}

// securityHeader is the WS-Security header of one request, as a camera
// reads it.
type securityHeader struct {
	Timestamp *struct {
		Created string `xml:"Created"`
		Expires string `xml:"Expires"`
	} `xml:"Header>Security>Timestamp"`
	Token struct {
		Username string `xml:"Username"`
		Password struct {
			Type  string `xml:"Type,attr"`
			Value string `xml:",chardata"`
		} `xml:"Password"`
		Nonce   string `xml:"Nonce"`
		Created string `xml:"Created"`
	} `xml:"Header>Security>UsernameToken"`
}

func TestSecurityTimestamp(t *testing.T) {
	const user, pass = "admin", "p<a>ss&"
	tests := []struct {
		name          string
		opts          []Option
		wantTimestamp bool
	}{
		{"default", []Option{WithAuth(AuthPasswordDigest)}, true},
		{"default, auto ladder", nil, true},
		{"without timestamp", []Option{WithAuth(AuthPasswordDigest), WithoutTimestamp()}, false},
		{"without timestamp, auto ladder", []Option{WithoutTimestamp()}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var accepted atomic.Int32
			cam := newScriptCam(t, func(_ *http.Request, body string) (int, string) {
				var h securityHeader
				if err := xml.Unmarshal([]byte(body), &h); err != nil || h.Token.Username == "" {
					return http.StatusUnauthorized, faultDoc("NotAuthorized")
				}
				nonce, err := base64.StdEncoding.DecodeString(h.Token.Nonce)
				if err != nil || h.Token.Password.Value != auth.PasswordDigest(nonce, h.Token.Created, pass) {
					return http.StatusUnauthorized, faultDoc("NotAuthorized")
				}
				accepted.Add(1)
				return 200, envelopeOf(deviceInfoReply)
			})
			s := cam.open(t, Config{Username: user, Password: pass}, tt.opts...)
			if _, err := device.GetDeviceInformation(context.Background(), s, device.GetDeviceInformationRequest{}); err != nil {
				t.Fatal(err)
			}
			if accepted.Load() != 1 {
				t.Fatalf("digest accepted %d times", accepted.Load())
			}
			body := cam.lastBody()
			var h securityHeader
			if err := xml.Unmarshal([]byte(body), &h); err != nil {
				t.Fatal(err)
			}
			if !strings.HasSuffix(h.Token.Password.Type, "#PasswordDigest") || h.Token.Created == "" || h.Token.Nonce == "" {
				t.Fatalf("token = %+v", h.Token)
			}
			if got := h.Timestamp != nil; got != tt.wantTimestamp {
				t.Fatalf("Timestamp present = %v, want %v\n%s", got, tt.wantTimestamp, body)
			}
			if !tt.wantTimestamp {
				if strings.Contains(body, "Timestamp") || strings.Contains(body, "Expires") {
					t.Fatalf("timestamp sent:\n%s", body)
				}
				return
			}
			created, err := time.Parse(time.RFC3339, h.Timestamp.Created)
			if err != nil {
				t.Fatal(err)
			}
			expires, err := time.Parse(time.RFC3339, h.Timestamp.Expires)
			if err != nil {
				t.Fatal(err)
			}
			if h.Timestamp.Created != h.Token.Created || expires.Sub(created) != 5*time.Minute {
				t.Fatalf("timestamp = %+v, token Created = %s", *h.Timestamp, h.Token.Created)
			}
		})
	}
}

func TestWithResponseBody(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		doc     string
		wantErr bool
		hook    bool
	}{
		{"success", 200, envelopeOf(deviceInfoReply), false, true},
		{"fault", 500, faultDoc("InvalidArgVal"), true, true},
		{"unexpected element", 200, envelopeOf(`<Other/>`), true, true},
		{"over the limit", 200, paddedEnvelope(t, deviceInfoReply, 4097), true, false},
		{"error status over the limit", 500, paddedEnvelope(t, faultBody("InvalidArgVal"), 4097), true, false},
	}
	paths := []struct {
		name string
		cfg  Config
		opts []Option
	}{
		{"anonymous", Config{}, nil},
		{"auth ladder", Config{Username: "admin", Password: "secret"}, []Option{WithAuth(AuthPasswordDigest)}},
	}
	for _, path := range paths {
		for _, tt := range tests {
			t.Run(path.name+"/"+tt.name, func(t *testing.T) {
				testResponseHook(t, path.cfg, append([]Option{WithMaxResponseSize(4096)}, path.opts...), tt.status, tt.doc, tt.wantErr, tt.hook)
			})
		}
	}
}

func testResponseHook(t *testing.T, cfg Config, opts []Option, status int, doc string, wantErr, wantHook bool) {
	t.Helper()
	cam := newScriptCam(t, func(*http.Request, string) (int, string) { return status, doc })
	s := cam.open(t, cfg, opts...)
	var got [][]byte
	ctx := WithResponseBody(context.Background(), func(b []byte) {
		got = append(got, bytes.Clone(b))
	})
	_, err := device.GetDeviceInformation(ctx, s, device.GetDeviceInformationRequest{})
	if (err != nil) != wantErr {
		t.Fatalf("err = %v", err)
	}
	if status >= 400 {
		var se *HTTPStatusError
		var f *Fault
		if !errors.As(err, &se) && !errors.As(err, &f) {
			t.Fatalf("err = %v", err)
		}
	}
	if !wantHook {
		if len(got) != 0 {
			t.Fatalf("hook ran %d times, first with %d bytes", len(got), len(got[0]))
		}
		return
	}
	if len(got) != 1 || string(got[0]) != doc {
		t.Fatalf("hook saw %q", got)
	}
}

func TestWithResponseBodyNestedHooksAllRun(t *testing.T) {
	cam := newScriptCam(t, func(*http.Request, string) (int, string) { return 200, envelopeOf(deviceInfoReply) })
	s := cam.open(t, Config{})
	var order []string
	ctx := WithResponseBody(context.Background(), func([]byte) { order = append(order, "outer") })
	ctx = WithResponseBody(ctx, nil)
	ctx = WithResponseBody(ctx, func([]byte) { order = append(order, "inner") })
	if _, err := device.GetDeviceInformation(ctx, s, device.GetDeviceInformationRequest{}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(order, ",") != "inner,outer" {
		t.Fatalf("order = %v", order)
	}
}

// Subscription.Pull keeps its own response hook. A caller's hook still
// sees the PullMessages answer.
func TestWithResponseBodySeesPull(t *testing.T) {
	cam := newPullCam(t)
	s, err := Open(Config{Endpoint: cam.srv.URL + "/onvif/device_service"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sub, err := NewSubscription(s, SubscriptionConfig{Endpoint: cam.srv.URL + "/events"})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var seen []string
	ctx := WithResponseBody(context.Background(), func(b []byte) {
		mu.Lock()
		seen = append(seen, soapBodyElement(string(b)).Local)
		mu.Unlock()
	})
	if _, err := sub.Create(ctx); err != nil {
		t.Fatal(err)
	}
	res, err := sub.Pull(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Notifications) != 1 {
		t.Fatalf("notifications = %+v", res.Notifications)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(seen, ",") != "CreatePullPointSubscriptionResponse,PullMessagesResponse" {
		t.Fatalf("hook saw %v", seen)
	}
}

// A redirect on the same host follows the caller's CheckRedirect, which
// can refuse it. A redirect to another host is never followed, even when
// the caller's CheckRedirect allows everything.
func TestRedirectPolicyWithCustomClient(t *testing.T) {
	var targetHits atomic.Int32
	target := newScriptCam(t, func(*http.Request, string) (int, string) {
		targetHits.Add(1)
		return 200, envelopeOf(deviceInfoReply)
	})
	_, port, _ := strings.Cut(strings.TrimPrefix(target.srv.URL, "http://"), ":")
	cases := []struct {
		name      string
		location  func(base string) string
		check     func(*http.Request, []*http.Request) error
		wantHits  int32
		wantError bool
	}{
		{"same host, caller allows", func(base string) string { return base + "/moved" }, nil, 0, false},
		{"same host, caller refuses", func(base string) string { return base + "/moved" },
			func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, 0, true},
		{"other host, caller allows all", func(string) string { return "http://localhost:" + port + "/elsewhere" },
			func(*http.Request, []*http.Request) error { return nil }, 0, true},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			targetHits.Store(0)
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/moved" {
					w.Header().Set("Content-Type", "application/soap+xml")
					_, _ = io.WriteString(w, envelopeOf(deviceInfoReply))
					return
				}
				http.Redirect(w, r, tt.location(srv.URL), http.StatusTemporaryRedirect)
			}))
			defer srv.Close()
			client := &http.Client{CheckRedirect: tt.check}
			s, err := Open(Config{Endpoint: srv.URL + "/onvif/device_service"}, WithHTTPClient(client))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			_, err = device.GetDeviceInformation(context.Background(), s, device.GetDeviceInformationRequest{})
			if (err != nil) != tt.wantError {
				t.Fatalf("err = %v", err)
			}
			if targetHits.Load() != tt.wantHits {
				t.Fatalf("other host reached %d times", targetHits.Load())
			}
		})
	}
}

// One session with every new option, used from many goroutines. Run with
// -race.
func TestHardeningOptionsConcurrent(t *testing.T) {
	cam := newScriptCam(t, func(_ *http.Request, body string) (int, string) {
		if !strings.Contains(body, "UsernameToken") {
			return http.StatusUnauthorized, faultDoc("NotAuthorized")
		}
		if strings.Contains(body, "GetSystemDateAndTime") {
			return 200, envelopeOf(`<Other/>`)
		}
		return 200, envelopeOf(deviceInfoReply)
	})
	s := cam.open(t, Config{Username: "admin", Password: "secret"},
		WithMaxResponseSize(64<<10), WithoutTimestamp())
	var wg sync.WaitGroup
	var bodies atomic.Int64
	errs := make(chan error, 64)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx := WithResponseBody(context.Background(), func(b []byte) { bodies.Add(int64(len(b))) })
			if i%2 == 0 {
				if _, err := device.GetDeviceInformation(ctx, s, device.GetDeviceInformationRequest{}); err != nil {
					errs <- fmt.Errorf("GetDeviceInformation: %w", err)
				}
				return
			}
			if _, err := device.GetSystemDateAndTime(ctx, s, device.GetSystemDateAndTimeRequest{}); !errors.Is(err, ErrUnexpectedResponse) {
				errs <- fmt.Errorf("GetSystemDateAndTime: %v", err)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if bodies.Load() == 0 {
		t.Fatal("response hook never ran")
	}
}

// The clock read of Connect stays best effort: a misnamed answer leaves
// the device time unknown and Connect goes on, with or without
// credentials.
func TestConnectToleratesMisnamedClockAnswer(t *testing.T) {
	for _, cfg := range []Config{{}, {Username: "admin", Password: "secret"}} {
		cam := newFakeCam(t)
		cam.answers["GetSystemDateAndTime"] = func(w http.ResponseWriter, _ camReq) {
			writeEnvelope(w, `<tds:GetSystemDateAndTimeResponse2 xmlns:tds="http://www.onvif.org/ver10/device/wsdl"/>`)
		}
		cam.services = func(base string) string {
			return servicesList([2]string{NamespaceDevice, base + "/onvif/device_service"})
		}
		s := connectFake(t, cam, cfg)
		if addrOf(s, NamespaceDevice) == "" {
			t.Fatalf("%+v: device service not bound", cfg)
		}
		// The check still applies to the call itself.
		if _, err := device.GetSystemDateAndTime(context.Background(), s, device.GetSystemDateAndTimeRequest{}); !errors.Is(err, ErrUnexpectedResponse) {
			t.Fatalf("%+v: err = %v", cfg, err)
		}
	}
}

func TestMaxResponseSizeNoLimit(t *testing.T) {
	doc := paddedEnvelope(t, deviceInfoReply, DefaultMaxResponseSize+1)
	for _, cfg := range []Config{{}, {Username: "admin", Password: "secret"}} {
		cam := newScriptCam(t, func(*http.Request, string) (int, string) { return 200, doc })
		s := cam.open(t, cfg, WithAuth(AuthPasswordDigest), WithMaxResponseSize(math.MaxInt64))
		resp, err := device.GetDeviceInformation(context.Background(), s, device.GetDeviceInformationRequest{})
		if err != nil || resp.Model != "M1" {
			t.Fatalf("%+v: resp = %+v, err = %v", cfg, resp, err)
		}
	}
}

func TestUncheckedCaller(t *testing.T) {
	cam := newScriptCam(t, func(*http.Request, string) (int, string) {
		return 200, envelopeOf(`<Other><Model>M9</Model></Other>`)
	})
	s := cam.open(t, Config{})
	if _, err := device.GetDeviceInformation(context.Background(), s, device.GetDeviceInformationRequest{}); !errors.Is(err, ErrUnexpectedResponse) {
		t.Fatalf("session: err = %v", err)
	}
	resp, err := device.GetDeviceInformation(context.Background(), Unchecked(s), device.GetDeviceInformationRequest{})
	if err != nil || resp.Model != "M9" {
		t.Fatalf("unchecked: resp = %+v, err = %v", resp, err)
	}
	// The wrapper does not change the operation for other callers.
	if device.OpGetDeviceInformation.Output.Local != "GetDeviceInformationResponse" {
		t.Fatal("Output was cleared on the shared operation")
	}
}
