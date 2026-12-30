package onvif

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deepch/onvif/internal/soap"
	"github.com/deepch/onvif/svc/event"
)

func TestPullInvalidParameterRetriesFiveSeconds(t *testing.T) {
	var srv *httptest.Server
	var pulls []recordedPull
	var mu sync.Mutex
	var creates int
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readPullBody(t, r)
		switch soapActionOf(r) {
		case event.ActionCreatePullPointSubscription:
			mu.Lock()
			creates++
			mu.Unlock()
			writePullXML(w, http.StatusOK, createPullPointXML(srv.URL+"/onvif/events/sub"))
		case event.ActionPullMessages:
			timeout, limit := pullParams(t, body)
			mu.Lock()
			pulls = append(pulls, recordedPull{timeout: timeout, limit: limit})
			mu.Unlock()
			if timeout == "PT5S" && limit == 1 {
				writePullXML(w, http.StatusOK, pullMessagesXML())
				return
			}
			writePullXML(w, http.StatusInternalServerError, invalidParameterFault(""))
		default:
			t.Errorf("unexpected action %s", soapActionOf(r))
			http.Error(w, "unexpected", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	s := newPullSubscription(t, srv.URL+"/onvif/events")
	ctx := context.Background()
	if _, err := s.Create(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pull(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pull(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if creates != 1 {
		t.Fatalf("Create calls = %d", creates)
	}
	want := []recordedPull{{"PT60S", 10}, {"PT5S", 1}, {"PT5S", 1}}
	if len(pulls) != len(want) {
		t.Fatalf("pulls = %+v", pulls)
	}
	for i, w := range want {
		if pulls[i] != w {
			t.Fatalf("pull %d = %+v, want %+v", i, pulls[i], w)
		}
	}
	if s.pullTimeout != 5*time.Second || s.limit != 1 {
		t.Fatalf("stored timeout %s limit %d", s.pullTimeout, s.limit)
	}
}

func TestPullAcceptedDefaultIsCalledOnce(t *testing.T) {
	var srv *httptest.Server
	var pulls []recordedPull
	var mu sync.Mutex
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readPullBody(t, r)
		switch soapActionOf(r) {
		case event.ActionCreatePullPointSubscription:
			writePullXML(w, http.StatusOK, createPullPointXML(srv.URL+"/onvif/events/sub"))
		case event.ActionPullMessages:
			timeout, limit := pullParams(t, body)
			mu.Lock()
			pulls = append(pulls, recordedPull{timeout: timeout, limit: limit})
			n := len(pulls)
			mu.Unlock()
			if n != 1 || timeout != "PT60S" || limit != 10 {
				t.Errorf("pull %d = %s limit %d", n, timeout, limit)
			}
			writePullXML(w, http.StatusOK, pullMessagesXML())
		default:
			t.Errorf("unexpected action %s", soapActionOf(r))
			http.Error(w, "unexpected", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	s := newPullSubscription(t, srv.URL+"/onvif/events")
	ctx := context.Background()
	if _, err := s.Create(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pull(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(pulls) != 1 || pulls[0] != (recordedPull{"PT60S", 10}) {
		t.Fatalf("pulls = %+v", pulls)
	}
	if s.pullTimeout != time.Minute || s.limit != defaultMessageLimit {
		t.Fatalf("stored timeout %s limit %d", s.pullTimeout, s.limit)
	}
}

func TestPullInvalidParameterThenOneSecond(t *testing.T) {
	var srv *httptest.Server
	var pulls []recordedPull
	var mu sync.Mutex
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readPullBody(t, r)
		switch soapActionOf(r) {
		case event.ActionCreatePullPointSubscription:
			writePullXML(w, http.StatusOK, createPullPointXML(srv.URL+"/onvif/events/sub"))
		case event.ActionPullMessages:
			timeout, limit := pullParams(t, body)
			mu.Lock()
			pulls = append(pulls, recordedPull{timeout: timeout, limit: limit})
			mu.Unlock()
			if timeout == "PT1S" && limit == 1 {
				writePullXML(w, http.StatusOK, pullMessagesXML())
				return
			}
			writePullXML(w, http.StatusInternalServerError, invalidParameterFault(""))
		default:
			t.Errorf("unexpected action %s", soapActionOf(r))
		}
	}))
	defer srv.Close()

	s := newPullSubscription(t, srv.URL+"/onvif/events")
	if _, err := s.Create(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pull(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []recordedPull{{"PT60S", 10}, {"PT5S", 1}, {"PT1S", 1}}
	if len(pulls) != len(want) {
		t.Fatalf("pulls = %+v", pulls)
	}
	for i, w := range want {
		if pulls[i] != w {
			t.Fatalf("pull %d = %+v, want %+v", i, pulls[i], w)
		}
	}
	if s.pullTimeout != time.Second || s.limit != 1 {
		t.Fatalf("stored timeout %s limit %d", s.pullTimeout, s.limit)
	}
}

func TestPullMessagesFaultUsesDeviceLimits(t *testing.T) {
	var srv *httptest.Server
	var pulls []recordedPull
	var mu sync.Mutex
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readPullBody(t, r)
		switch soapActionOf(r) {
		case event.ActionCreatePullPointSubscription:
			writePullXML(w, http.StatusOK, createPullPointXML(srv.URL+"/onvif/events/sub"))
		case event.ActionPullMessages:
			timeout, limit := pullParams(t, body)
			mu.Lock()
			pulls = append(pulls, recordedPull{timeout: timeout, limit: limit})
			mu.Unlock()
			if timeout == "PT10S" && limit == 4 {
				writePullXML(w, http.StatusOK, pullMessagesXML())
				return
			}
			writePullXML(w, http.StatusInternalServerError, pullMessagesFaultXML("PT10S", 4))
		default:
			t.Errorf("unexpected action %s", soapActionOf(r))
		}
	}))
	defer srv.Close()

	s := newPullSubscription(t, srv.URL+"/onvif/events")
	if _, err := s.Create(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pull(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []recordedPull{{"PT60S", 10}, {"PT10S", 4}}
	if len(pulls) != len(want) {
		t.Fatalf("pulls = %+v", pulls)
	}
	for i, w := range want {
		if pulls[i] != w {
			t.Fatalf("pull %d = %+v, want %+v", i, pulls[i], w)
		}
	}
	if s.pullTimeout != 10*time.Second || s.limit != 4 {
		t.Fatalf("stored timeout %s limit %d", s.pullTimeout, s.limit)
	}
}

func TestPullFaultLimitsAreCappedToTheAsk(t *testing.T) {
	var srv *httptest.Server
	var pulls int
	var mu sync.Mutex
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readPullBody(t, r)
		switch soapActionOf(r) {
		case event.ActionCreatePullPointSubscription:
			writePullXML(w, http.StatusOK, createPullPointXML(srv.URL+"/onvif/events/sub"))
		case event.ActionPullMessages:
			timeout, limit := pullParams(t, body)
			mu.Lock()
			pulls++
			n := pulls
			mu.Unlock()
			if n != 1 || timeout != "PT60S" || limit != 10 {
				t.Errorf("pull %d = %s limit %d", n, timeout, limit)
			}
			// Larger than the asked minute and ten messages, so the cap
			// is the pair that already failed.
			writePullXML(w, http.StatusInternalServerError, pullMessagesFaultXML("PT2M", 100))
		default:
			t.Errorf("unexpected action %s", soapActionOf(r))
		}
	}))
	defer srv.Close()

	s := newPullSubscription(t, srv.URL+"/onvif/events")
	if _, err := s.Create(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, err := s.Pull(context.Background())
	if err == nil {
		t.Fatal("pull succeeded")
	}
	var fault *soap.FaultError
	if !errors.As(err, &fault) || detailLocal(fault.Detail) != "PullMessagesFaultResponse" {
		t.Fatalf("error = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if pulls != 1 {
		t.Fatalf("pulls = %d", pulls)
	}
}

func TestPullOtherFaultIsNotRetried(t *testing.T) {
	var srv *httptest.Server
	var pulls int
	var mu sync.Mutex
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = readPullBody(t, r)
		switch soapActionOf(r) {
		case event.ActionCreatePullPointSubscription:
			writePullXML(w, http.StatusOK, createPullPointXML(srv.URL+"/onvif/events/sub"))
		case event.ActionPullMessages:
			mu.Lock()
			pulls++
			mu.Unlock()
			writePullXML(w, http.StatusInternalServerError, notAuthorizedFaultXML())
		default:
			t.Errorf("unexpected action %s", soapActionOf(r))
		}
	}))
	defer srv.Close()

	s := newPullSubscription(t, srv.URL+"/onvif/events")
	if _, err := s.Create(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, err := s.Pull(context.Background())
	if err == nil || !strings.Contains(err.Error(), "onvif: pull messages:") {
		t.Fatalf("error = %v", err)
	}
	var fault *soap.FaultError
	if !errors.As(err, &fault) || !fault.NotAuthorized() {
		t.Fatalf("error = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if pulls != 1 {
		t.Fatalf("pulls = %d", pulls)
	}
}

func TestPullStopsWhenTheShorterTryIsAnotherFault(t *testing.T) {
	var srv *httptest.Server
	var pulls []recordedPull
	var mu sync.Mutex
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readPullBody(t, r)
		switch soapActionOf(r) {
		case event.ActionCreatePullPointSubscription:
			writePullXML(w, http.StatusOK, createPullPointXML(srv.URL+"/onvif/events/sub"))
		case event.ActionPullMessages:
			timeout, limit := pullParams(t, body)
			mu.Lock()
			pulls = append(pulls, recordedPull{timeout: timeout, limit: limit})
			n := len(pulls)
			mu.Unlock()
			if n == 1 {
				writePullXML(w, http.StatusInternalServerError, invalidParameterFault(""))
				return
			}
			writePullXML(w, http.StatusInternalServerError, notAuthorizedFaultXML())
		default:
			t.Errorf("unexpected action %s", soapActionOf(r))
		}
	}))
	defer srv.Close()

	s := newPullSubscription(t, srv.URL+"/onvif/events")
	if _, err := s.Create(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, err := s.Pull(context.Background())
	var fault *soap.FaultError
	if !errors.As(err, &fault) || !fault.NotAuthorized() {
		t.Fatalf("error = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []recordedPull{{"PT60S", 10}, {"PT5S", 1}}
	if len(pulls) != len(want) {
		t.Fatalf("pulls = %+v", pulls)
	}
	for i, w := range want {
		if pulls[i] != w {
			t.Fatalf("pull %d = %+v, want %+v", i, pulls[i], w)
		}
	}
}

func TestPullPointLiteralPercent(t *testing.T) {
	const marker = "PullSubManager_2026-12-08%14:43:55_4"
	var srv *httptest.Server
	var mu sync.Mutex
	var seen []string
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readPullBody(t, r)
		if strings.ContainsRune(r.URL.Path, '\x14') || strings.ContainsRune(r.RequestURI, '\x14') {
			t.Errorf("%%14 became a control character: path %q uri %q", r.URL.Path, r.RequestURI)
		}
		action := soapActionOf(r)
		mu.Lock()
		seen = append(seen, action+" "+r.URL.Path)
		mu.Unlock()
		switch action {
		case event.ActionCreatePullPointSubscription:
			writePullXML(w, http.StatusOK, createPullPointXML(srv.URL+"/onvif/Events/"+marker))
		case event.ActionPullMessages, event.ActionRenew, event.ActionUnsubscribe:
			if !strings.Contains(r.URL.Path, "%14") {
				t.Errorf("path %q lost the literal percent", r.URL.Path)
			}
			if !strings.Contains(r.RequestURI, "%2514") {
				t.Errorf("request URI %q did not keep the percent encoded", r.RequestURI)
			}
			if action == event.ActionPullMessages {
				// Keep the advertised path across a firmware timeout fallback.
				timeout, _ := pullParams(t, body)
				if timeout != "PT5S" {
					writePullXML(w, http.StatusInternalServerError, invalidParameterFault(""))
					return
				}
				writePullXML(w, http.StatusOK, pullMessagesXML())
				return
			}
			if action == event.ActionRenew {
				writePullXML(w, http.StatusOK, renewXML())
				return
			}
			writePullXML(w, http.StatusOK, unsubscribeXML())
		default:
			t.Errorf("unexpected action %s", action)
		}
	}))
	defer srv.Close()

	s := newPullSubscription(t, srv.URL+"/onvif/events")
	ctx := context.Background()
	created, err := s.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(created.Address, '\x14') || !strings.Contains(created.Address, "%14") {
		t.Fatalf("address = %q", created.Address)
	}
	if _, err := s.Pull(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Renew(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Unsubscribe(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 5 {
		t.Fatalf("requests = %v", seen)
	}
}

func TestParseXSDuration(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
		ok   bool
	}{
		{in: "PT60S", want: time.Minute, ok: true},
		{in: "PT5S", want: 5 * time.Second, ok: true},
		{in: "PT1M", want: time.Minute, ok: true},
		{in: "PT1M30S", want: 90 * time.Second, ok: true},
		{in: "PT2M", want: 2 * time.Minute, ok: true},
		{in: "PT0.5S", want: 500 * time.Millisecond, ok: true},
		{in: "P1Y"},
		{in: "P1M"},
		{in: "PT"},
		{in: ""},
	}
	for _, tc := range cases {
		got, ok := parseXSDuration(tc.in)
		if ok != tc.ok || (tc.ok && got != tc.want) {
			t.Fatalf("parseXSDuration(%q) = %s, %v", tc.in, got, ok)
		}
	}
}

type recordedPull struct {
	timeout string
	limit   int
}

func newPullSubscription(t *testing.T, endpoint string) *Subscription {
	t.Helper()
	s, err := NewSubscription(&soap.Transport{}, SubscriptionConfig{Endpoint: endpoint})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func readPullBody(t *testing.T, r *http.Request) string {
	t.Helper()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Errorf("read body: %v", err)
		return ""
	}
	return string(body)
}

func soapActionOf(r *http.Request) string {
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return ""
	}
	return params["action"]
}

func pullParams(t *testing.T, body string) (string, int) {
	t.Helper()
	timeout := xmlLocalText(body, "Timeout")
	limitText := xmlLocalText(body, "MessageLimit")
	limit, err := strconv.Atoi(limitText)
	if timeout == "" || err != nil {
		t.Errorf("pull body timeout %q limit %q\n%s", timeout, limitText, body)
		return timeout, 0
	}
	return timeout, limit
}

func xmlLocalText(doc, local string) string {
	dec := xml.NewDecoder(strings.NewReader(doc))
	var want bool
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		switch t := tok.(type) {
		case xml.StartElement:
			want = t.Name.Local == local
		case xml.EndElement:
			want = false
		case xml.CharData:
			if want {
				text := strings.TrimSpace(string(t))
				if text != "" {
					return text
				}
			}
		}
	}
}

func writePullXML(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func soapEnvelope(body string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>` +
		`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>` +
		body + `</s:Body></s:Envelope>`
}

func createPullPointXML(addr string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(addr))
	return soapEnvelope(
		`<tev:CreatePullPointSubscriptionResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl">` +
			`<tev:SubscriptionReference><wsa:Address xmlns:wsa="http://www.w3.org/2005/08/addressing">` +
			b.String() + `</wsa:Address></tev:SubscriptionReference>` +
			`<wsnt:CurrentTime xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2">2020-06-01T00:00:00Z</wsnt:CurrentTime>` +
			`<wsnt:TerminationTime xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2">2020-06-01T01:00:00Z</wsnt:TerminationTime>` +
			`</tev:CreatePullPointSubscriptionResponse>`)
}

func pullMessagesXML() string {
	return soapEnvelope(
		`<tev:PullMessagesResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl">` +
			`<tev:CurrentTime>2020-06-01T00:00:30Z</tev:CurrentTime>` +
			`<tev:TerminationTime>2020-06-01T01:00:00Z</tev:TerminationTime>` +
			`</tev:PullMessagesResponse>`)
}

func renewXML() string {
	return soapEnvelope(
		`<wsnt:RenewResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2">` +
			`<wsnt:CurrentTime>2020-06-01T00:01:00Z</wsnt:CurrentTime>` +
			`<wsnt:TerminationTime>2020-06-01T01:01:00Z</wsnt:TerminationTime>` +
			`</wsnt:RenewResponse>`)
}

func unsubscribeXML() string {
	return soapEnvelope(`<wsnt:UnsubscribeResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"></wsnt:UnsubscribeResponse>`)
}

func invalidParameterFault(detail string) string {
	detailXML := ""
	if detail != "" {
		detailXML = `<s:Detail>` + detail + `</s:Detail>`
	}
	return soapEnvelope(
		`<s:Fault><s:Code><s:Value>env:Sender</s:Value><s:Subcode>` +
			`<s:Value>ter:InvalidArgVal</s:Value><s:Subcode><s:Value>ter:InvalidParameter</s:Value></s:Subcode>` +
			`</s:Subcode></s:Code><s:Reason><s:Text xml:lang="en">the parameter value is illegal</s:Text></s:Reason>` +
			detailXML + `</s:Fault>`)
}

func pullMessagesFaultXML(maxTimeout string, maxLimit int) string {
	return soapEnvelope(
		`<s:Fault><s:Code><s:Value>env:Receiver</s:Value><s:Subcode>` +
			`<s:Value>ter:Action</s:Value></s:Subcode></s:Code>` +
			`<s:Reason><s:Text xml:lang="en">Timeout or message limit too large</s:Text></s:Reason>` +
			`<s:Detail><tev:PullMessagesFaultResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl">` +
			`<tev:MaxTimeout>` + maxTimeout + `</tev:MaxTimeout>` +
			`<tev:MaxMessageLimit>` + strconv.Itoa(maxLimit) + `</tev:MaxMessageLimit>` +
			`</tev:PullMessagesFaultResponse></s:Detail></s:Fault>`)
}

func notAuthorizedFaultXML() string {
	return soapEnvelope(
		`<s:Fault><s:Code><s:Value>env:Sender</s:Value><s:Subcode>` +
			`<s:Value>ter:NotAuthorized</s:Value></s:Subcode></s:Code>` +
			`<s:Reason><s:Text xml:lang="en">Sender not Authorized</s:Text></s:Reason>` +
			`</s:Fault>`)
}
