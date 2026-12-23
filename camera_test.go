package onvif

import (
	"errors"
	"github.com/deepch/onvif/schema"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCameraActions(t *testing.T) {
	c := newFakeCam(t)
	c.services = func(base string) string {
		return servicesList([2]string{NamespacePTZ, base}, [2]string{NamespaceReplay, base}, [2]string{NamespaceSearch, base}, [2]string{NamespaceMedia2, base})
	}
	img := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write([]byte("abcd"))
	}))
	defer img.Close()
	for op, data := range map[string]string{
		"GetDeviceInformation":      "<Model>Local</Model>",
		"GetProfiles":               `<Profiles token="p1"/><Profiles token="p2"/>`,
		"GetPresets":                `<Preset token="one"><Name>Gate</Name></Preset>`,
		"GetSnapshotUri":            "<Uri>" + img.URL + "</Uri>",
		"FindRecordings":            "<SearchToken>S</SearchToken>",
		"GetRecordingSearchResults": "<ResultList><SearchState>Completed</SearchState><RecordingInformation><RecordingToken>R</RecordingToken></RecordingInformation></ResultList>",
		"GetReplayUri":              "<Uri>rtsp://camera/recording</Uri>",
	} {
		c.answers[op] = func(w http.ResponseWriter, r camReq) { writeEnvelope(w, "<"+op+"Response>"+data+"</"+op+"Response>") }
	}
	s := connectFake(t, c, Config{}, WithSnapshotLimit(3), WithProfileLimit(1))
	ctx := t.Context()
	if e := s.Reconnect(ctx, 1); e != nil {
		t.Fatal(e)
	}
	if info, e := s.Information(ctx); e != nil || info.Model != "Local" {
		t.Fatal(info, e)
	}
	l, e := s.Profiles(ctx)
	if e != nil || len(l.Profiles) != 1 {
		t.Fatal(l, e)
	}
	if _, _, e = s.SnapshotForProfile(ctx, l.Profiles[0]); !errors.Is(e, ErrSnapshotTooLarge) {
		t.Fatal(e)
	}
	if e = s.Move(ctx, "p1", 1, 0, 0, time.Second); e != nil {
		t.Fatal(e)
	}
	if r, _ := c.last("ContinuousMove"); !strings.Contains(r.body, "PT1S") {
		t.Fatal(r)
	}
	if e = s.Stop(ctx, "p1"); e != nil {
		t.Fatal(e)
	}
	if e = s.GotoPreset(ctx, "p1", "missing"); e == nil {
		t.Fatal("unknown preset accepted")
	}
	if e = s.GotoPreset(ctx, "p1", "one"); e != nil {
		t.Fatal(e)
	}
	a, e := s.Recordings(ctx, schema.SearchScope{}, 5)
	if e != nil || len(a) != 1 || a[0].RecordingToken != "R" {
		t.Fatal(a, e)
	}
	if _, ok := c.last("EndSearch"); !ok {
		t.Fatal("search not released")
	}
	if raw, e := s.ReplayURI(ctx, "R"); e != nil || raw != "rtsp://camera/recording" {
		t.Fatal(raw, e)
	}
}
func TestParseMetadataStream(t *testing.T) {
	raw := `<MetadataStream><Event><NotificationMessage><Topic>tns:Engine/tns:Motion</Topic></NotificationMessage></Event></MetadataStream>`
	m, e := ParseMetadata([]byte(raw))
	if e != nil || m.Raw != raw || len(m.Stream.Event) != 1 || len(m.Notifications) != 1 || m.Notifications[0].NormalizedTopic() != "Engine/Motion" {
		t.Fatal(m, e)
	}
}
func TestWatchRecoveryAndRenewal(t *testing.T) {
	c := newFakeCam(t)
	c.services = func(base string) string { return servicesList([2]string{NamespaceEvents, base}) }
	var creates, renews, ends atomic.Int32
	c.answers["CreatePullPointSubscription"] = func(w http.ResponseWriter, _ camReq) {
		creates.Add(1)
		writePullXML(w, 200, strings.Replace(createPullPointXML(c.srv.URL), "T01:00:00Z", "T00:00:01Z", 1))
	}
	c.answers["Renew"] = func(w http.ResponseWriter, _ camReq) { renews.Add(1); writePullXML(w, 200, renewXML()) }
	c.answers["Unsubscribe"] = func(w http.ResponseWriter, _ camReq) { ends.Add(1); writeEnvelope(w, "<UnsubscribeResponse/>") }
	c.answers["PullMessages"] = func(w http.ResponseWriter, _ camReq) {
		if creates.Load() == 1 {
			w.WriteHeader(503)
			return
		}
		time.Sleep(650 * time.Millisecond)
		writePullXML(w, 200, pullMessagesXML())
	}
	s := connectFake(t, c, Config{})
	stop := errors.New("stop")
	err := s.WatchEvents(t.Context(), SubscriptionConfig{Endpoint: c.srv.URL}, func(r PullResult) error {
		if !r.Gap {
			t.Error("missing gap")
		}
		return stop
	})
	if !errors.Is(err, stop) || creates.Load() != 2 || renews.Load() < 1 || ends.Load() != 2 {
		t.Fatal(err, creates.Load(), renews.Load(), ends.Load())
	}
}

func TestSnapshotErrorsAndCheckedPreset(t *testing.T) {
	c := newFakeCam(t)
	c.services = func(base string) string {
		return servicesList([2]string{NamespacePTZ, base}, [2]string{NamespaceMedia2, base})
	}
	var snapshots atomic.Int32
	c.answers["GetSnapshotUri"] = func(w http.ResponseWriter, _ camReq) {
		raw := " "
		if snapshots.Add(1) > 1 {
			raw = "ftp://admin:secret@camera/"
		}
		writeEnvelope(w, "<GetSnapshotUriResponse><Uri>"+raw+"</Uri></GetSnapshotUriResponse>")
	}
	c.answers["GetPresets"] = func(w http.ResponseWriter, _ camReq) {
		writeEnvelope(w, `<GetPresetsResponse><Preset token="one"><Name>Gate</Name></Preset></GetPresetsResponse>`)
	}
	s := connectFake(t, c, Config{})
	for _, want := range []error{ErrEmptySnapshotURI, ErrInvalidSnapshotURI} {
		uri, e := s.SnapshotURI(t.Context(), Profile{Service: NamespaceMedia2, Token: "p"})
		if uri != "" || !errors.Is(e, want) || strings.Contains(e.Error(), "secret") {
			t.Fatal(uri, e)
		}
	}
	for _, target := range []string{"unknown", "one"} {
		m, e := s.GotoPresetWithPresets(t.Context(), "p", target)
		if m["one"] != "Gate" || target == "unknown" && !errors.Is(e, ErrUnknownPreset) || target == "one" && e != nil {
			t.Fatal(m, e)
		}
	}
	reads, moves := 0, 0
	for _, req := range c.requests() {
		switch req.element.Local {
		case "GetPresets":
			reads++
		case "GotoPreset":
			moves++
			if !strings.Contains(req.body, ">one<") {
				t.Fatal("moved to unknown preset")
			}
		}
	}
	if reads != 2 || moves != 1 {
		t.Fatal(reads, moves)
	}
}
