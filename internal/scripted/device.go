// Package scripted serves an ONVIF device with no camera.
//
// The server speaks SOAP 1.2 for GetSystemDateAndTime, GetServices,
// GetCapabilities, the Media and Media2 profile and stream operations, and
// pull-point CreatePullPointSubscription, PullMessages, Renew, and
// Unsubscribe. Any other operation is a SOAP Sender fault. The server does
// not discover devices and it does not open a multicast socket.
//
// This package is test support. It is not a public API.
package scripted

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"time"
)

const (
	soapNS   = "http://www.w3.org/2003/05/soap-envelope"
	deviceNS = "http://www.onvif.org/ver10/device/wsdl"
	schemaNS = "http://www.onvif.org/ver10/schema"

	// MediaNamespace is the ONVIF Media service namespace.
	MediaNamespace = "http://www.onvif.org/ver10/media/wsdl"

	// Media2Namespace is the ONVIF Media2 service namespace.
	Media2Namespace = "http://www.onvif.org/ver20/media/wsdl"

	// DevicePath is the path of the Device XAddr.
	DevicePath = "/onvif/device_service"

	// MediaPath is the path of the Media XAddr.
	MediaPath = "/onvif/media"

	// Media2Path is the path of the Media2 XAddr.
	Media2Path = "/onvif/media2"

	// MalformedProfile is the element WithMalformedField inserts into the
	// GetCapabilities response. The root is Profile, so the SOAP decoder
	// accepts these bytes.
	MalformedProfile = `<Profile token="main" fixed="1"><Resolution><Width>wide</Width><Height>1080</Height></Resolution></Profile>`
)

// FixedUTC returns the UTC time every GetSystemDateAndTime response reports.
func FixedUTC() time.Time {
	return time.Date(2020, time.January, 2, 3, 4, 5, 0, time.UTC)
}

// Option configures a test device.
type Option func(*config)

type config struct {
	malformed        bool
	unauthorizedOnce bool
}

// WithMalformedField makes the GetCapabilities response contain one Profile
// element. That element has the boolean attribute fixed="1" and an integer
// Width element whose text is "wide". The bytes are MalformedProfile.
// A caller can pass that element, cut from the response body, to the SOAP
// decoder.
func WithMalformedField() Option {
	return func(c *config) {
		c.malformed = true
	}
}

// WithUnauthorizedOnce makes the first request return HTTP 401.
// Later requests succeed. The server does not check credentials.
// The 401 challenge is HTTP Basic, realm "onvif".
func WithUnauthorizedOnce() Option {
	return func(c *config) {
		c.unauthorizedOnce = true
	}
}

type device struct {
	cfg        config
	challenged atomic.Bool
}

// New starts a loopback ONVIF device and returns it.
// Close the server when the test finishes.
// The default server requires no credentials.
func New(opts ...Option) *httptest.Server {
	d := &device{}
	for _, opt := range opts {
		if opt != nil {
			opt(&d.cfg)
		}
	}
	return httptest.NewServer(d)
}

func (d *device) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if d.cfg.unauthorizedOnce && d.challenged.CompareAndSwap(false, true) {
		w.Header().Set("WWW-Authenticate", `Basic realm="onvif"`)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeFault(w, "The request body could not be read.")
		return
	}
	op, err := operation(body)
	if err != nil {
		writeFault(w, "The request is not a SOAP 1.2 call.")
		return
	}
	base, err := baseURL(r)
	if err != nil {
		writeFault(w, "The request has no host.")
		return
	}

	// Generated clients name the body element with the SOAP action's last
	// segment. Media actions end at the operation. Event actions end in
	// Request, so those elements are CreatePullPointSubscriptionRequest,
	// PullMessagesRequest, RenewRequest, and UnsubscribeRequest.
	switch op.local {
	case "GetSystemDateAndTime":
		writeSOAP(w, systemDateAndTimeResponse(), deviceNS+"/GetSystemDateAndTimeResponse")
	case "GetServices":
		writeSOAP(w, servicesResponse(base), deviceNS+"/GetServicesResponse")
	case "GetCapabilities":
		writeSOAP(w, capabilitiesResponse(base, d.cfg.malformed), deviceNS+"/GetCapabilitiesResponse")
	case "GetProfiles":
		serveProfiles(w, op.space)
	case "GetStreamUri":
		serveStreamURI(w, op.space, body)
	case "CreatePullPointSubscriptionRequest":
		writeSOAP(w, pullPointSubscriptionResponse(base), eventNS+"/EventPortType/CreatePullPointSubscriptionResponse")
	case "PullMessagesRequest":
		writeSOAP(w, pullMessagesResponse(), eventNS+"/PullPointSubscription/PullMessagesResponse")
	case "RenewRequest":
		writeSOAP(w, renewResponse(), subscriptionNS+"/RenewResponse")
	case "UnsubscribeRequest":
		writeSOAP(w, unsubscribeResponse(), subscriptionNS+"/UnsubscribeResponse")
	default:
		writeFault(w, "The operation is not supported.")
	}
}

func baseURL(r *http.Request) (string, error) {
	host := r.Host
	if host == "" {
		host = r.URL.Host
	}
	if host == "" {
		return "", errors.New("scripted: request has no host")
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + host, nil
}

type soapOp struct {
	space string
	local string
}

func operation(body []byte) (soapOp, error) {
	dec := xml.NewDecoder(bytes.NewReader(body))
	// depth is 1 on the Body start element and 2 on its first child.
	depth := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			return soapOp{}, errors.New("scripted: SOAP body has no operation")
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if depth == 0 {
				if t.Name.Local == "Body" && (t.Name.Space == soapNS || t.Name.Space == "") {
					depth = 1
				}
				continue
			}
			depth++
			if depth == 2 {
				if t.Name.Local == "" {
					return soapOp{}, errors.New("scripted: empty operation name")
				}
				return soapOp{space: t.Name.Space, local: t.Name.Local}, nil
			}
		case xml.EndElement:
			if depth > 0 {
				depth--
			}
		}
	}
}

func writeSOAP(w http.ResponseWriter, payload, action string) {
	w.Header().Set("Content-Type", `application/soap+xml; charset=utf-8; action="`+action+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, payload)
}

func writeFault(w http.ResponseWriter, reason string) {
	w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
	// SOAP 1.2 maps an env:Sender fault to HTTP 400.
	w.WriteHeader(http.StatusBadRequest)
	_, _ = io.WriteString(w, faultDocument(reason))
}

func escape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func envelope(body string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>` +
		`<s:Envelope xmlns:s="` + soapNS + `" xmlns:tds="` + deviceNS + `" xmlns:tt="` + schemaNS + `">` +
		`<s:Body>` + body + `</s:Body></s:Envelope>`
}

func faultDocument(reason string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>` +
		`<s:Envelope xmlns:s="` + soapNS + `">` +
		`<s:Body><s:Fault><s:Code><s:Value>s:Sender</s:Value></s:Code>` +
		`<s:Reason><s:Text xml:lang="en">` + escape(reason) + `</s:Text></s:Reason>` +
		`</s:Fault></s:Body></s:Envelope>`
}

func systemDateAndTimeResponse() string {
	when := dateTimeXML(FixedUTC())
	return envelope(
		`<tds:GetSystemDateAndTimeResponse>` +
			`<tds:SystemDateAndTime>` +
			`<tt:DateTimeType>Manual</tt:DateTimeType>` +
			`<tt:DaylightSavings>false</tt:DaylightSavings>` +
			`<tt:TimeZone><tt:TZ>UTC</tt:TZ></tt:TimeZone>` +
			`<tt:UTCDateTime>` + when + `</tt:UTCDateTime>` +
			`<tt:LocalDateTime>` + when + `</tt:LocalDateTime>` +
			`</tds:SystemDateAndTime>` +
			`</tds:GetSystemDateAndTimeResponse>`,
	)
}

func dateTimeXML(t time.Time) string {
	t = t.UTC()
	return `<tt:Time>` +
		`<tt:Hour>` + strconv.Itoa(t.Hour()) + `</tt:Hour>` +
		`<tt:Minute>` + strconv.Itoa(t.Minute()) + `</tt:Minute>` +
		`<tt:Second>` + strconv.Itoa(t.Second()) + `</tt:Second>` +
		`</tt:Time>` +
		`<tt:Date>` +
		`<tt:Year>` + strconv.Itoa(t.Year()) + `</tt:Year>` +
		`<tt:Month>` + strconv.Itoa(int(t.Month())) + `</tt:Month>` +
		`<tt:Day>` + strconv.Itoa(t.Day()) + `</tt:Day>` +
		`</tt:Date>`
}

func servicesResponse(base string) string {
	return envelope(
		`<tds:GetServicesResponse>` +
			serviceXML(MediaNamespace, base+MediaPath, 2, 42) +
			serviceXML(Media2Namespace, base+Media2Path, 2, 60) +
			`</tds:GetServicesResponse>`,
	)
}

func serviceXML(namespace, xaddr string, major, minor int) string {
	return `<tds:Service>` +
		`<tds:Namespace>` + escape(namespace) + `</tds:Namespace>` +
		`<tds:XAddr>` + escape(xaddr) + `</tds:XAddr>` +
		`<tds:Version>` +
		`<tt:Major>` + strconv.Itoa(major) + `</tt:Major>` +
		`<tt:Minor>` + strconv.Itoa(minor) + `</tt:Minor>` +
		`</tds:Version>` +
		`</tds:Service>`
}

func capabilitiesResponse(base string, malformed bool) string {
	extra := ""
	if malformed {
		extra = MalformedProfile
	}
	return envelope(
		`<tds:GetCapabilitiesResponse>` +
			`<tds:Capabilities>` +
			`<tt:Device>` +
			`<tt:XAddr>` + escape(base+DevicePath) + `</tt:XAddr>` +
			`<tt:Network>` +
			`<tt:IPFilter>false</tt:IPFilter>` +
			`<tt:ZeroConfiguration>false</tt:ZeroConfiguration>` +
			`<tt:IPVersion6>false</tt:IPVersion6>` +
			`<tt:DynDNS>false</tt:DynDNS>` +
			`</tt:Network>` +
			`<tt:System>` +
			`<tt:DiscoveryResolve>false</tt:DiscoveryResolve>` +
			`<tt:DiscoveryBye>false</tt:DiscoveryBye>` +
			`<tt:RemoteDiscovery>false</tt:RemoteDiscovery>` +
			`<tt:SystemBackup>false</tt:SystemBackup>` +
			`<tt:SystemLogging>false</tt:SystemLogging>` +
			`<tt:FirmwareUpgrade>false</tt:FirmwareUpgrade>` +
			`<tt:SupportedVersions><tt:Major>2</tt:Major><tt:Minor>0</tt:Minor></tt:SupportedVersions>` +
			`</tt:System>` +
			`<tt:IO>` +
			`<tt:InputConnectors>0</tt:InputConnectors>` +
			`<tt:RelayOutputs>0</tt:RelayOutputs>` +
			`</tt:IO>` +
			`<tt:Security>` +
			`<tt:TLS1.1>false</tt:TLS1.1>` +
			`<tt:TLS1.2>false</tt:TLS1.2>` +
			`<tt:OnboardKeyGeneration>false</tt:OnboardKeyGeneration>` +
			`<tt:AccessPolicyConfig>false</tt:AccessPolicyConfig>` +
			`<tt:X.509Token>false</tt:X.509Token>` +
			`<tt:SAMLToken>false</tt:SAMLToken>` +
			`<tt:KerberosToken>false</tt:KerberosToken>` +
			`<tt:RELToken>false</tt:RELToken>` +
			`</tt:Security>` +
			`</tt:Device>` +
			`</tds:Capabilities>` +
			extra +
			`</tds:GetCapabilitiesResponse>`,
	)
}
