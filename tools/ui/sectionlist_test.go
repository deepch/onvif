package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/deepch/onvif"
)

// Every service the camera returned is a section, in a fixed order for
// the known ones and camera order for the rest. Media is left out when
// Media2 is present.
func TestSectionsFollowEveryService(t *testing.T) {
	all := []onvif.Service{
		{Namespace: namespaceDevice, XAddr: "http://cam/device"},
		{Namespace: namespaceDeviceIO, XAddr: "http://cam/io"},
		{Namespace: namespaceEvents, XAddr: "http://cam/events"},
		{Namespace: onvif.NamespaceMedia, XAddr: "http://cam/media"},
		{Namespace: "http://www.onvif.org/ver10/recording/wsdl", XAddr: "http://cam/rec"},
		{Namespace: "http://www.onvif.org/ver10/replay/wsdl", XAddr: "http://cam/replay"},
		{Namespace: "http://www.onvif.org/ver10/search/wsdl", XAddr: "http://cam/search"},
		{Namespace: namespaceAnalytics, XAddr: "http://cam/an"},
		{Namespace: namespaceImaging, XAddr: "http://cam/img"},
		{Namespace: onvif.NamespaceMedia2, XAddr: "http://cam/media2"},
		{Namespace: namespacePTZ, XAddr: "http://cam/ptz"},
	}
	p := buildPlan(all)
	want := "device,media2,events,ptz,imaging,analytics,deviceio,recording,replay,search"
	if got := strings.Join(sectionIDs(p), ","); got != want {
		t.Fatalf("sections %s, want %s", got, want)
	}
	for _, s := range p.Sections {
		if s.Namespace == onvif.NamespaceMedia {
			t.Fatal("Media is a section although Media2 is present")
		}
		if s.XAddr == "" || s.Label == "" || s.Kind == "" {
			t.Fatalf("section %+v is incomplete", s)
		}
	}
	ws, err := renderWorkspace(p)
	if err != nil {
		t.Fatal(err)
	}
	w := string(ws)
	if strings.Contains(w, `data-section="media"`) || strings.Contains(w, `id="pane-media"`) || strings.Contains(w, "http://cam/media\"") {
		t.Fatal("workspace renders Media beside Media2")
	}
	if strings.Count(w, `id="encoder"`) != 1 {
		t.Fatal("the encoder form is not rendered exactly once")
	}
	for _, id := range strings.Split(want, ",") {
		if !strings.Contains(w, `data-section="`+id+`"`) || !strings.Contains(w, `id="pane-`+id+`"`) {
			t.Fatalf("section %s has no row or pane", id)
		}
	}
	if !strings.Contains(w, `id="out-analytics"`) || !strings.Contains(w, `id="out-recording"`) {
		t.Fatal("analytics or generic service output is missing")
	}

	// Media alone is its own section.
	only := buildPlan([]onvif.Service{{Namespace: onvif.NamespaceMedia, XAddr: "http://cam/media"}})
	if got := strings.Join(sectionIDs(only), ","); got != "device,media" {
		t.Fatalf("media-only sections %s", got)
	}
	// An absent service has no section.
	bare := buildPlan([]onvif.Service{{Namespace: namespaceDevice, XAddr: "http://cam/device"}})
	if got := strings.Join(sectionIDs(bare), ","); got != "device" {
		t.Fatalf("device-only sections %s", got)
	}
}

func TestServiceWord(t *testing.T) {
	for ns, want := range map[string]string{
		"http://www.onvif.org/ver10/recording/wsdl":     "Recording",
		"http://www.onvif.org/ver10/thermal/wsdl/":      "Thermal",
		"http://www.onvif.org/ver10/accesscontrol/wsdl": "Accesscontrol",
		"urn:x": "Service",
		"http://www.onvif.org/ver10/advancedsecurity/wsdl": "Advancedsecurity",
	} {
		if got := serviceWord(ns); got != want {
			t.Fatalf("serviceWord(%q) = %q, want %q", ns, got, want)
		}
	}
}

// The poster is the main profile's snapshot. The still is fetched with
// the session login and the password never reaches the page.
func TestPosterUsesMainProfileSnapshot(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	cam.services = []string{nsDevice, nsMedia2}
	a := newApp()
	a.dial = refuseDial(t)
	srv := testServer(t, a)
	connectTo(t, srv.URL, cam)

	res, err := http.Get(srv.URL + "/api/poster")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("poster status %d type %q body %q", res.StatusCode, res.Header.Get("Content-Type"), body)
	}
	if string(body) != string(fakeJPEG) {
		t.Fatal("poster is not the camera still")
	}
	if res.Header.Get("X-Profile-Token") != "p1" {
		t.Fatalf("poster profile %q, want the first profile", res.Header.Get("X-Profile-Token"))
	}
	if got := childText([]byte(cam.lastBody("GetSnapshotUri")), "ProfileToken"); got != "p1" {
		t.Fatalf("GetSnapshotUri asked for %q", got)
	}
	if paths := cam.pathsOf("GetSnapshotUri"); len(paths) != 1 || paths[0] != "/onvif/media2" {
		t.Fatalf("GetSnapshotUri paths %v", paths)
	}
}

// A snapshot that is not an image is a clear error, not a broken image.
func TestPosterFailureIsAnError(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	cam.services = []string{nsDevice, nsMedia2}
	cam.snapshot = "html"
	a := newApp()
	a.dial = refuseDial(t)
	srv := testServer(t, a)
	connectTo(t, srv.URL, cam)

	res, err := http.Get(srv.URL + "/api/poster")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode == http.StatusOK {
		t.Fatal("a non-image snapshot was served as the poster")
	}
	var out struct {
		Error string `json:"error"`
		Step  string `json:"step"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("poster error is not JSON: %s", body)
	}
	if out.Step != "Snapshot" || !strings.Contains(out.Error, "not return an image") {
		t.Fatalf("poster error %+v", out)
	}
	if strings.Contains(string(body), testPassword) {
		t.Fatal("password leaked")
	}

	// Without a session there is no poster.
	b := newApp()
	srv2 := testServer(t, b)
	res2, err := http.Get(srv2.URL + "/api/poster")
	if err != nil {
		t.Fatal(err)
	}
	res2.Body.Close()
	if res2.StatusCode != http.StatusConflict {
		t.Fatalf("poster without a camera: status %d", res2.StatusCode)
	}
}

// The analytics section lists the configurations and, for each, the
// modules and rules with their parameters.
func TestAnalyticsSectionReadsModules(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	cam.services = []string{nsDevice, nsMedia2, nsAn}
	a := newApp()
	a.dial = refuseDial(t)
	srv := testServer(t, a)
	connectTo(t, srv.URL, cam)

	_, body := postJSON(t, srv.URL+"/api/tool", `{"group":"analytics"}`)
	tool := decodeBody(t, body).Tool
	if tool == nil || tool.Error != "" {
		t.Fatalf("analytics read: %s", body)
	}
	lines := map[string][]string{}
	for _, item := range tool.Items {
		if item.Error != "" {
			t.Fatalf("%s failed: %s", item.Operation, item.Error)
		}
		lines[item.Operation] = item.Lines
	}
	check := func(op, want string) {
		t.Helper()
		for _, l := range lines[op] {
			if l == want {
				return
			}
		}
		t.Fatalf("%s lines %v do not have %q", op, lines[op], want)
	}
	check("GetAnalyticsConfigurations", "va1 · Module: Motion1 (tt:CellMotionEngine)")
	check("GetAnalyticsModules va1", "Motion1 · Sensitivity: 60")
	check("GetAnalyticsModules va1", "Motion1 · Layout: (element)")
	check("GetSupportedAnalyticsModules va1", "tt:CellMotionEngine · Sensitivity: xs:integer")
	check("GetRules va1", "Rule1 · MinCount: 5")
	check("GetSupportedRules va1", "no supported rules")
	if got := childText([]byte(cam.lastBody("GetAnalyticsModules")), "ConfigurationToken"); got != "va1" {
		t.Fatalf("GetAnalyticsModules token %q", got)
	}
	for _, op := range []string{"GetAnalyticsModules", "GetRules"} {
		if paths := cam.pathsOf(op); len(paths) != 1 || paths[0] != "/onvif/analytics" {
			t.Fatalf("%s paths %v", op, paths)
		}
	}
	cam.mu.Lock()
	defer cam.mu.Unlock()
	for op := range cam.calls {
		if strings.HasPrefix(op, "Create") && op != "CreatePullPointSubscription" || strings.HasPrefix(op, "Modify") || strings.HasPrefix(op, "Delete") {
			t.Fatalf("analytics read sent %s", op)
		}
	}
}

// The media section reads the whole profile and its URIs without
// userinfo, and the device section carries the capabilities.
func TestMediaAndDeviceSectionData(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	cam.services = []string{nsDevice, nsMedia2}
	a := newApp()
	a.dial = refuseDial(t)
	srv := testServer(t, a)
	connectTo(t, srv.URL, cam)

	_, body := postJSON(t, srv.URL+"/api/tool", `{"group":"media","token":"p2","service":"`+nsMedia2+`"}`)
	tool := decodeBody(t, body).Tool
	if tool == nil || tool.Error != "" {
		t.Fatalf("media read: %s", body)
	}
	found := map[string]bool{}
	for _, item := range tool.Items {
		found[item.Operation] = true
		if item.Operation == "GetProfiles p2" {
			joined := strings.Join(item.Lines, "\n")
			if !strings.Contains(joined, "Name: Sub") || strings.Contains(joined, "Profiles.") {
				t.Fatalf("profile data %v", item.Lines)
			}
		}
	}
	for _, op := range []string{"GetProfiles p2", "GetStreamUri", "GetSnapshotUri", "GetVideoEncoderConfigurations"} {
		if !found[op] {
			t.Fatalf("media read has no %s: %s", op, body)
		}
	}
	if tool.Encoder == nil || tool.Encoder.Token != "enc2" {
		t.Fatalf("encoder %+v, want enc2 of p2", tool.Encoder)
	}

	_, body = postJSON(t, srv.URL+"/api/tool", `{"group":"device"}`)
	tool = decodeBody(t, body).Tool
	ops := []string{}
	for _, item := range tool.Items {
		ops = append(ops, item.Operation)
	}
	if got := strings.Join(ops, ","); !strings.HasPrefix(got, "GetDeviceInformation,GetSystemDateAndTime,GetCapabilities") {
		t.Fatalf("device read %s", got)
	}
}

func TestShownURIDropsUserinfo(t *testing.T) {
	got := shownURI("http://admin:" + testPassword + "@192.0.2.1/snap.jpg?user=admin&pwd=" + testPassword)
	if strings.Contains(got, testPassword) || strings.Contains(got, "admin") {
		t.Fatalf("shown URI %q keeps a secret", got)
	}
}

// A generic section lists only the read-only Gets of its own service.
func TestServiceSectionReadsOnlyGets(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	cam.services = []string{nsDevice, nsMedia2, nsRec}
	a := newApp()
	a.dial = refuseDial(t)
	srv := testServer(t, a)
	connectTo(t, srv.URL, cam)

	_, body := postJSON(t, srv.URL+"/api/tool", `{"group":"service","namespace":"`+nsRec+`"}`)
	tool := decodeBody(t, body).Tool
	if tool == nil || tool.Error != "" || len(tool.Items) == 0 {
		t.Fatalf("service read: %s", body)
	}
	for _, item := range tool.Items {
		if !strings.HasPrefix(item.Operation, "Get") {
			t.Fatalf("service read ran %s", item.Operation)
		}
	}
	if paths := cam.pathsOf("GetRecordings"); len(paths) != 1 || paths[0] != "/onvif/other" {
		t.Fatalf("GetRecordings paths %v", paths)
	}
	if cam.count("GetRecordings") != 1 {
		t.Fatalf("GetRecordings sent %d times", cam.count("GetRecordings"))
	}
	if cam.count("GetDeviceInformation") != 1 {
		t.Fatal("the recording section called device Gets")
	}

	// A service the camera did not return is refused without a call.
	_, body = postJSON(t, srv.URL+"/api/tool", `{"group":"service","namespace":"http://www.onvif.org/ver10/replay/wsdl"}`)
	tool = decodeBody(t, body).Tool
	if tool == nil || !strings.Contains(tool.Error, "not bound") {
		t.Fatalf("unbound service read: %s", body)
	}
}
