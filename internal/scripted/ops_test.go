package scripted_test

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deepch/onvif/internal/scripted"
	"github.com/deepch/onvif/internal/soap"
	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/event"
	"github.com/deepch/onvif/svc/media"
	"github.com/deepch/onvif/svc/media2"
)

func TestMediaProfiles(t *testing.T) {
	srv := scripted.New()
	defer srv.Close()
	ctx := context.Background()
	caller, _ := callerFor(srv)

	got1, err := media.GetProfiles(ctx, caller, media.GetProfilesRequest{})
	if err != nil {
		t.Fatalf("Media GetProfiles: %v", err)
	}
	if len(got1.Profiles) != 1 {
		t.Fatalf("Media profiles = %+v", got1.Profiles)
	}
	if got1.Profiles[0].Token != "media1-token" || got1.Profiles[0].Name != "Media1" {
		t.Fatalf("Media profile = %+v", got1.Profiles[0])
	}

	got2, err := media2.GetProfiles(ctx, caller, media2.GetProfilesRequest{})
	if err != nil {
		t.Fatalf("Media2 GetProfiles: %v", err)
	}
	if len(got2.Profiles) != 1 {
		t.Fatalf("Media2 profiles = %+v", got2.Profiles)
	}
	if got2.Profiles[0].Token != "media2-token" || got2.Profiles[0].Name != "Media2" {
		t.Fatalf("Media2 profile = %+v", got2.Profiles[0])
	}
	if got1.Profiles[0].Name == got2.Profiles[0].Name || got1.Profiles[0].Token == got2.Profiles[0].Token {
		t.Fatal("Media and Media2 returned the same profile")
	}
}

func TestMedia2StreamURI(t *testing.T) {
	srv := scripted.New()
	defer srv.Close()
	ctx := context.Background()
	caller, _ := callerFor(srv)

	got, err := media2.GetStreamUri(ctx, caller, media2.GetStreamUriRequest{
		Protocol:     "RTSP",
		ProfileToken: "media2-token",
	})
	if err != nil {
		t.Fatalf("GetStreamUri: %v", err)
	}
	if got.Uri != "rtsp://example.test/media2" {
		t.Fatalf("Uri = %q", got.Uri)
	}

	_, err = media2.GetStreamUri(ctx, caller, media2.GetStreamUriRequest{
		Protocol:     "RTSP",
		ProfileToken: "media1-token",
	})
	requireSenderFault(t, err)

	_, err = media2.GetStreamUri(ctx, caller, media2.GetStreamUriRequest{Protocol: "RTSP"})
	requireSenderFault(t, err)
}

func TestMediaStreamURI(t *testing.T) {
	srv := scripted.New()
	defer srv.Close()
	ctx := context.Background()
	caller, cap := callerFor(srv)

	// MediaUri.Timeout is xs:duration. Decode rejects that schema type, so
	// the generated call is checked from the SOAP document it received.
	_, err := media.GetStreamUri(ctx, caller, media.GetStreamUriRequest{
		ProfileToken: "media1-token",
		StreamSetup: schema.StreamSetup{
			Stream:    "RTP-Unicast",
			Transport: schema.Transport{Protocol: "RTSP"},
		},
	})
	if fault, ok := err.(*soap.FaultError); ok {
		t.Fatalf("GetStreamUri fault: %v", fault)
	}
	body := cap.last(t)
	requireSOAP12(t, cap.header(t), body)
	if cap.code(t) != http.StatusOK {
		t.Fatalf("status = %d, body = %s", cap.code(t), body)
	}
	uri := childText(t, body, "MediaUri", "Uri")
	if uri != "rtsp://example.test/media1" {
		t.Fatalf("Uri = %q, body = %s", uri, body)
	}
	if childText(t, body, "MediaUri", "InvalidAfterConnect") != "false" {
		t.Fatalf("InvalidAfterConnect, body = %s", body)
	}
	if childText(t, body, "MediaUri", "InvalidAfterReboot") != "false" {
		t.Fatalf("InvalidAfterReboot, body = %s", body)
	}
	timeout := childText(t, body, "MediaUri", "Timeout")
	if timeout == "" || !strings.HasPrefix(timeout, "P") {
		t.Fatalf("Timeout = %q", timeout)
	}

	_, err = media.GetStreamUri(ctx, caller, media.GetStreamUriRequest{
		ProfileToken: "other-token",
		StreamSetup: schema.StreamSetup{
			Stream:    "RTP-Unicast",
			Transport: schema.Transport{Protocol: "RTSP"},
		},
	})
	requireSenderFault(t, err)
}

func TestPullPoint(t *testing.T) {
	srv := scripted.New()
	defer srv.Close()
	ctx := context.Background()
	caller, cap := callerFor(srv)

	// CurrentTime and TerminationTime are xs:dateTime. Decode rejects that
	// schema type, so these calls check the SOAP document they received.
	before := time.Now().UTC().Add(-time.Second)
	_, err := event.CreatePullPointSubscription(ctx, caller, event.CreatePullPointSubscriptionRequest{})
	if fault, ok := err.(*soap.FaultError); ok {
		t.Fatalf("CreatePullPointSubscription fault: %v", fault)
	}
	body := cap.last(t)
	requireSOAP12(t, cap.header(t), body)
	if cap.code(t) != http.StatusOK {
		t.Fatalf("create status = %d, body = %s", cap.code(t), body)
	}
	addr := childText(t, body, "SubscriptionReference", "Address")
	assertSameServer(t, srv.URL, addr)
	current := parseTime(t, childText(t, body, "CreatePullPointSubscriptionResponse", "CurrentTime"))
	termination := parseTime(t, childText(t, body, "CreatePullPointSubscriptionResponse", "TerminationTime"))
	if !termination.After(time.Now()) || !termination.After(current) || current.Before(before) {
		t.Fatalf("current = %s, termination = %s", current, termination)
	}

	started := time.Now()
	_, err = event.PullMessages(ctx, &soap.Transport{
		HTTP:    cap.client(),
		Resolve: func(op soap.Operation) (soap.Operation, error) { op.Endpoint = addr; return op, nil },
	}, event.PullMessagesRequest{Timeout: "PT60S", MessageLimit: 1})
	elapsed := time.Since(started)
	if fault, ok := err.(*soap.FaultError); ok {
		t.Fatalf("PullMessages fault: %v", fault)
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("PullMessages blocked for %s", elapsed)
	}
	body = cap.last(t)
	requireSOAP12(t, cap.header(t), body)
	if cap.code(t) != http.StatusOK {
		t.Fatalf("pull status = %d, body = %s", cap.code(t), body)
	}
	if countLocal(t, body, "NotificationMessage") != 1 {
		t.Fatalf("notifications, body = %s", body)
	}
	pullCurrent := parseTime(t, childText(t, body, "PullMessagesResponse", "CurrentTime"))
	if pullCurrent.Before(before) || pullCurrent.After(time.Now().UTC().Add(time.Minute)) {
		t.Fatalf("pull current = %s", pullCurrent)
	}

	_, err = event.Renew(ctx, &soap.Transport{
		HTTP:    cap.client(),
		Resolve: func(op soap.Operation) (soap.Operation, error) { op.Endpoint = addr; return op, nil },
	}, schema.WsntRenew{TerminationTime: "PT60S"})
	if fault, ok := err.(*soap.FaultError); ok {
		t.Fatalf("Renew fault: %v", fault)
	}
	body = cap.last(t)
	requireSOAP12(t, cap.header(t), body)
	if cap.code(t) != http.StatusOK {
		t.Fatalf("renew status = %d, body = %s", cap.code(t), body)
	}
	renewed := parseTime(t, childText(t, body, "RenewResponse", "TerminationTime"))
	if !renewed.After(time.Now()) {
		t.Fatalf("renewed = %s", renewed)
	}

	unsub, err := event.Unsubscribe(ctx, &soap.Transport{
		HTTP:    cap.client(),
		Resolve: func(op soap.Operation) (soap.Operation, error) { op.Endpoint = addr; return op, nil },
	}, schema.WsntUnsubscribe{})
	if err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}
	if unsub == nil {
		t.Fatal("Unsubscribe response is nil")
	}
	body = cap.last(t)
	requireSOAP12(t, cap.header(t), body)
	if cap.code(t) != http.StatusOK {
		t.Fatalf("unsubscribe status = %d, body = %s", cap.code(t), body)
	}
	if !bytes.Contains(body, []byte("UnsubscribeResponse")) || bytes.Contains(body, []byte("<s:Fault>")) {
		t.Fatalf("body = %s", body)
	}
	if elementText(t, body, "TerminationTime") != nil || elementText(t, body, "NotificationMessage") != nil {
		t.Fatalf("unsubscribe body = %s", body)
	}
}

func TestOtherMediaAndEventOperationsFault(t *testing.T) {
	srv := scripted.New()
	defer srv.Close()
	ctx := context.Background()
	caller, _ := callerFor(srv)

	_, err := media.GetSnapshotUri(ctx, caller, media.GetSnapshotUriRequest{ProfileToken: "media1-token"})
	requireSenderFault(t, err)

	_, err = event.Seek(ctx, caller, event.SeekRequest{UtcTime: "2020-01-02T03:04:05Z"})
	requireSenderFault(t, err)
}

func requireSenderFault(t *testing.T, err error) {
	t.Helper()
	var fault *soap.FaultError
	if !errors.As(err, &fault) {
		t.Fatalf("error = %v", err)
	}
	if fault.Status != http.StatusBadRequest {
		t.Fatalf("status = %d, fault = %v", fault.Status, fault)
	}
	if !strings.Contains(fault.Code, "Sender") {
		t.Fatalf("code = %q", fault.Code)
	}
}

func assertSameServer(t *testing.T, server, raw string) {
	t.Helper()
	got, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("address %q: %v", raw, err)
	}
	base, err := url.Parse(server)
	if err != nil {
		t.Fatal(err)
	}
	if got.Scheme != base.Scheme || got.Host != base.Host || got.Host == "" || got.Path == "" {
		t.Fatalf("address = %s, server = %s", raw, server)
	}
}

func parseTime(t *testing.T, raw string) time.Time {
	t.Helper()
	got, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		t.Fatalf("time %q: %v", raw, err)
	}
	return got
}

// childText returns the text of the named child of the first element with
// parent local name. Address text is the subscription URL.
func childText(t *testing.T, body []byte, parent, child string) string {
	t.Helper()
	dec := xml.NewDecoder(bytes.NewReader(body))
	depth := 0
	parentDepth := 0
	inParent := false
	capture := false
	var buf strings.Builder
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			t.Fatalf("missing %s/%s in %s", parent, child, body)
		}
		if err != nil {
			t.Fatalf("XML: %v", err)
		}
		switch el := tok.(type) {
		case xml.StartElement:
			depth++
			if !inParent && el.Name.Local == parent {
				inParent = true
				parentDepth = depth
				continue
			}
			if inParent && depth == parentDepth+1 && el.Name.Local == child && !capture {
				capture = true
				buf.Reset()
			}
		case xml.CharData:
			if capture {
				buf.Write(el)
			}
		case xml.EndElement:
			if capture && el.Name.Local == child {
				return strings.TrimSpace(buf.String())
			}
			if inParent && el.Name.Local == parent && depth == parentDepth {
				t.Fatalf("missing %s/%s in %s", parent, child, body)
			}
			depth--
		}
	}
}

func countLocal(t *testing.T, body []byte, local string) int {
	t.Helper()
	dec := xml.NewDecoder(bytes.NewReader(body))
	n := 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return n
		}
		if err != nil {
			t.Fatalf("XML: %v", err)
		}
		start, ok := tok.(xml.StartElement)
		if ok && start.Name.Local == local {
			n++
		}
	}
}

type captured struct {
	base   http.RoundTripper
	mu     sync.Mutex
	resp   []byte
	hdr    http.Header
	status int
}

func callerFor(srv *httptest.Server) (soap.Caller, *captured) {
	cap := &captured{base: &http.Transport{Proxy: nil}}
	return &soap.Transport{
		HTTP:    &http.Client{Timeout: 5 * time.Second, Transport: cap},
		Resolve: func(op soap.Operation) (soap.Operation, error) { op.Endpoint = srv.URL; return op, nil },
	}, cap
}

func (c *captured) client() *http.Client {
	return &http.Client{Timeout: 5 * time.Second, Transport: c}
}

func (c *captured) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := c.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.resp = append([]byte(nil), body...)
	c.hdr = resp.Header.Clone()
	c.status = resp.StatusCode
	c.mu.Unlock()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp, nil
}

func (c *captured) last(t *testing.T) []byte {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.resp == nil {
		t.Fatal("no response captured")
	}
	return append([]byte(nil), c.resp...)
}

func (c *captured) header(t *testing.T) http.Header {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hdr.Clone()
}

func (c *captured) code(t *testing.T) int {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}
