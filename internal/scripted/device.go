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

// Camera configures an in-memory camera for the virtual package.
type Camera struct {
	Model, StreamURI string
	Authorize        func(*http.Request) bool
}

// Handler returns a standalone handler without opening a socket.
func Handler(c Camera) http.Handler { return &device{camera: &c} }

type device struct {
	camera     *Camera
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
	if d.camera != nil && d.camera.Authorize != nil && !d.camera.Authorize(r) {
		w.Header().Set("WWW-Authenticate", `Basic realm="onvif"`)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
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
	if d.camera != nil && !validEnvelope(body) {
		writeFault(w, "Invalid SOAP envelope")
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

	// The body element is the WSDL input element. Media actions end at
	// the operation. Event actions are CreatePullPointSubscription and
	// PullMessages. Renew and Unsubscribe are the WS-BaseNotification
	// elements of those names.
	if d.camera != nil {
		allowed := map[string]string{"GetDeviceInformation": deviceNS, "GetSystemDateAndTime": deviceNS, "GetServices": deviceNS, "GetCapabilities": deviceNS, "CreatePullPointSubscription": eventNS, "PullMessages": eventNS, "Renew": wsntNS, "Unsubscribe": wsntNS}
		if op.local == "GetProfiles" || op.local == "GetStreamUri" {
			if op.space != MediaNamespace && op.space != Media2Namespace {
				writeFault(w, "Unknown service")
				return
			}
		} else if op.space == "" || allowed[op.local] != op.space {
			writeFault(w, "Unknown operation")
			return
		}
		if op.local == "GetDeviceInformation" {
			writeSOAP(w, envelope(`<tds:GetDeviceInformationResponse><tds:Manufacturer>Virtual</tds:Manufacturer><tds:Model>`+escape(d.camera.Model)+`</tds:Model><tds:FirmwareVersion>1</tds:FirmwareVersion><tds:SerialNumber>fixture</tds:SerialNumber><tds:HardwareId>virtual</tds:HardwareId></tds:GetDeviceInformationResponse>`), deviceNS+"/GetDeviceInformationResponse")
			return
		}
	}
	switch op.local {
	case "GetSystemDateAndTime":
		when := FixedUTC()
		if d.camera != nil {
			when = time.Now().UTC()
		}
		writeSOAP(w, systemDateAndTimeResponse(when), deviceNS+"/GetSystemDateAndTimeResponse")
	case "GetServices":
		writeSOAP(w, servicesResponse(base, d.camera != nil), deviceNS+"/GetServicesResponse")
	case "GetCapabilities":
		writeSOAP(w, capabilitiesResponse(base, d.cfg.malformed), deviceNS+"/GetCapabilitiesResponse")
	case "GetProfiles":
		serveProfiles(w, op.space)
	case "GetStreamUri":
		uri := ""
		if d.camera != nil {
			uri = d.camera.StreamURI
		}
		serveStreamURI(w, op.space, body, uri)
	case "CreatePullPointSubscription":
		writeSOAP(w, pullPointSubscriptionResponse(base), eventNS+"/EventPortType/CreatePullPointSubscriptionResponse")
	case "PullMessages":
		writeSOAP(w, pullMessagesResponse(), eventNS+"/PullPointSubscription/PullMessagesResponse")
	case "Renew":
		writeSOAP(w, renewResponse(), subscriptionNS+"/RenewResponse")
	case "Unsubscribe":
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

func systemDateAndTimeResponse(now time.Time) string {
	when := dateTimeXML(now)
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

func servicesResponse(base string, events bool) string {
	extra := ""
	if events {
		extra = serviceXML(eventNS, base+"/onvif/events", 2, 6)
	}
	return envelope(
		`<tds:GetServicesResponse>` +
			serviceXML(MediaNamespace, base+MediaPath, 2, 42) +
			serviceXML(Media2Namespace, base+Media2Path, 2, 60) + extra +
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

func validEnvelope(b []byte) bool {
	d := xml.NewDecoder(bytes.NewReader(b))
	depth, roots, bodies, ops := 0, 0, 0, 0
	inBody := false
	for {
		tok, e := d.Token()
		if e == io.EOF {
			return depth == 0 && roots == 1 && bodies == 1 && ops == 1
		}
		if e != nil {
			return false
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch depth {
			case 1:
				roots++
				if t.Name != (xml.Name{Space: soapNS, Local: "Envelope"}) {
					return false
				}
			case 2:
				inBody = t.Name == (xml.Name{Space: soapNS, Local: "Body"})
				if inBody {
					bodies++
				} else if t.Name != (xml.Name{Space: soapNS, Local: "Header"}) {
					return false
				}
			case 3:
				if inBody {
					ops++
				}
			}
			if depth > 64 || depth > 2 && t.Name.Local == "Body" {
				return false
			}
		case xml.EndElement:
			depth--
		case xml.Directive:
			return false
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(t)) != 0 {
				return false
			}
		}
	}
}
