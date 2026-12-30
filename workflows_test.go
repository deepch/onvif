package onvif

import (
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/event"
)

func workflowCam(t *testing.T) *fakeCam {
	c := newFakeCam(t)
	c.services = func(base string) string {
		var entries [][2]string
		for _, ns := range []string{NamespacePTZ, NamespaceMedia, NamespaceMedia2, NamespaceSearch, NamespaceReplay, NamespaceEvents, NamespaceAnalytics, "http://www.onvif.org/ver10/doorcontrol/wsdl", "http://www.onvif.org/ver10/accesscontrol/wsdl", "http://www.onvif.org/ver10/accessrules/wsdl", "http://www.onvif.org/ver10/credential/wsdl", "http://www.onvif.org/ver10/schedule/wsdl"} {
			entries = append(entries, [2]string{ns, base})
		}
		return servicesList(entries...)
	}
	return c
}
func (c *fakeCam) respond(op, content string) {
	c.answers[op] = func(w http.ResponseWriter, _ camReq) {
		writeEnvelope(w, "<"+op+"Response>"+content+"</"+op+"Response>")
	}
}
func TestProfileTransportAndPTZ(t *testing.T) {
	c := workflowCam(t)
	c.respond("GetStreamUri", "<Uri>rtsp://camera/stream</Uri><MediaUri><Uri>rtsp://camera/stream</Uri></MediaUri>")
	c.respond("GetReplayUri", "<Uri>rtsp://camera/archive</Uri>")
	s := connectFake(t, c, Config{})
	ctx := t.Context()
	for _, tc := range []struct {
		transport StreamTransport
		one, two  string
	}{{TransportTCP, "RTSP", "RTSP"}, {TransportHTTP, "HTTP", "RtspOverHttp"}, {TransportUDP, "UDP", "RtspUnicast"}} {
		for ns, want := range map[string]string{NamespaceMedia: tc.one, NamespaceMedia2: tc.two} {
			if _, e := s.StreamWithTransport(ctx, Profile{Token: "p", Service: ns}, tc.transport); e != nil {
				t.Fatal(e)
			}
			if r, _ := c.last("GetStreamUri"); !strings.Contains(r.body, ">"+want+"<") {
				t.Fatal(r.body)
			}
		}
		if _, e := s.ReplayWithTransport(ctx, "rec", tc.transport); e != nil {
			t.Fatal(e)
		}
		if r, _ := c.last("GetReplayUri"); !strings.Contains(r.body, ">"+tc.one+"<") {
			t.Fatal(r.body)
		}
	}
	if e := s.AbsoluteMove(ctx, "p", -1, 0, 0.5); e != nil {
		t.Fatal(e)
	}
	if r, _ := c.last("AbsoluteMove"); !strings.Contains(r.body, `x="-1"`) || !strings.Contains(r.body, `y="0"`) || !strings.Contains(r.body, "ZoomSpaces/PositionGenericSpace") {
		t.Fatal(r.body)
	}
	n := len(c.requests())
	if _, e := s.StreamWithTransport(ctx, Profile{}, "bad"); e == nil {
		t.Error("invalid transport")
	}
	if s.AbsoluteMove(ctx, "p", math.NaN(), 0, 1) == nil || s.AbsoluteMove(ctx, "p", 0, 0, -1) == nil || len(c.requests()) != n {
		t.Fatal("invalid move sent")
	}
}
func TestProfileGEvents(t *testing.T) {
	for _, fail := range []bool{false, true} {
		c := workflowCam(t)
		c.respond("FindEvents", "<SearchToken>q</SearchToken>")
		c.answers["GetEventSearchResults"] = func(w http.ResponseWriter, r camReq) {
			if !strings.Contains(r.body, ">q<") {
				t.Error("missing token")
			}
			state := "Searching"
			if strings.Contains(r.body, ">1<") {
				if fail {
					w.WriteHeader(500)
					return
				}
				state = "Completed"
			}
			writeEnvelope(w, "<GetEventSearchResultsResponse><ResultList><SearchState>"+state+"</SearchState><Result><RecordingToken>rec</RecordingToken></Result></ResultList></GetEventSearchResultsResponse>")
		}
		s := connectFake(t, c, Config{})
		now := time.Now()
		items, e := s.FindEvents(t.Context(), now.Add(-time.Hour), now, schema.SearchScope{}, schema.EventFilter{}, true, 2)
		if (e != nil) != fail || len(items) != map[bool]int{true: 1, false: 2}[fail] || items[0].RecordingToken != "rec" {
			t.Fatal(items, e)
		}
		if _, ok := c.last("EndSearch"); !ok {
			t.Fatal("search leaked")
		}
	}
}
func TestProfileMAnalytics(t *testing.T) {
	c := workflowCam(t)
	c.respond("GetSupportedMetadata", `<AnalyticsModule Type="Detector"/>`)
	c.respond("GetAnalyticsModules", `<AnalyticsModule Name="A"/>`)
	c.respond("GetRules", `<Rule Name="B"/>`)
	c.respond("GetEventBrokers", `<EventBroker><Address>mqtts://broker</Address></EventBroker>`)
	s := connectFake(t, c, Config{})
	ctx := t.Context()
	if m, e := s.SupportedMetadata(ctx); e != nil || len(m) != 1 || m[0].Type != "Detector" {
		t.Fatal(m, e)
	}
	if m, r, e := s.Analytics(ctx, "cfg"); e != nil || len(m) != 1 || len(r) != 1 {
		t.Fatal(m, r, e)
	}
	if e := s.ConfigureBroker(ctx, event.EventBrokerConfig{Address: "mqtts://broker", TopicPrefix: "camera"}); e != nil {
		t.Fatal(e)
	}
	if e := s.ConfigureBroker(ctx, event.EventBrokerConfig{Address: "http://broker"}); e == nil {
		t.Fatal("bad scheme")
	}
	b, e := s.EventBrokers(ctx)
	if e != nil || len(b) != 1 || b[0].Address != "mqtts://broker" {
		t.Fatal(b, e)
	}
	if e = s.RemoveBroker(ctx, b[0].Address); e != nil {
		t.Fatal(e)
	}
	if _, e := ParseMQTTEvent("other", []byte("{}")); e == nil {
		t.Error("invalid event")
	}
}
func TestProfilesACD(t *testing.T) {
	c := workflowCam(t)
	c.respond("GetDoorList", `<NextStartReference>again</NextStartReference><Door token="door"/>`)
	for _, name := range []string{"AccessProfile", "AccessPoint", "Area", "Schedule", "Credential"} {
		c.respond("Get"+name+"List", "<"+name+` token="id"/>`)
	}
	s := connectFake(t, c, Config{})
	ctx := t.Context()
	if d, e := s.Doors(ctx, 5); e == nil || len(d) != 2 {
		t.Fatal("expected repeated cursor error", e)
	}
	if r, _ := c.last("GetDoorList"); !strings.Contains(r.body, ">again<") {
		t.Error("cursor lost")
	}
	if p, e := s.AccessProfiles(ctx, 5); e != nil || len(p) != 1 || s.SetAccessProfile(ctx, p[0]) != nil {
		t.Fatal(p, e)
	}
	if p, e := s.AccessPoints(ctx, 5); e != nil || len(p) != 1 {
		t.Fatal(p, e)
	}
	if p, e := s.Areas(ctx, 5); e != nil || len(p) != 1 {
		t.Fatal(p, e)
	}
	if p, e := s.Schedules(ctx, 5); e != nil || len(p) != 1 || s.SetSchedule(ctx, p[0]) != nil {
		t.Fatal(p, e)
	}
	if p, e := s.Credentials(ctx, 5); e != nil || len(p) != 1 {
		t.Fatal(p, e)
	}
	if _, e := s.DoorState(ctx, "d"); e != nil {
		t.Fatal(e)
	}
	if _, e := s.AccessPointState(ctx, "p"); e != nil {
		t.Fatal(e)
	}
	if s.LockDoor(ctx, "d") != nil || s.UnlockDoor(ctx, "d") != nil || s.AccessDoor(ctx, "d") != nil || s.ExternalAuthorization(ctx, "p", "id", "Denied") != nil {
		t.Error("access command")
	}
	if s.UnlockDoor(ctx, "") == nil || s.ExternalAuthorization(ctx, "p", "", "unknown") == nil {
		t.Error("invalid command")
	}
}
