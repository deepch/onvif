package main

import (
	"bytes"
	"crypto/md5"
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
	ignoreEncoder bool
	serial        string
	brightness    int
	t             *testing.T
	srv           *httptest.Server

	mu       sync.Mutex
	profiles []fakeProfile
	faults   map[string]string
	calls    map[string]int
	bodies   map[string][]string
	// loginOnly answers 401 to any call after the clock read that does
	// not carry a WS-Security UsernameToken, so every later call goes
	// through the session's authentication ladder.
	loginOnly bool
	// password is what GetUsers returns as a user password.
	password string
	created  int
	// services is the namespaces GetServices returns. Nil means device,
	// media2, and PTZ.
	services []string
	// paths records the URL path each operation was posted to.
	paths map[string][]string
	pulls int
	// notification, when set, replaces the message of the first pull.
	notification string
	// hold, when set, keeps each PullMessages open until it is closed,
	// like a camera that waits the whole long-poll timeout. held counts
	// the pulls waiting on it.
	hold chan struct{}
	held int
	// snapshot is what GET /snapshot.jpg answers: "jpeg" or "html".
	// It asks for HTTP Digest with the test password first.
	snapshot string
}

// holdPulls makes later PullMessages wait until the test ends.
func (c *fakeCam) holdPulls(t *testing.T) {
	release := make(chan struct{})
	c.mu.Lock()
	c.hold = release
	c.mu.Unlock()
	t.Cleanup(func() { close(release) })
}

func (c *fakeCam) heldPulls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.held
}

type fakeProfile struct {
	OmitConfigurations bool
	Token              string
	Name               string
	URI                string
	Encoder            string
	Source             string
	PTZ                bool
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
	nsEvents = "http://www.onvif.org/ver10/events/wsdl"
	nsIO     = "http://www.onvif.org/ver10/deviceIO/wsdl"
	nsAn     = "http://www.onvif.org/ver20/analytics/wsdl"
	nsMedia  = "http://www.onvif.org/ver10/media/wsdl"
	nsRec    = "http://www.onvif.org/ver10/recording/wsdl"
	nsTev    = "http://www.onvif.org/ver10/events/wsdl"
	nsWsnt   = "http://docs.oasis-open.org/wsn/b-2"
	nsWsa    = "http://www.w3.org/2005/08/addressing"
)

var eventOps = map[string]bool{"CreatePullPointSubscription": true, "PullMessages": true, "Unsubscribe": true, "Renew": true}

// servicePath is where the fake serves each namespace. Every path is
// answered by the same handler, and paths records which one was used.
var servicePath = map[string]string{
	nsDevice: "/onvif/device_service",
	nsMedia2: "/onvif/media2",
	nsPTZ:    "/onvif/ptz",
	nsImg:    "/onvif/imaging",
	nsEvents: "/onvif/events",
	nsIO:     "/onvif/deviceio",
	nsAn:     "/onvif/analytics",
	nsMedia:  "/onvif/media",
}

func newFakeCam(t *testing.T, profiles ...fakeProfile) *fakeCam {
	t.Helper()
	c := &fakeCam{serial: "SN1", brightness: 20,
		t:        t,
		profiles: profiles,
		faults:   map[string]string{},
		calls:    map[string]int{},
		bodies:   map[string][]string{},
		paths:    map[string][]string{},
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

func (c *fakeCam) pathsOf(op string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.paths[op]...)
}

func (c *fakeCam) fault(op, reason string) {
	c.mu.Lock()
	c.faults[op] = reason
	c.mu.Unlock()
}

// fakeJPEG is the start of a JPEG file, enough for content sniffing.
var fakeJPEG = []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0x01, 0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0xff, 0xd9}

func (c *fakeCam) serveSnapshot(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	c.calls["SnapshotGET"]++
	mode := c.snapshot
	c.mu.Unlock()
	if !snapshotDigestOK(r) {
		w.Header().Set("WWW-Authenticate", `Digest realm="cam", qop="auth", nonce="n1", algorithm=MD5`)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if mode == "html" {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<html>not an image</html>")
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	_, _ = w.Write(fakeJPEG)
}

// snapshotDigestOK checks an HTTP Digest MD5 qop=auth answer for user
// admin and the test password.
func snapshotDigestOK(r *http.Request) bool {
	header, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Digest ")
	if !ok {
		return false
	}
	p := map[string]string{}
	for _, part := range strings.Split(header, ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
		p[strings.ToLower(k)] = strings.Trim(v, `"`)
	}
	if p["username"] != "admin" || p["realm"] != "cam" || p["nonce"] != "n1" {
		return false
	}
	h := func(s string) string { return fmt.Sprintf("%x", md5.Sum([]byte(s))) }
	ha1 := h("admin:cam:" + testPassword)
	ha2 := h(r.Method + ":" + p["uri"])
	return p["response"] == h(ha1+":n1:"+p["nc"]+":"+p["cnonce"]+":auth:"+ha2)
}

func (c *fakeCam) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.URL.Path == "/snapshot.jpg" {
		c.serveSnapshot(w, r)
		return
	}
	body, _ := io.ReadAll(r.Body)
	op := opName(body)
	// The event package names the body element after the last action
	// segment, which ends in Request. Count it under the operation name.
	if strings.HasSuffix(op, "Request") && eventOps[strings.TrimSuffix(op, "Request")] {
		op = strings.TrimSuffix(op, "Request")
	}
	c.mu.Lock()
	c.calls[op]++
	c.bodies[op] = append(c.bodies[op], string(body))
	c.paths[op] = append(c.paths[op], r.URL.Path)
	reason, faulted := c.faults[op]
	loginOnly := c.loginOnly
	hold := c.hold
	if op == "PullMessages" && hold != nil {
		c.held++
	}
	c.mu.Unlock()

	if op == "PullMessages" && hold != nil {
		select {
		case <-hold:
		case <-r.Context().Done():
		}
	}

	if loginOnly && op != "GetSystemDateAndTime" && !bytes.Contains(body, []byte("UsernameToken")) {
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
	if r.URL.Path == "/onvif/analytics" {
		payload, ok = analyticsAnswer(op)
	}
	if !ok {
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `<?xml version="1.0"?><s:Envelope xmlns:s="`+soapEnv+`"><s:Body><s:Fault><s:Code><s:Value>s:Sender</s:Value></s:Code><s:Reason><s:Text xml:lang="en">The operation is not supported.</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`)
		return
	}
	w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
	_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="`+soapEnv+`" xmlns:tds="`+nsDevice+`" xmlns:tt="`+nsSchema+`" xmlns:tr2="`+nsMedia2+`" xmlns:tptz="`+nsPTZ+`" xmlns:timg="`+nsImg+`" xmlns:tev="`+nsTev+`" xmlns:wsnt="`+nsWsnt+`" xmlns:wsa="`+nsWsa+`" xmlns:tns1="http://www.onvif.org/ver10/topics"><s:Body>`+payload+`</s:Body></s:Envelope>`)
}

func (c *fakeCam) answer(op string, body []byte) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	base := c.srv.URL
	switch op {
	case "GetOptions":
		return `<GetOptionsResponse><ImagingOptions><Brightness><Min>1</Min><Max>100</Max></Brightness></ImagingOptions></GetOptionsResponse>`, true
	case "GetImagingSettings":
		return fmt.Sprintf("<GetImagingSettingsResponse><ImagingSettings><Brightness>%d</Brightness></ImagingSettings></GetImagingSettingsResponse>", c.brightness), true
	case "SetImagingSettings":
		c.brightness, _ = atoi(childText(body, "Brightness"))
		return `<SetImagingSettingsResponse/>`, true
	case "GetSystemDateAndTime":
		return `<tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime><tt:DateTimeType>Manual</tt:DateTimeType><tt:DaylightSavings>false</tt:DaylightSavings><tt:UTCDateTime><tt:Time><tt:Hour>1</tt:Hour><tt:Minute>2</tt:Minute><tt:Second>3</tt:Second></tt:Time><tt:Date><tt:Year>2026</tt:Year><tt:Month>1</tt:Month><tt:Day>2</tt:Day></tt:Date></tt:UTCDateTime></tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse>`, true
	case "GetServices":
		svc := func(ns, path string) string {
			return `<tds:Service><tds:Namespace>` + ns + `</tds:Namespace><tds:XAddr>` + base + path + `</tds:XAddr><tds:Version><tt:Major>2</tt:Major><tt:Minor>0</tt:Minor></tds:Version></tds:Service>`
		}
		list := c.services
		if list == nil {
			list = []string{nsDevice, nsMedia2, nsPTZ}
		}
		var b strings.Builder
		b.WriteString(`<tds:GetServicesResponse>`)
		for _, ns := range list {
			path := servicePath[ns]
			if path == "" {
				path = "/onvif/other"
			}
			b.WriteString(svc(ns, path))
		}
		b.WriteString(`</tds:GetServicesResponse>`)
		return b.String(), true
	case "GetCapabilities":
		return `<tds:GetCapabilitiesResponse><tds:Capabilities><tt:Device><tt:XAddr>` + base + `/onvif/device_service</tt:XAddr></tt:Device></tds:Capabilities></tds:GetCapabilitiesResponse>`, true
	case "GetDeviceInformation":
		return `<tds:GetDeviceInformationResponse><tds:Manufacturer>Acme</tds:Manufacturer><tds:Model>Fake-1</tds:Model><tds:FirmwareVersion>1.2.3</tds:FirmwareVersion><tds:SerialNumber>` + c.serial + `</tds:SerialNumber><tds:HardwareId>HW1</tds:HardwareId></tds:GetDeviceInformationResponse>`, true
	case "GetUsers":
		return `<tds:GetUsersResponse><tds:User><tt:Username>admin</tt:Username><tt:Password>` + c.password + `</tt:Password><tt:UserLevel>Administrator</tt:UserLevel></tds:User></tds:GetUsersResponse>`, true
	case "GetProfiles":
		var b strings.Builder
		b.WriteString(`<tr2:GetProfilesResponse>`)
		for _, p := range c.profiles {
			fmt.Fprintf(&b, `<tr2:Profiles token="%s" fixed="false"><tr2:Name>%s</tr2:Name>`, p.Token, p.Name)
			if p.OmitConfigurations {
				b.WriteString(`</tr2:Profiles>`)
				continue
			}
			b.WriteString(`<tr2:Configurations>`)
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
	case "FindRecordings":
		return "<FindRecordingsResponse><SearchToken>q</SearchToken></FindRecordingsResponse>", true
	case "GetRecordingSearchResults":
		return "<GetRecordingSearchResultsResponse><ResultList><SearchState>Completed</SearchState><RecordingInformation><RecordingToken>rec1</RecordingToken><EarliestRecording>2026-01-02T03:04:05Z</EarliestRecording><LatestRecording>2026-01-02T04:04:05Z</LatestRecording></RecordingInformation></ResultList></GetRecordingSearchResultsResponse>", true
	case "EndSearch":
		return "<EndSearchResponse/>", true
	case "GetReplayUri":
		return "<GetReplayUriResponse><Uri>" + c.profiles[0].URI + "</Uri></GetReplayUriResponse>", true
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
				if c.ignoreEncoder {
					return "<tr2:SetVideoEncoderConfigurationResponse/>", true
				}
				c.profiles[i].FPS, _ = atoi(childText(body, "FrameRateLimit"))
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
	case "GotoPreset":
		return `<tptz:GotoPresetResponse/>`, true
	case "GetStatus":
		return `<tptz:GetStatusResponse><tptz:PTZStatus><tt:UtcTime>2026-01-02T01:02:03Z</tt:UtcTime></tptz:PTZStatus></tptz:GetStatusResponse>`, true
	case "CreatePullPointSubscription":
		return `<tev:CreatePullPointSubscriptionResponse><tev:SubscriptionReference><wsa:Address>` + base + `/onvif/pullpoint</wsa:Address></tev:SubscriptionReference><wsnt:CurrentTime>2026-01-02T01:02:03Z</wsnt:CurrentTime><wsnt:TerminationTime>2026-01-02T02:02:03Z</wsnt:TerminationTime></tev:CreatePullPointSubscriptionResponse>`, true
	case "PullMessages":
		c.pulls++
		msg := ""
		if c.pulls == 1 && c.notification != "" {
			msg = c.notification
		} else if c.pulls == 1 {
			msg = `<wsnt:NotificationMessage><wsnt:Topic Dialect="http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet">tns1:VideoSource/MotionAlarm</wsnt:Topic><wsnt:Message><tt:Message UtcTime="2026-01-02T01:02:04Z" PropertyOperation="Changed"><tt:Data><tt:SimpleItem Name="State" Value="true"/></tt:Data></tt:Message></wsnt:Message></wsnt:NotificationMessage>`
		}
		return `<tev:PullMessagesResponse><tev:CurrentTime>2026-01-02T01:02:04Z</tev:CurrentTime><tev:TerminationTime>2026-01-02T02:02:04Z</tev:TerminationTime>` + msg + `</tev:PullMessagesResponse>`, true
	case "Unsubscribe":
		return `<wsnt:UnsubscribeResponse/>`, true
	case "GetSnapshotUri":
		return `<tr2:GetSnapshotUriResponse><tr2:Uri>` + base + `/snapshot.jpg</tr2:Uri></tr2:GetSnapshotUriResponse>`, true
	case "GetAnalyticsConfigurations":
		return `<tr2:GetAnalyticsConfigurationsResponse><tr2:Configurations token="va1"><tt:Name>Analytics</tt:Name><tt:UseCount>2</tt:UseCount><tt:AnalyticsEngineConfiguration><tt:AnalyticsModule Name="Motion1" Type="tt:CellMotionEngine"><tt:Parameters><tt:SimpleItem Name="Sensitivity" Value="60"/></tt:Parameters></tt:AnalyticsModule></tt:AnalyticsEngineConfiguration><tt:RuleEngineConfiguration/></tr2:Configurations></tr2:GetAnalyticsConfigurationsResponse>`, true
	case "GetPresets":
		return `<tptz:GetPresetsResponse><tptz:Preset token="1"><tt:Name>Door</tt:Name></tptz:Preset><tptz:Preset token="7"><tt:Name>Gate</tt:Name></tptz:Preset></tptz:GetPresetsResponse>`, true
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

// analyticsAnswer answers the analytics service. Its operation names
// overlap other services, so it is chosen by path.
func analyticsAnswer(op string) (string, bool) {
	const head = `xmlns:tan="` + nsAn + `"`
	switch op {
	case "GetServiceCapabilities":
		return `<tan:GetServiceCapabilitiesResponse ` + head + `><tan:Capabilities RuleSupport="true" AnalyticsModuleSupport="true"/></tan:GetServiceCapabilitiesResponse>`, true
	case "GetAnalyticsModules":
		return `<tan:GetAnalyticsModulesResponse ` + head + `><tan:AnalyticsModule Name="Motion1" Type="tt:CellMotionEngine"><tt:Parameters><tt:SimpleItem Name="Sensitivity" Value="60"/><tt:ElementItem Name="Layout"/></tt:Parameters></tan:AnalyticsModule></tan:GetAnalyticsModulesResponse>`, true
	case "GetSupportedAnalyticsModules":
		return `<tan:GetSupportedAnalyticsModulesResponse ` + head + `><tan:SupportedAnalyticsModules><tt:AnalyticsModuleDescription Name="tt:CellMotionEngine" fixed="true"><tt:Parameters><tt:SimpleItemDescription Name="Sensitivity" Type="xs:integer"/></tt:Parameters></tt:AnalyticsModuleDescription></tan:SupportedAnalyticsModules></tan:GetSupportedAnalyticsModulesResponse>`, true
	case "GetRules":
		return `<tan:GetRulesResponse ` + head + `><tan:Rule Name="Rule1" Type="tt:CellMotionDetector"><tt:Parameters><tt:SimpleItem Name="MinCount" Value="5"/></tt:Parameters></tan:Rule></tan:GetRulesResponse>`, true
	case "GetSupportedRules":
		return `<tan:GetSupportedRulesResponse ` + head + `><tan:SupportedRules/></tan:GetSupportedRulesResponse>`, true
	}
	return "", false
}
