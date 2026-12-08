package main

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeCam is a scripted ONVIF device on an httptest loopback server. It
// is not a camera and opens no RTSP or UDP socket. Each test sets the
// profiles and the operations that fault.
type fakeCam struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	profiles []fakeProfile
	faults   map[string]string
	calls    map[string]int
	bodies   map[string][]string
	// textOnly answers 401 to any call after the clock read that does
	// not carry a WS-Security PasswordText, so the ladder sends the
	// password in clear on the wire.
	textOnly bool
	// password is what GetUsers returns as a user password.
	password string
	created  int
}

type fakeProfile struct {
	Token   string
	Name    string
	URI     string
	Encoder string
	Source  string
	PTZ     bool
	// encoder fields
	Encoding string
	Width    int
	Height   int
	FPS      int
	Bitrate  int
	Gov      int
}

const (
	soapEnv  = "http://www.w3.org/2003/05/soap-envelope"
	nsDevice = "http://www.onvif.org/ver10/device/wsdl"
	nsSchema = "http://www.onvif.org/ver10/schema"
	nsMedia2 = "http://www.onvif.org/ver20/media/wsdl"
	nsPTZ    = "http://www.onvif.org/ver20/ptz/wsdl"
	nsImg    = "http://www.onvif.org/ver20/imaging/wsdl"
)

func newFakeCam(t *testing.T, profiles ...fakeProfile) *fakeCam {
	t.Helper()
	c := &fakeCam{
		t:        t,
		profiles: profiles,
		faults:   map[string]string{},
		calls:    map[string]int{},
		bodies:   map[string][]string{},
	}
	c.srv = httptest.NewServer(c)
	t.Cleanup(c.srv.Close)
	return c
}

func (c *fakeCam) endpoint() string { return c.srv.URL + "/onvif/device_service" }

func (c *fakeCam) count(op string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls[op]
}

func (c *fakeCam) lastBody(op string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	list := c.bodies[op]
	if len(list) == 0 {
		return ""
	}
	return list[len(list)-1]
}

func (c *fakeCam) fault(op, reason string) {
	c.mu.Lock()
	c.faults[op] = reason
	c.mu.Unlock()
}

func (c *fakeCam) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	op := opName(body)
	c.mu.Lock()
	c.calls[op]++
	c.bodies[op] = append(c.bodies[op], string(body))
	reason, faulted := c.faults[op]
	textOnly := c.textOnly
	c.mu.Unlock()

	if textOnly && op != "GetSystemDateAndTime" && !bytes.Contains(body, []byte("#PasswordText")) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if faulted {
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="`+soapEnv+`" xmlns:ter="http://www.onvif.org/ver10/error"><s:Body><s:Fault><s:Code><s:Value>s:Sender</s:Value><s:Subcode><s:Value>ter:ActionNotSupported</s:Value></s:Subcode></s:Code><s:Reason><s:Text xml:lang="en">`+reason+`</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`)
		return
	}
	payload, ok := c.answer(op, body)
	if !ok {
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `<?xml version="1.0"?><s:Envelope xmlns:s="`+soapEnv+`"><s:Body><s:Fault><s:Code><s:Value>s:Sender</s:Value></s:Code><s:Reason><s:Text xml:lang="en">The operation is not supported.</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`)
		return
	}
	w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
	_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="`+soapEnv+`" xmlns:tds="`+nsDevice+`" xmlns:tt="`+nsSchema+`" xmlns:tr2="`+nsMedia2+`" xmlns:tptz="`+nsPTZ+`" xmlns:timg="`+nsImg+`"><s:Body>`+payload+`</s:Body></s:Envelope>`)
}

func (c *fakeCam) answer(op string, body []byte) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	base := c.srv.URL
	switch op {
	case "GetSystemDateAndTime":
		return `<tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime><tt:DateTimeType>Manual</tt:DateTimeType><tt:DaylightSavings>false</tt:DaylightSavings><tt:UTCDateTime><tt:Time><tt:Hour>1</tt:Hour><tt:Minute>2</tt:Minute><tt:Second>3</tt:Second></tt:Time><tt:Date><tt:Year>2026</tt:Year><tt:Month>1</tt:Month><tt:Day>2</tt:Day></tt:Date></tt:UTCDateTime></tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse>`, true
	case "GetServices":
		svc := func(ns, path string) string {
			return `<tds:Service><tds:Namespace>` + ns + `</tds:Namespace><tds:XAddr>` + base + path + `</tds:XAddr><tds:Version><tt:Major>2</tt:Major><tt:Minor>0</tt:Minor></tds:Version></tds:Service>`
		}
		return `<tds:GetServicesResponse>` + svc(nsDevice, "/onvif/device_service") + svc(nsMedia2, "/onvif/media2") + svc(nsPTZ, "/onvif/ptz") + `</tds:GetServicesResponse>`, true
	case "GetCapabilities":
		return `<tds:GetCapabilitiesResponse><tds:Capabilities><tt:Device><tt:XAddr>` + base + `/onvif/device_service</tt:XAddr></tt:Device></tds:Capabilities></tds:GetCapabilitiesResponse>`, true
	case "GetDeviceInformation":
		return `<tds:GetDeviceInformationResponse><tds:Manufacturer>Acme</tds:Manufacturer><tds:Model>Fake-1</tds:Model><tds:FirmwareVersion>1.2.3</tds:FirmwareVersion><tds:SerialNumber>SN1</tds:SerialNumber><tds:HardwareId>HW1</tds:HardwareId></tds:GetDeviceInformationResponse>`, true
	case "GetUsers":
		return `<tds:GetUsersResponse><tds:User><tt:Username>admin</tt:Username><tt:Password>` + c.password + `</tt:Password><tt:UserLevel>Administrator</tt:UserLevel></tds:User></tds:GetUsersResponse>`, true
	case "GetProfiles":
		var b strings.Builder
		b.WriteString(`<tr2:GetProfilesResponse>`)
		for _, p := range c.profiles {
			fmt.Fprintf(&b, `<tr2:Profiles token="%s" fixed="false"><tr2:Name>%s</tr2:Name><tr2:Configurations>`, p.Token, p.Name)
			if p.Source != "" {
				fmt.Fprintf(&b, `<tr2:VideoSource token="vsc-%s"><tt:Name>vs</tt:Name><tt:UseCount>1</tt:UseCount><tt:SourceToken>%s</tt:SourceToken></tr2:VideoSource>`, p.Token, p.Source)
			}
			if p.Encoder != "" {
				b.WriteString(encoderXML("tr2:VideoEncoder", p))
			}
			if p.PTZ {
				fmt.Fprintf(&b, `<tr2:PTZ token="ptz-%s"><tt:Name>ptz</tt:Name><tt:UseCount>1</tt:UseCount><tt:NodeToken>node1</tt:NodeToken></tr2:PTZ>`, p.Token)
			}
			b.WriteString(`</tr2:Configurations></tr2:Profiles>`)
		}
		b.WriteString(`</tr2:GetProfilesResponse>`)
		return b.String(), true
	case "GetStreamUri":
		token := childText(body, "ProfileToken")
		for _, p := range c.profiles {
			if p.Token == token {
				return `<tr2:GetStreamUriResponse><tr2:Uri>` + p.URI + `</tr2:Uri></tr2:GetStreamUriResponse>`, true
			}
		}
		return "", false
	case "GetVideoEncoderConfigurations":
		token := childText(body, "ConfigurationToken")
		var b strings.Builder
		b.WriteString(`<tr2:GetVideoEncoderConfigurationsResponse>`)
		for _, p := range c.profiles {
			if p.Encoder != "" && (token == "" || token == p.Encoder) {
				b.WriteString(encoderXML("tr2:Configurations", p))
			}
		}
		b.WriteString(`</tr2:GetVideoEncoderConfigurationsResponse>`)
		return b.String(), true
	case "GetVideoEncoderConfigurationOptions":
		return `<tr2:GetVideoEncoderConfigurationOptionsResponse><tr2:Options GovLengthRange="1 300" FrameRatesSupported="30 25 15"><tt:Encoding>H265</tt:Encoding><tt:QualityRange><tt:Min>1</tt:Min><tt:Max>10</tt:Max></tt:QualityRange><tt:ResolutionsAvailable><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:ResolutionsAvailable><tt:ResolutionsAvailable><tt:Width>1280</tt:Width><tt:Height>720</tt:Height></tt:ResolutionsAvailable><tt:BitrateRange><tt:Min>64</tt:Min><tt:Max>8192</tt:Max></tt:BitrateRange></tr2:Options></tr2:GetVideoEncoderConfigurationOptionsResponse>`, true
	case "GetVideoSourceConfigurations", "GetAudioSourceConfigurations", "GetAudioEncoderConfigurations":
		return `<tr2:` + op + `Response></tr2:` + op + `Response>`, true
	case "SetVideoEncoderConfiguration":
		token := attrOf(body, "Configuration", "token")
		for i, p := range c.profiles {
			if p.Encoder == token {
				c.profiles[i].Width, _ = atoi(childText(body, "Width"))
				c.profiles[i].Height, _ = atoi(childText(body, "Height"))
				c.profiles[i].Bitrate, _ = atoi(childText(body, "BitrateLimit"))
				c.profiles[i].Gov, _ = atoi(attrOf(body, "Configuration", "GovLength"))
				return `<tr2:SetVideoEncoderConfigurationResponse/>`, true
			}
		}
		return "", false
	case "CreateProfile":
		c.created++
		token := fmt.Sprintf("new%d", c.created)
		c.profiles = append(c.profiles, fakeProfile{Token: token, Name: childText(body, "Name")})
		return `<tr2:CreateProfileResponse><tr2:Token>` + token + `</tr2:Token></tr2:CreateProfileResponse>`, true
	case "DeleteProfile":
		token := childText(body, "Token")
		kept := c.profiles[:0]
		for _, p := range c.profiles {
			if p.Token != token {
				kept = append(kept, p)
			}
		}
		c.profiles = kept
		return `<tr2:DeleteProfileResponse/>`, true
	case "ContinuousMove":
		return `<tptz:ContinuousMoveResponse/>`, true
	case "Stop":
		return `<tptz:StopResponse/>`, true
	case "GetStatus":
		return `<tptz:GetStatusResponse><tptz:PTZStatus><tt:UtcTime>2026-01-02T01:02:03Z</tt:UtcTime></tptz:PTZStatus></tptz:GetStatusResponse>`, true
	case "GetPresets":
		return `<tptz:GetPresetsResponse><tptz:Preset token="1"><tt:Name>Door</tt:Name></tptz:Preset></tptz:GetPresetsResponse>`, true
	}
	return "", false
}

func encoderXML(element string, p fakeProfile) string {
	return fmt.Sprintf(`<%s token="%s" GovLength="%d"><tt:Name>enc</tt:Name><tt:UseCount>1</tt:UseCount><tt:Encoding>%s</tt:Encoding><tt:Resolution><tt:Width>%d</tt:Width><tt:Height>%d</tt:Height></tt:Resolution><tt:RateControl ConstantBitRate="false"><tt:FrameRateLimit>%d</tt:FrameRateLimit><tt:BitrateLimit>%d</tt:BitrateLimit></tt:RateControl><tt:Quality>5</tt:Quality></%s>`,
		element, p.Encoder, p.Gov, p.Encoding, p.Width, p.Height, p.FPS, p.Bitrate, element)
}

func atoi(s string) (int, error) {
	var n int
	_, err := fmt.Sscanf(strings.TrimSpace(s), "%d", &n)
	return n, err
}

// opName is the local name of the first element inside the SOAP Body.
func opName(body []byte) string {
	dec := xml.NewDecoder(bytes.NewReader(body))
	inBody := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		if se, ok := tok.(xml.StartElement); ok {
			if inBody {
				return se.Name.Local
			}
			if se.Name.Local == "Body" {
				inBody = true
			}
		}
	}
}

func childText(body []byte, local string) string {
	dec := xml.NewDecoder(bytes.NewReader(body))
	inBody := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if se.Name.Local == "Body" {
			inBody = true
			continue
		}
		if inBody && se.Name.Local == local {
			var s string
			_ = dec.DecodeElement(&s, &se)
			return s
		}
	}
}

func attrOf(body []byte, local, attr string) string {
	dec := xml.NewDecoder(bytes.NewReader(body))
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == local {
			for _, a := range se.Attr {
				if a.Name.Local == attr {
					return a.Value
				}
			}
		}
	}
}
