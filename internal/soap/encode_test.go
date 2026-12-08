package soap_test

import (
	"context"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/deepch/onvif/internal/soap"
	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/device"
	"github.com/deepch/onvif/svc/event"
)

func TestEncodeWSDLInputElements(t *testing.T) {
	const (
		eventsNS = "http://www.onvif.org/ver10/events/wsdl"
		deviceNS = "http://www.onvif.org/ver10/device/wsdl"
		wsnNS    = "http://docs.oasis-open.org/wsn/b-2"
	)
	tests := []struct {
		name    string
		action  string
		request any
		element string
		space   string
		child   string
	}{
		{
			name:   "CreatePullPointSubscription",
			action: event.ActionCreatePullPointSubscription,
			request: event.CreatePullPointSubscriptionRequest{
				InitialTerminationTime: "PT1H",
			},
			element: "CreatePullPointSubscription",
			space:   eventsNS,
			child:   "<u:InitialTerminationTime>PT1H</u:InitialTerminationTime>",
		},
		{
			name:   "PullMessages",
			action: event.ActionPullMessages,
			request: event.PullMessagesRequest{
				Timeout:      "PT60S",
				MessageLimit: 10,
			},
			element: "PullMessages",
			space:   eventsNS,
			child:   "<u:Timeout>PT60S</u:Timeout>",
		},
		{
			name:    "Renew",
			action:  event.ActionRenew,
			request: schema.WsntRenew{TerminationTime: "PT1H"},
			element: "Renew",
			space:   wsnNS,
			child:   "<u:TerminationTime>PT1H</u:TerminationTime>",
		},
		{
			name:    "Unsubscribe",
			action:  event.ActionUnsubscribe,
			request: schema.WsntUnsubscribe{},
			element: "Unsubscribe",
			space:   wsnNS,
		},
		{
			name:    "GetDeviceInformation",
			action:  device.ActionGetDeviceInformation,
			request: device.GetDeviceInformationRequest{},
			element: "GetDeviceInformation",
			space:   deviceNS,
		},
		{
			name:    "GetPkcs10Request",
			action:  device.ActionGetPkcs10Request,
			request: device.GetPkcs10RequestRequest{CertificateID: "cert-1"},
			element: "GetPkcs10Request",
			space:   deviceNS,
			child:   "<u:CertificateID>cert-1</u:CertificateID>",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotBody, gotType string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotType = r.Header.Get("Content-Type")
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read body: %v", err)
				}
				gotBody = string(body)
				w.Header().Set("Content-Type", "application/soap+xml")
				_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`+
					`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope">`+
					`<s:Body><Reply/></s:Body></s:Envelope>`)
			}))
			defer srv.Close()

			var box struct{ soap.Issues }
			err := new(soap.Transport).Call(context.Background(), srv.URL, tt.action, tt.request, &box)
			if err != nil {
				t.Fatal(err)
			}
			mediaType, params, err := mime.ParseMediaType(gotType)
			if err != nil {
				t.Fatal(err)
			}
			if mediaType != "application/soap+xml" || params["action"] != tt.action {
				t.Fatalf("Content-Type = %s", gotType)
			}
			if !strings.Contains(gotBody, `xmlns:u="`+tt.space+`"`) || !strings.Contains(gotBody, `<u:`+tt.element+`>`) {
				t.Fatalf("body = %s", gotBody)
			}
			if tt.child != "" && !strings.Contains(gotBody, tt.child) {
				t.Fatalf("body = %s", gotBody)
			}
			if strings.Contains(gotBody, tt.element+"Request") {
				t.Fatalf("body used the message name:\n%s", gotBody)
			}
			if tt.space == wsnNS && strings.Contains(gotBody, "bw-2") {
				t.Fatalf("body used the binding namespace:\n%s", gotBody)
			}
			if strings.Contains(gotBody, "EventPortType") || strings.Contains(gotBody, "PullPointSubscription/") {
				t.Fatalf("body used the action namespace:\n%s", gotBody)
			}
		})
	}
}
