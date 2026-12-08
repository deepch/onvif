package soap_test

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/deepch/onvif/internal/soap"
	"github.com/deepch/onvif/schema"
)

const sampleAction = "http://www.onvif.org/ver10/device/wsdl/GetServices"

type sampleRequest struct {
	Include bool                `soap:"IncludeCapability,xs:boolean"`
	Version schema.OnvifVersion `soap:"Version"`
	Label   string              `soap:"Label,xs:string"`
}

type sampleResponse struct {
	soap.Issues
	Value bool `soap:"Value,xs:boolean"`
}

func TestCallPostsSOAP12(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s", r.Method)
		}
		if r.Header.Get("Authorization") != "" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil {
			t.Errorf("Content-Type: %v", err)
		}
		if mediaType != "application/soap+xml" {
			t.Errorf("media type = %s", mediaType)
		}
		if params["action"] != sampleAction {
			t.Errorf("action = %q", params["action"])
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		gotBody = string(body)
		w.Header().Set("Content-Type", "application/soap+xml")
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`+
			`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope">`+
			`<s:Body><GetServicesResponse><Value>true</Value></GetServicesResponse></s:Body>`+
			`</s:Envelope>`)
	}))
	defer srv.Close()

	var resolved string
	tr := &soap.Transport{Resolve: func(action string) (string, error) {
		resolved = action
		return srv.URL, nil
	}}
	var got sampleResponse
	err := tr.Call(context.Background(), "", sampleAction, sampleRequest{
		Include: true,
		Version: schema.OnvifVersion{Major: 21, Minor: 6},
	}, &got)
	if err != nil {
		t.Fatal(err)
	}
	if resolved != sampleAction {
		t.Fatalf("resolved action = %q", resolved)
	}
	if !got.Value {
		t.Fatal("Value = false")
	}
	if len(got.DecodeIssues()) != 0 {
		t.Fatalf("issues = %+v", got.DecodeIssues())
	}
	for _, want := range []string{
		`xmlns:s="http://www.w3.org/2003/05/soap-envelope"`,
		`xmlns:u="http://www.onvif.org/ver10/device/wsdl"`,
		`<s:Body>`,
		`<u:GetServices>`,
		`<u:IncludeCapability>true</u:IncludeCapability>`,
		`<u:Version>`,
		`<tt:Major>21</tt:Major>`,
		`<tt:Minor>6</tt:Minor>`,
	} {
		if !strings.Contains(gotBody, want) {
			t.Errorf("body missing %s\n%s", want, gotBody)
		}
	}
	if strings.Contains(gotBody, "Header") {
		t.Fatalf("envelope contains a SOAP header:\n%s", gotBody)
	}
	if strings.Contains(gotBody, "<u:Label>") {
		t.Fatalf("empty string was encoded:\n%s", gotBody)
	}
}

func TestCallMalformedFieldDoesNotFail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope">`+
			`<s:Body><Reply><Value>NotAuthorized</Value></Reply></s:Body></s:Envelope>`)
	}))
	defer srv.Close()

	var got sampleResponse
	err := new(soap.Transport).Call(context.Background(), srv.URL, sampleAction, sampleRequest{}, &got)
	if err != nil {
		t.Fatal(err)
	}
	if got.Value {
		t.Fatal("Value decoded from a non-boolean")
	}
	issues := got.DecodeIssues()
	if len(issues) != 1 || issues[0].Raw != "NotAuthorized" {
		t.Fatalf("issues = %+v", issues)
	}
}

func TestCallHTTP400(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "nope")
	}))
	defer srv.Close()

	var got sampleResponse
	got.Value = true
	err := new(soap.Transport).Call(context.Background(), srv.URL, sampleAction, sampleRequest{}, &got)
	var status *soap.StatusError
	if !errors.As(err, &status) || status.StatusCode != http.StatusBadRequest {
		t.Fatalf("error = %v", err)
	}
	if !got.Value {
		t.Fatal("failed call cleared the destination")
	}
}

func TestCallFault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `<?xml version="1.0"?>`+
			`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>`+
			`<s:Fault><s:Code><s:Value>s:Sender</s:Value><s:Subcode>`+
			`<s:Value>ter:NotAuthorized</s:Value><s:Subcode><s:Value>ter:FailedAuthentication</s:Value></s:Subcode>`+
			`</s:Subcode></s:Code><s:Reason><s:Text xml:lang="en">Sender not Authorized</s:Text></s:Reason></s:Fault>`+
			`</s:Body></s:Envelope>`)
	}))
	defer srv.Close()

	var got sampleResponse
	err := new(soap.Transport).Call(context.Background(), srv.URL, sampleAction, sampleRequest{}, &got)
	var fault *soap.FaultError
	if !errors.As(err, &fault) {
		t.Fatalf("error = %v", err)
	}
	if fault.Status != http.StatusInternalServerError || !fault.NotAuthorized() {
		t.Fatalf("fault = %+v", fault)
	}
	if len(fault.Subcodes) != 2 || fault.Reason != "Sender not Authorized" {
		t.Fatalf("fault = %+v", fault)
	}
	if fault.Detail != "" {
		t.Fatalf("detail = %q", fault.Detail)
	}
}

func TestCallFaultDetail(t *testing.T) {
	const detail = `<tev:PullMessagesFaultResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl">` +
		`<tev:MaxTimeout>PT10S</tev:MaxTimeout>` +
		`<tev:MaxMessageLimit>4</tev:MaxMessageLimit>` +
		`</tev:PullMessagesFaultResponse>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `<?xml version="1.0"?>`+
			`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>`+
			`<s:Fault><s:Code><s:Value>env:Sender</s:Value><s:Subcode>`+
			`<s:Value>ter:InvalidArgVal</s:Value><s:Subcode><s:Value>ter:InvalidParameter</s:Value></s:Subcode>`+
			`</s:Subcode></s:Code><s:Reason><s:Text xml:lang="en">the parameter value is illegal</s:Text></s:Reason>`+
			`<s:Detail>`+detail+`</s:Detail>`+
			`</s:Fault></s:Body></s:Envelope>`)
	}))
	defer srv.Close()

	var got sampleResponse
	err := new(soap.Transport).Call(context.Background(), srv.URL, sampleAction, sampleRequest{}, &got)
	var fault *soap.FaultError
	if !errors.As(err, &fault) {
		t.Fatalf("error = %v", err)
	}
	if fault.Status != http.StatusInternalServerError || fault.Reason != "the parameter value is illegal" {
		t.Fatalf("fault = %+v", fault)
	}
	if !strings.Contains(fault.Detail, "MaxTimeout") || !strings.Contains(fault.Detail, "PT10S") || !strings.Contains(fault.Detail, "MaxMessageLimit") {
		t.Fatalf("detail = %q", fault.Detail)
	}
}

func TestCallUnauthorizedStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	var got sampleResponse
	err := new(soap.Transport).Call(context.Background(), srv.URL, sampleAction, sampleRequest{}, &got)
	var status *soap.StatusError
	if !errors.As(err, &status) || status.StatusCode != http.StatusUnauthorized {
		t.Fatalf("error = %v", err)
	}
}

func TestCallOversizedBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "<s:Envelope><s:Body><Reply>")
		_, _ = w.Write(make([]byte, soap.MaxDocumentBytes))
		_, _ = io.WriteString(w, "</Reply></s:Body></s:Envelope>")
	}))
	defer srv.Close()

	var got sampleResponse
	err := new(soap.Transport).Call(context.Background(), srv.URL, sampleAction, sampleRequest{}, &got)
	if !errors.Is(err, soap.ErrDocumentTooLarge) {
		t.Fatalf("error = %v", err)
	}
}

func TestSplitAction(t *testing.T) {
	ns, op, err := soap.SplitAction(sampleAction)
	if err != nil {
		t.Fatal(err)
	}
	if ns != "http://www.onvif.org/ver10/device/wsdl" || op != "GetServices" {
		t.Fatalf("ns=%s op=%s", ns, op)
	}
	if _, _, err := soap.SplitAction("GetServices"); err == nil {
		t.Fatal("bare name accepted")
	}
}

func TestCallPassesResponseBody(t *testing.T) {
	const reply = `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope">` +
		`<s:Body><GetServicesResponse><Value>true</Value></GetServicesResponse></s:Body></s:Envelope>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/soap+xml")
		_, _ = io.WriteString(w, reply)
	}))
	defer srv.Close()
	var got string
	ctx := soap.WithResponseBody(context.Background(), func(b []byte) { got = string(b) })
	var resp sampleResponse
	if err := (&soap.Transport{}).Call(ctx, srv.URL, sampleAction, &sampleRequest{}, &resp); err != nil {
		t.Fatal(err)
	}
	if got != reply || !resp.Value {
		t.Fatalf("body = %q, value = %v", got, resp.Value)
	}
}
