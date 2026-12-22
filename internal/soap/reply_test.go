package soap_test

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"math"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/deepch/onvif/internal/soap"
)

// outputOp is testOp with the WSDL output element of GetServices.
func outputOp(endpoint string) soap.Operation {
	op := testOp(endpoint, sampleAction)
	op.Output = xml.Name{Space: "http://www.onvif.org/ver10/device/wsdl", Local: "GetServicesResponse"}
	return op
}

func TestCallChecksTheReplyElement(t *testing.T) {
	const tds = `xmlns:tds="http://www.onvif.org/ver10/device/wsdl"`
	tests := []struct {
		name   string
		status int
		body   string
		skip   bool
		noOut  bool
		check  func(t *testing.T, got sampleResponse, err error)
	}{
		{"expected", 200, `<tds:GetServicesResponse ` + tds + `><tds:Value>true</tds:Value></tds:GetServicesResponse>`, false, false,
			func(t *testing.T, got sampleResponse, err error) {
				if err != nil || !got.Value {
					t.Fatalf("got %+v, err %v", got, err)
				}
			}},
		{"other namespace", 200, `<x:GetServicesResponse xmlns:x="urn:x"><x:Value>true</x:Value></x:GetServicesResponse>`, false, false,
			func(t *testing.T, got sampleResponse, err error) {
				if err != nil || !got.Value {
					t.Fatalf("got %+v, err %v", got, err)
				}
			}},
		{"operation name plus Response", 200, `<GetServicesResponse/>`, false, false,
			func(t *testing.T, _ sampleResponse, err error) {
				if err != nil {
					t.Fatal(err)
				}
			}},
		{"case differs", 200, `<getServicesResponse/>`, false, false,
			func(t *testing.T, _ sampleResponse, err error) {
				if !errors.Is(err, soap.ErrUnexpectedElement) {
					t.Fatalf("err = %v", err)
				}
			}},
		{"other element", 200, `<tds:GetScopesResponse ` + tds + `><tds:Value>true</tds:Value></tds:GetScopesResponse>`, false, false,
			func(t *testing.T, got sampleResponse, err error) {
				var ue *soap.UnexpectedElementError
				if !errors.As(err, &ue) || ue.Got.Local != "GetScopesResponse" || ue.Operation != "GetServices" {
					t.Fatalf("err = %v", err)
				}
				if got.Value {
					t.Fatal("destination was written")
				}
			}},
		{"other element, check skipped", 200, `<Other><Value>true</Value></Other>`, true, false,
			func(t *testing.T, got sampleResponse, err error) {
				if err != nil || !got.Value {
					t.Fatalf("got %+v, err %v", got, err)
				}
			}},
		{"other element, no Output", 200, `<Other><Value>true</Value></Other>`, false, true,
			func(t *testing.T, got sampleResponse, err error) {
				if err != nil || !got.Value {
					t.Fatalf("got %+v, err %v", got, err)
				}
			}},
		{"fault wins", 400, `<s:Fault><s:Code><s:Value>s:Sender</s:Value></s:Code><s:Reason><s:Text>bad</s:Text></s:Reason></s:Fault>`, false, false,
			func(t *testing.T, _ sampleResponse, err error) {
				var f *soap.FaultError
				if !errors.As(err, &f) || errors.Is(err, soap.ErrUnexpectedElement) {
					t.Fatalf("err = %v", err)
				}
			}},
		{"status wins", 502, `<Other/>`, false, false,
			func(t *testing.T, _ sampleResponse, err error) {
				var se *soap.StatusError
				if !errors.As(err, &se) || se.StatusCode != 502 {
					t.Fatalf("err = %v", err)
				}
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := serve(t, tt.status, "application/soap+xml", env12+`<s:Body>`+tt.body+`</s:Body></s:Envelope>`)
			op := outputOp(srv.URL)
			if tt.noOut {
				op.Output = xml.Name{}
			}
			var got sampleResponse
			err := (&soap.Transport{SkipElementCheck: tt.skip}).Call(context.Background(), op, sampleRequest{}, &got)
			tt.check(t, got, err)
		})
	}
}

func TestUnexpectedElementError(t *testing.T) {
	var nilErr *soap.UnexpectedElementError
	if nilErr.Error() == "" {
		t.Fatal("empty message")
	}
	err := error(&soap.UnexpectedElementError{Operation: "Op", Expected: xml.Name{Local: "OpResponse"}, Got: xml.Name{Space: "urn:x", Local: "Other"}})
	if !errors.Is(err, soap.ErrUnexpectedElement) || errors.Is(err, soap.ErrResponseTooLarge) {
		t.Fatal("errors.Is")
	}
	if got := err.Error(); got != "soap: Op: response body element is {urn:x}Other, expected OpResponse" {
		t.Fatalf("message = %q", got)
	}
}

func TestReadLimited(t *testing.T) {
	for _, tt := range []struct {
		name  string
		size  int
		limit int64
		ok    bool
	}{
		{"empty", 0, 10, true},
		{"under", 9, 10, true},
		{"at", 10, 10, true},
		{"over", 11, 10, false},
		{"zero limit uses the default, at it", soap.DefaultMaxResponseBytes, 0, true},
		{"negative limit uses the default, over it", soap.DefaultMaxResponseBytes + 1, -5, false},
		{"no limit", soap.DefaultMaxResponseBytes + 1, math.MaxInt64, true},
		{"one below no limit", 64, math.MaxInt64 - 1, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			data, err := soap.ReadLimited(bytes.NewReader(make([]byte, tt.size)), tt.limit)
			if tt.ok {
				if err != nil || len(data) != tt.size {
					t.Fatalf("len = %d, err = %v", len(data), err)
				}
				return
			}
			if !errors.Is(err, soap.ErrResponseTooLarge) || data != nil {
				t.Fatalf("len = %d, err = %v", len(data), err)
			}
		})
	}
	readErr := errors.New("boom")
	if _, err := soap.ReadLimited(iotest.ErrReader(readErr), 10); !errors.Is(err, readErr) {
		t.Fatalf("err = %v", err)
	}
	if got := soap.ResponseLimit(0); got != soap.DefaultMaxResponseBytes {
		t.Fatalf("ResponseLimit(0) = %d", got)
	}
	if got := soap.ResponseLimit(7); got != 7 {
		t.Fatalf("ResponseLimit(7) = %d", got)
	}
}

func TestCallMaxResponseBytes(t *testing.T) {
	doc := env12 + `<s:Body><GetServicesResponse><Value>true</Value></GetServicesResponse></s:Body></s:Envelope>`
	for _, tt := range []struct {
		name   string
		limit  int64
		status int
		check  func(t *testing.T, err error)
	}{
		{"at the limit", int64(len(doc)), 200, func(t *testing.T, err error) {
			if err != nil {
				t.Fatal(err)
			}
		}},
		{"one byte over", int64(len(doc)) - 1, 200, func(t *testing.T, err error) {
			if !errors.Is(err, soap.ErrResponseTooLarge) {
				t.Fatalf("err = %v", err)
			}
		}},
		{"over with an error status", int64(len(doc)) - 1, http.StatusInternalServerError, func(t *testing.T, err error) {
			var se *soap.StatusError
			if !errors.As(err, &se) || se.StatusCode != 500 {
				t.Fatalf("err = %v", err)
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := serve(t, tt.status, "application/soap+xml", doc)
			var got sampleResponse
			tt.check(t, (&soap.Transport{MaxResponseBytes: tt.limit}).Call(context.Background(), outputOp(srv.URL), sampleRequest{}, &got))
		})
	}
}

func TestWithResponseBodyChains(t *testing.T) {
	srv := serve(t, 200, "application/soap+xml", env12+`<s:Body><Other/></s:Body></s:Envelope>`)
	var calls []string
	ctx := soap.WithResponseBody(context.Background(), func(b []byte) { calls = append(calls, "a:"+string(b[:2])) })
	if soap.WithResponseBody(ctx, nil) != ctx {
		t.Fatal("a nil function changed the context")
	}
	ctx = soap.WithResponseBody(ctx, func([]byte) { calls = append(calls, "b") })
	var got sampleResponse
	err := new(soap.Transport).Call(ctx, outputOp(srv.URL), sampleRequest{}, &got)
	if !errors.Is(err, soap.ErrUnexpectedElement) {
		t.Fatalf("err = %v", err)
	}
	if strings.Join(calls, ",") != "b,a:<s" {
		t.Fatalf("calls = %v", calls)
	}
}
