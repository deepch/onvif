package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/deepch/onvif"
)

// fastEvents makes the event feed retry and pull again without the
// production waits.
func fastEvents(a *app) *app {
	a.events.retry = 10 * time.Millisecond
	a.events.minGap = 10 * time.Millisecond
	return a
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func connectPlan(t *testing.T, srvURL string, cam *fakeCam) planView {
	t.Helper()
	got := connectTo(t, srvURL, cam)
	if got.Plan == nil {
		t.Fatal("connect has no plan")
	}
	return *got.Plan
}

func getWorkspace(t *testing.T, srvURL string) string {
	t.Helper()
	res, err := http.Get(srvURL + "/api/workspace")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("workspace status %d", res.StatusCode)
	}
	return string(body)
}

func sectionIDs(p planView) []string {
	var ids []string
	for _, s := range p.Sections {
		ids = append(ids, s.ID)
	}
	return ids
}

// A camera with media and events and no PTZ shows the picture and the
// event pane, and has no PTZ anywhere.
func TestMediaAndEventsWithoutPTZ(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	cam.services = []string{nsDevice, nsMedia2, nsEvents}
	a := fastEvents(newApp())
	a.dial = refuseDial(t)
	srv := testServer(t, a)

	got := connectTo(t, srv.URL, cam)
	if got.Autoplay == nil || got.Autoplay.Token != "p1" || got.Stream == nil {
		t.Fatalf("first profile did not autoplay: %+v", got.Autoplay)
	}
	if got.Plan == nil {
		t.Fatal("connect has no plan")
	}
	p := *got.Plan
	if !p.Video || !p.Events || !p.Profiles || p.PTZ {
		t.Fatalf("plan %+v", p)
	}
	if ids := strings.Join(sectionIDs(p), ","); ids != "device,media2,events" {
		t.Fatalf("sections %s", ids)
	}

	page := getWorkspace(t, srv.URL)
	for _, needle := range []string{`data-video="on"`, `id="events"`, `id="event-list"`, `data-section="media2"`, `data-section="device"`, `data-section="events"`, `id="pane-debug"`, `id="full-test"`, `id="debug-log"`, `data-read="network"`, `id="encoder"`} {
		if !strings.Contains(page, needle) {
			t.Fatalf("workspace missing %s", needle)
		}
	}
	for _, needle := range []string{"ptz", "PTZ", `data-section="network"`, `data-section="imaging"`, `data-section="deviceio"`, `data-section="debug"`, `data-section="media"`} {
		if strings.Contains(page, needle) {
			t.Fatalf("workspace renders %s for a camera without it", needle)
		}
	}

	// The picture stays on the page.
	index := fetchIndex(t, srv.URL)
	for _, needle := range []string{`id="stage"`, `<video id="video"`, `id="events-slot"`, "Audio off"} {
		if !strings.Contains(index, needle) {
			t.Fatalf("page missing %s", needle)
		}
	}

	// The subscription was created at the events XAddr and the stream
	// carries the topic and the time.
	waitFor(t, "CreatePullPointSubscription", func() bool { return cam.count("CreatePullPointSubscription") > 0 })
	for _, path := range cam.pathsOf("CreatePullPointSubscription") {
		if path != "/onvif/events" {
			t.Fatalf("Create went to %s, not the events XAddr", path)
		}
	}
	snap := readEvent(t, srv.URL, func(s eventSnapshot) bool { return len(s.Items) > 0 })
	if snap.Items[0].Topic != "tns1:VideoSource/MotionAlarm" || snap.Items[0].Time != "2026-01-02T01:02:04Z" || !snap.Items[0].Device {
		t.Fatalf("event item %+v", snap.Items[0])
	}
	if snap.State != "live" {
		t.Fatalf("state %s", snap.State)
	}

	// Closing the last stream unsubscribes the pull point.
	waitFor(t, "Unsubscribe", func() bool { return cam.count("Unsubscribe") > 0 })
	if paths := cam.pathsOf("Unsubscribe"); len(paths) == 0 || paths[0] != "/onvif/pullpoint" {
		t.Fatalf("Unsubscribe paths %v", paths)
	}

	// Media reads go to the media2 XAddr and leave out the two
	// operations whose action ends in a slash.
	_, toolBody := postJSON(t, srv.URL+"/api/tool", `{"group":"media","token":"p1","service":"`+onvif.NamespaceMedia2+`"}`)
	if tool := decodeBody(t, toolBody).Tool; tool == nil || tool.Error != "" {
		t.Fatalf("media read: %s", toolBody)
	}
	for _, op := range []string{"GetVideoEncoderConfigurations", "GetProfiles"} {
		for _, path := range cam.pathsOf(op) {
			if path != "/onvif/media2" {
				t.Fatalf("%s went to %s", op, path)
			}
		}
	}
	if cam.count("GetAudioSourceConfigurations") != 0 || cam.count("GetVideoSourceConfigurationOptions") != 0 {
		t.Fatal("a media2 operation with a trailing-slash action was called")
	}
	if strings.Contains(string(toolBody), "GetAudioSourceConfigurations") {
		t.Fatal("Profiles lists GetAudioSourceConfigurations")
	}

	// A PTZ call is refused before it is sent.
	_, ptzBody := postJSON(t, srv.URL+"/api/tool", `{"group":"ptz","token":"p1","service":"`+onvif.NamespaceMedia2+`"}`)
	if tool := decodeBody(t, ptzBody).Tool; tool == nil || !strings.Contains(tool.Error, "PTZ service is not bound") {
		t.Fatalf("ptz read: %s", ptzBody)
	}
	if cam.count("GetStatus") != 0 {
		t.Fatal("PTZ GetStatus was sent")
	}
}

// A camera without the event namespace has no event pane and never
// creates a subscription.
func TestNoEventsNoSubscription(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	cam.services = []string{nsDevice, nsMedia2, nsPTZ}
	a := fastEvents(newApp())
	a.dial = refuseDial(t)
	srv := testServer(t, a)

	p := connectPlan(t, srv.URL, cam)
	if p.Events || !p.Video || !p.PTZ {
		t.Fatalf("plan %+v", p)
	}
	page := getWorkspace(t, srv.URL)
	if strings.Contains(page, `id="events"`) || strings.Contains(page, "event-list") || !strings.Contains(page, `data-events="off"`) {
		t.Fatal("event pane rendered without the event service")
	}
	if !strings.Contains(page, `data-section="ptz"`) || !strings.Contains(page, `id="pane-ptz"`) || !strings.Contains(page, `id="ptz-pad"`) {
		t.Fatal("PTZ missing although the camera offered it")
	}
	snap := readEvent(t, srv.URL, func(eventSnapshot) bool { return true })
	if snap.State != "off" {
		t.Fatalf("event state %s", snap.State)
	}
	time.Sleep(50 * time.Millisecond)
	for _, op := range []string{"CreatePullPointSubscription", "PullMessages", "Unsubscribe"} {
		if n := cam.count(op); n != 0 {
			t.Fatalf("%s sent %d times", op, n)
		}
	}
	a.events.mu.Lock()
	feed := a.events.feed
	a.events.mu.Unlock()
	if feed != nil {
		t.Fatal("a subscription exists")
	}
}

// Without media or media2 there is no profile list, no stream request,
// and no Profiles section.
func TestNoMediaNoVideo(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	cam.services = []string{nsDevice, nsImg}
	a := newApp()
	a.dial = refuseDial(t)
	srv := testServer(t, a)
	p := connectPlan(t, srv.URL, cam)
	if p.Video || p.Profiles || !p.Imaging {
		t.Fatalf("plan %+v", p)
	}
	if cam.count("GetProfiles") != 0 || cam.count("GetStreamUri") != 0 {
		t.Fatal("media was called without a media service")
	}
	page := getWorkspace(t, srv.URL)
	if strings.Contains(page, `data-section="media`) || strings.Contains(page, `id="encoder"`) || !strings.Contains(page, `data-video="off"`) || !strings.Contains(page, `data-section="imaging"`) {
		t.Fatal("workspace does not follow the services")
	}
}

// The device I/O namespace is matched in either spelling cameras use.
func TestPlanMatchesNamespaceSpellings(t *testing.T) {
	lower := buildPlan([]onvif.Service{{Namespace: "http://www.onvif.org/ver10/deviceio/wsdl", XAddr: "http://cam/io"}})
	if !lower.DeviceIO || strings.Join(sectionIDs(lower), ",") != "device,deviceio" {
		t.Fatalf("lowercase deviceio plan %+v", lower)
	}
	upper := buildPlan([]onvif.Service{{Namespace: namespaceDeviceIO, XAddr: "http://cam/io"}})
	if !upper.DeviceIO || strings.Join(sectionIDs(upper), ",") != "device,deviceio" {
		t.Fatalf("plan %+v", upper)
	}
	empty := buildPlan(nil)
	if empty.Video || empty.Events || strings.Join(sectionIDs(empty), ",") != "device" {
		t.Fatalf("empty plan %+v", empty)
	}
	if empty.eventsXAddr != "" {
		t.Fatal("events address without the namespace")
	}
}

// Device I/O reads go to the XAddr the camera sent for it. The relay
// operations whose elements belong to the device service go to the
// device service.
func TestDeviceIOUsesItsXAddr(t *testing.T) {
	cam := newFakeCam(t)
	cam.services = []string{nsDevice, nsIO}
	a := newApp()
	srv := testServer(t, a)
	connectTo(t, srv.URL, cam)
	_, body := postJSON(t, srv.URL+"/api/tool", `{"group":"deviceio"}`)
	tool := decodeBody(t, body).Tool
	if tool == nil || tool.Error != "" || len(tool.Items) == 0 {
		t.Fatalf("deviceio read: %s", body)
	}
	for _, op := range []string{"GetDigitalInputs", "GetSerialPorts"} {
		paths := cam.pathsOf(op)
		if len(paths) != 1 || paths[0] != "/onvif/deviceio" {
			t.Fatalf("%s paths %v", op, paths)
		}
	}
	if paths := cam.pathsOf("GetRelayOutputs"); len(paths) != 1 || paths[0] != "/onvif/device_service" {
		t.Fatalf("GetRelayOutputs paths %v", paths)
	}
}

// A failed pull is shown in the pane and Create is sent again.
func TestFailedPullRecreates(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	cam.services = []string{nsDevice, nsMedia2, nsEvents}
	cam.fault("PullMessages", "Pull point is gone.")
	a := fastEvents(newApp())
	a.dial = refuseDial(t)
	srv := testServer(t, a)
	connectTo(t, srv.URL, cam)
	waitFor(t, "a second Create", func() bool { return cam.count("CreatePullPointSubscription") >= 2 })
	snap, _ := a.events.current()
	if snap.State != "retrying" && snap.State != "live" && snap.State != "subscribing" {
		t.Fatalf("state %s", snap.State)
	}
	got := readEvent(t, srv.URL, func(s eventSnapshot) bool { return strings.Contains(s.Error, "Pull point is gone.") })
	if !strings.HasPrefix(got.Error, "Pull failed: ") || strings.Contains(got.Error, testPassword) {
		t.Fatalf("error %q", got.Error)
	}
}

// Picking another camera unsubscribes the first one, and exit
// unsubscribes the second.
func TestCameraChangeAndExitUnsubscribe(t *testing.T) {
	first := newFakeCam(t, twoProfiles()...)
	first.services = []string{nsDevice, nsMedia2, nsEvents}
	second := newFakeCam(t, twoProfiles()...)
	second.services = []string{nsDevice, nsMedia2, nsEvents}
	a := fastEvents(newApp())
	a.dial = refuseDial(t)
	srv := testServer(t, a)

	connectTo(t, srv.URL, first)
	waitFor(t, "first Create", func() bool { return first.count("PullMessages") > 0 })
	connectTo(t, srv.URL, second)
	if first.count("Unsubscribe") != 1 {
		t.Fatalf("first camera Unsubscribe %d", first.count("Unsubscribe"))
	}
	waitFor(t, "second Create", func() bool { return second.count("PullMessages") > 0 })
	a.close()
	if second.count("Unsubscribe") != 1 {
		t.Fatalf("second camera Unsubscribe %d", second.count("Unsubscribe"))
	}
	firstPulls := first.count("PullMessages")
	time.Sleep(50 * time.Millisecond)
	if first.count("PullMessages") != firstPulls {
		t.Fatal("the first camera is still pulled")
	}
}

// The event stream does not hold the HTTP server: other calls answer
// while a pull is open.
func TestPullDoesNotBlockServer(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	cam.services = []string{nsDevice, nsMedia2, nsEvents}
	a := fastEvents(newApp())
	a.dial = refuseDial(t)
	srv := testServer(t, a)
	connectTo(t, srv.URL, cam)
	waitFor(t, "pull", func() bool { return cam.count("PullMessages") > 0 })
	start := time.Now()
	res, err := http.Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if time.Since(start) > time.Second {
		t.Fatal("state waited on the event pull")
	}
}

func fetchIndex(t *testing.T, srvURL string) string {
	t.Helper()
	res, err := http.Get(srvURL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return string(body)
}

// readEvent opens the event stream, returns the first snapshot that
// matches, and closes the stream.
func readEvent(t *testing.T, srvURL string, match func(eventSnapshot) bool) eventSnapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srvURL+"/api/events", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	scan := bufio.NewScanner(res.Body)
	scan.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for scan.Scan() {
		line := scan.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var snap eventSnapshot
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &snap); err != nil {
			t.Fatalf("event %s: %v", line, err)
		}
		if match(snap) {
			return snap
		}
	}
	t.Fatalf("event stream ended: %v", scan.Err())
	return eventSnapshot{}
}

func TestRetryDelayDoublesToAMinute(t *testing.T) {
	for _, c := range []struct {
		n    int
		want time.Duration
	}{{1, 5 * time.Second}, {2, 10 * time.Second}, {3, 20 * time.Second}, {5, time.Minute}, {50, time.Minute}} {
		if got := retryDelay(eventRetry, c.n); got != c.want {
			t.Fatalf("failure %d: %s, want %s", c.n, got, c.want)
		}
	}
}

// A page that leaves pauses and unsubscribes. A page that comes back
// subscribes again for the same camera.
func TestPageLeaveAndReturn(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	cam.services = []string{nsDevice, nsMedia2, nsEvents}
	a := fastEvents(newApp())
	a.dial = refuseDial(t)
	srv := testServer(t, a)
	connectTo(t, srv.URL, cam)
	readEvent(t, srv.URL, func(s eventSnapshot) bool { return s.State == "live" })
	waitFor(t, "Unsubscribe after the page left", func() bool { return cam.count("Unsubscribe") == 1 })
	created := cam.count("CreatePullPointSubscription")
	readEvent(t, srv.URL, func(s eventSnapshot) bool { return s.State == "live" })
	if cam.count("CreatePullPointSubscription") <= created {
		t.Fatal("a returning page did not subscribe again")
	}
	waitFor(t, "second Unsubscribe", func() bool { return cam.count("Unsubscribe") == 2 })
}
