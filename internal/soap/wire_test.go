package soap_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/deepch/onvif/internal/soap"
	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/event"
)

func serve(t *testing.T, status int, contentType, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

const env12 = `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:ter="http://www.onvif.org/ver10/error">`

func TestActionNotSupportedFault(t *testing.T) {
	srv := serve(t, http.StatusBadRequest, "application/soap+xml", env12+`<s:Body><s:Fault>`+
		`<s:Code><s:Value>s:Receiver</s:Value><s:Subcode><s:Value>ter:ActionNotSupported</s:Value></s:Subcode></s:Code>`+
		`<s:Reason><s:Text xml:lang="en">Optional Action Not Implemented</s:Text></s:Reason>`+
		`</s:Fault></s:Body></s:Envelope>`)
	var got sampleResponse
	err := new(soap.Transport).Call(context.Background(), testOp(srv.URL, sampleAction), sampleRequest{}, &got)
	if !errors.Is(err, soap.ErrActionNotSupported) {
		t.Fatalf("error = %v, want ActionNotSupported", err)
	}
	if errors.Is(err, soap.ErrNotAuthorized) {
		t.Fatal("ActionNotSupported matched NotAuthorized")
	}
	var fault *soap.FaultError
	if !errors.As(err, &fault) || fault.Reason != "Optional Action Not Implemented" || fault.Status != http.StatusBadRequest {
		t.Fatalf("fault = %+v", fault)
	}
}

func TestNotAuthorizedFault(t *testing.T) {
	srv := serve(t, http.StatusBadRequest, "application/soap+xml", env12+`<s:Body><s:Fault>`+
		`<s:Code><s:Value>s:Sender</s:Value><s:Subcode><s:Value>ter:NotAuthorized</s:Value></s:Subcode></s:Code>`+
		`<s:Reason><s:Text xml:lang="en">Sender not Authorized</s:Text></s:Reason>`+
		`</s:Fault></s:Body></s:Envelope>`)
	var got sampleResponse
	err := new(soap.Transport).Call(context.Background(), testOp(srv.URL, sampleAction), sampleRequest{}, &got)
	if !errors.Is(err, soap.ErrNotAuthorized) || errors.Is(err, soap.ErrActionNotSupported) {
		t.Fatalf("error = %v", err)
	}
}

func TestSOAP11Fault(t *testing.T) {
	srv := serve(t, http.StatusInternalServerError, "text/xml", `<SOAP-ENV:Envelope xmlns:SOAP-ENV="http://schemas.xmlsoap.org/soap/envelope/">`+
		`<SOAP-ENV:Body><SOAP-ENV:Fault><faultcode>ter:ActionNotSupported</faultcode>`+
		`<faultstring>not here</faultstring><detail><Info>x</Info></detail>`+
		`</SOAP-ENV:Fault></SOAP-ENV:Body></SOAP-ENV:Envelope>`)
	var got sampleResponse
	err := new(soap.Transport).Call(context.Background(), testOp(srv.URL, sampleAction), sampleRequest{}, &got)
	var fault *soap.FaultError
	if !errors.As(err, &fault) {
		t.Fatalf("error = %v, want a fault", err)
	}
	if fault.Code != "ter:ActionNotSupported" || fault.Reason != "not here" || fault.Detail != "<Info>x</Info>" {
		t.Fatalf("fault = %+v", fault)
	}
	if !errors.Is(err, soap.ErrActionNotSupported) {
		t.Fatal("SOAP 1.1 ActionNotSupported did not match")
	}
}

func TestStatus401MatchesNotAuthorized(t *testing.T) {
	srv := serve(t, http.StatusUnauthorized, "text/html", "no")
	var got sampleResponse
	err := new(soap.Transport).Call(context.Background(), testOp(srv.URL, sampleAction), sampleRequest{}, &got)
	if !errors.Is(err, soap.ErrNotAuthorized) {
		t.Fatalf("error = %v", err)
	}
}

func TestLatin1BodyDecodes(t *testing.T) {
	body := "<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?>" + env12 +
		"<s:Body><Reply><Name>Caf\xe9</Name><Value>true</Value></Reply></s:Body></s:Envelope>"
	srv := serve(t, http.StatusOK, "application/soap+xml; charset=ISO-8859-1", body)
	var got struct {
		soap.Issues
		Name  string `soap:"Name,xs:string"`
		Value bool   `soap:"Value,xs:boolean"`
	}
	err := new(soap.Transport).Call(context.Background(), testOp(srv.URL, sampleAction), sampleRequest{}, &got)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Café" || !got.Value {
		t.Fatalf("got %+v", got)
	}
}

func TestInvalidUTF8KeepsTheRest(t *testing.T) {
	body := env12 + "<s:Body><Reply><Name>bad\xff\xfe</Name><Value>true</Value></Reply></s:Body></s:Envelope>"
	srv := serve(t, http.StatusOK, "application/soap+xml; charset=utf-8", body)
	var got struct {
		soap.Issues
		Name  string `soap:"Name,xs:string"`
		Value bool   `soap:"Value,xs:boolean"`
	}
	err := new(soap.Transport).Call(context.Background(), testOp(srv.URL, sampleAction), sampleRequest{}, &got)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Value || !strings.HasPrefix(got.Name, "bad") {
		t.Fatalf("got %+v", got)
	}
}

func TestUnknownCharsetDoesNotFail(t *testing.T) {
	body := `<?xml version="1.0" encoding="GB2312"?>` + env12 + `<s:Body><Reply><Value>true</Value></Reply></s:Body></s:Envelope>`
	srv := serve(t, http.StatusOK, "application/soap+xml; charset=gb2312", body)
	var got sampleResponse
	if err := new(soap.Transport).Call(context.Background(), testOp(srv.URL, sampleAction), sampleRequest{}, &got); err != nil {
		t.Fatal(err)
	}
	if !got.Value {
		t.Fatal("Value lost")
	}
}

func TestExtraBodyFails(t *testing.T) {
	body := env12 + `<s:Body><Reply><Value>true</Value></Reply></s:Body><s:Body><Reply><Value>false</Value></Reply></s:Body></s:Envelope>`
	srv := serve(t, http.StatusOK, "application/soap+xml", body)
	var got sampleResponse
	err := new(soap.Transport).Call(context.Background(), testOp(srv.URL, sampleAction), sampleRequest{}, &got)
	if err == nil || !strings.Contains(err.Error(), "more than one SOAP body") {
		t.Fatalf("error = %v", err)
	}
}

func TestBodyInsideHeaderIsNotTheBody(t *testing.T) {
	body := env12 + `<s:Header><x:Info xmlns:x="urn:x"><Body>no</Body></x:Info></s:Header><s:Body><Reply><Value>true</Value></Reply></s:Body></s:Envelope>`
	srv := serve(t, http.StatusOK, "application/soap+xml", body)
	var got sampleResponse
	if err := new(soap.Transport).Call(context.Background(), testOp(srv.URL, sampleAction), sampleRequest{}, &got); err != nil {
		t.Fatal(err)
	}
	if !got.Value {
		t.Fatal("Value lost")
	}
}

func TestSimpleContentAndChildNamedValue(t *testing.T) {
	type item struct {
		soap.Issues
		Text  string `soap:",chardata,xs:string"`
		Value string `soap:"Value,xs:string"`
	}
	var got item
	if err := soap.Decode([]byte(`<Item>text<Value>child</Value></Item>`), &got); err != nil {
		t.Fatal(err)
	}
	if got.Text != "text" || got.Value != "child" {
		t.Fatalf("got %+v", got)
	}
}

func TestEventMessageKeepsData(t *testing.T) {
	body := `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" xmlns:tev="http://www.onvif.org/ver10/events/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema" xmlns:tns1="http://www.onvif.org/ver10/topics">` +
		`<s:Body><tev:PullMessagesResponse><tev:CurrentTime>2026-01-02T03:04:05Z</tev:CurrentTime><tev:TerminationTime>2026-01-02T04:04:05Z</tev:TerminationTime>` +
		`<wsnt:NotificationMessage><wsnt:Topic Dialect="http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet">tns1:VideoSource/MotionAlarm</wsnt:Topic>` +
		`<wsnt:Message><tt:Message UtcTime="2026-01-02T03:04:05Z" PropertyOperation="Changed">` +
		`<tt:Source><tt:SimpleItem Name="Source" Value="vs1"/></tt:Source>` +
		`<tt:Data><tt:SimpleItem Name="State" Value="true"/></tt:Data>` +
		`</tt:Message></wsnt:Message></wsnt:NotificationMessage></tev:PullMessagesResponse></s:Body></s:Envelope>`
	srv := serve(t, http.StatusOK, "application/soap+xml", body)
	resp, err := event.PullMessages(context.Background(), soap.At(new(soap.Transport), srv.URL), event.PullMessagesRequest{Timeout: "PT1S", MessageLimit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.NotificationMessage) != 1 {
		t.Fatalf("messages = %d", len(resp.NotificationMessage))
	}
	raw := resp.NotificationMessage[0].Message.Any
	for _, want := range []string{`UtcTime="2026-01-02T03:04:05Z"`, `PropertyOperation="Changed"`, `Name="Source" Value="vs1"`, `Name="State" Value="true"`, `xmlns:tt="http://www.onvif.org/ver10/schema"`} {
		if !strings.Contains(raw.XML, want) {
			t.Fatalf("message lost %s:\n%s", want, raw.XML)
		}
	}
	var msg struct {
		soap.Issues
		Data    *schema.ItemList `soap:"Data"`
		UtcTime string           `soap:"UtcTime,attr,xs:string"`
	}
	if err := raw.Decode(&msg); err != nil {
		t.Fatal(err)
	}
	if msg.Data == nil || len(msg.Data.SimpleItem) != 1 || msg.Data.SimpleItem[0].Value != "true" || msg.UtcTime == "" {
		t.Fatalf("decoded %+v", msg)
	}
}

func TestParseEndpointKeepsEscapes(t *testing.T) {
	tests := []struct{ in, want string }{
		{"http://cam/onvif/subscription?Idx=1%2F2", "/onvif/subscription?Idx=1%2F2"},
		{"http://cam/pull/a%2Fb", "/pull/a%2Fb"},
		{"http://cam/PullSubManager_2026-12-08%14:43:55_4", "/PullSubManager_2026-12-08%2514:43:55_4"},
		{"http://cam/pull/100%", "/pull/100%25"},
		{"http://cam/pull/plain", "/pull/plain"},
	}
	for _, tt := range tests {
		u, err := soap.ParseEndpoint(tt.in)
		if err != nil {
			t.Fatalf("%s: %v", tt.in, err)
		}
		if got := u.RequestURI(); got != tt.want {
			t.Errorf("%s: RequestURI = %s, want %s", tt.in, got, tt.want)
		}
	}
}

func TestPullPointEscapeOnTheWire(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.RequestURI
		_, _ = w.Write([]byte(env12 + `<s:Body><Reply/></s:Body></s:Envelope>`))
	}))
	defer srv.Close()
	var resp sampleResponse
	if err := new(soap.Transport).Call(context.Background(), testOp(srv.URL+"/events/sub%2F7", sampleAction), sampleRequest{}, &resp); err != nil {
		t.Fatal(err)
	}
	if got != "/events/sub%2F7" {
		t.Fatalf("request URI = %s", got)
	}
}
