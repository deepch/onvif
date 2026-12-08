package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fullTestApp connects a new app to cam and writes its report under a
// test directory, never to /tmp/onvif-camera-report.txt.
func fullTestApp(t *testing.T, cam *fakeCam) (*app, string, string) {
	t.Helper()
	a := newApp()
	a.dial = refuseDial(t)
	a.reportPath = filepath.Join(t.TempDir(), reportName)
	srv := testServer(t, a)
	connectTo(t, srv.URL, cam)
	return a, srv.URL, a.reportPath
}

func getText(t *testing.T, url string) (int, string, string) {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, res.Header.Get("Content-Type"), string(b)
}

func TestFullTestReportsOKAndFault(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	cam.password = testPassword
	cam.fault("GetScopes", "Scopes are not supported for admin:"+testPassword+" rtsp://admin:"+testPassword+"@192.0.2.10/main")
	a, url, path := fullTestApp(t, cam)

	res, body := postJSON(t, url+"/api/fulltest", `{}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d body %s", res.StatusCode, body)
	}
	if strings.Contains(string(body), testPassword) {
		t.Fatalf("password in full test answer: %s", body)
	}
	var view fullView
	if err := json.Unmarshal(body, &view); err != nil {
		t.Fatal(err)
	}
	if view.Running || view.Error != "" || view.Planned == 0 || view.Done != view.Planned {
		t.Fatalf("view %+v", view)
	}
	if view.OK == 0 || view.Faults == 0 || view.OK+view.Faults+view.Skipped != view.Planned {
		t.Fatalf("counts %+v", view)
	}

	status, ctype, report := getText(t, url+"/api/report")
	if status != http.StatusOK || !strings.HasPrefix(ctype, "text/plain") {
		t.Fatalf("report status %d type %q", status, ctype)
	}
	if report != view.Report {
		t.Fatal("GET /api/report differs from the run's report")
	}
	file, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(file) != report {
		t.Fatal("report file differs from GET /api/report")
	}
	for name, text := range map[string]string{"report": report, "file": string(file)} {
		if strings.Contains(text, testPassword) || strings.Contains(text, "rtsp://admin") {
			t.Fatalf("password or RTSP userinfo in %s:\n%s", name, text)
		}
	}

	host := strings.TrimPrefix(cam.srv.URL, "http://")
	for _, want := range []string{
		"Camera: " + host + "\n",
		"Time: ",
		"OK: " + itoa(view.OK) + "  Fault: " + itoa(view.Faults) + "  Skipped: " + itoa(view.Skipped),
	} {
		if !strings.Contains(report, want) {
			t.Fatalf("report header lacks %q:\n%s", want, report)
		}
	}
	okLine := lineWith(report, "GetDeviceInformation  device  ")
	if !strings.HasSuffix(okLine, "  OK") {
		t.Fatalf("GetDeviceInformation line %q", okLine)
	}
	faultLine := lineWith(report, "GetScopes  device  ")
	if !strings.Contains(faultLine, "FAULT: ") || !strings.Contains(faultLine, "Scopes are not supported") || !strings.Contains(faultLine, "rtsp://REDACTED@") {
		t.Fatalf("GetScopes line %q", faultLine)
	}
	if strings.Index(report, faultLine) > strings.Index(report, okLine) {
		t.Fatal("faults do not come before OKs")
	}
	if len(view.FaultLines) != view.Faults || view.FaultLines[0] == "" {
		t.Fatalf("fault lines %v", view.FaultLines)
	}

	// The walk went on after the fault: calls planned after GetScopes ran.
	if cam.count("GetScopes") != 1 || cam.count("GetUsers") != 1 {
		t.Fatalf("GetScopes %d GetUsers %d", cam.count("GetScopes"), cam.count("GetUsers"))
	}
	// Token calls used tokens from answers earlier in the same walk.
	if body := cam.lastBody("GetPresets"); !strings.Contains(body, ">p1<") {
		t.Fatalf("GetPresets did not use the first profile: %s", body)
	}
	if body := cam.lastBody("GetNode"); !strings.Contains(body, ">node1<") {
		t.Fatalf("GetNode did not use the PTZ node: %s", body)
	}
	// Media is not bound by the fake, so its Gets are not planned.
	if strings.Contains(report, "  media  ") {
		t.Fatalf("an unbound service was called:\n%s", report)
	}
	// Nothing but Get was sent.
	cam.mu.Lock()
	for op := range cam.calls {
		if !readOnly(op) {
			t.Errorf("full test sent %s", op)
		}
	}
	cam.mu.Unlock()
	_ = a
}

func TestFullTestCancelStopsWalk(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	cam.password = testPassword
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	next := cam.srv.Config.Handler
	cam.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		if opName(body) == "GetHostname" {
			cancel()
			// Give the program time to see the closed request.
			time.Sleep(300 * time.Millisecond)
		}
		next.ServeHTTP(w, r)
	})
	a, url, path := fullTestApp(t, cam)

	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, url+"/api/fulltest", strings.NewReader(`{}`))
	if res, err := http.DefaultClient.Do(req); err == nil {
		res.Body.Close()
	}
	deadline := time.Now().Add(10 * time.Second)
	for a.full.view().Running || a.full.view().Report == "" {
		if time.Now().After(deadline) {
			t.Fatal("full test did not stop")
		}
		time.Sleep(10 * time.Millisecond)
	}
	view := a.full.view()
	if view.Done >= view.Planned || !strings.Contains(view.Report, "Cancelled after ") {
		t.Fatalf("walk was not stopped: %d of %d\n%s", view.Done, view.Planned, view.Report)
	}
	// ptz comes after device in the plan.
	if cam.count("GetNodes") != 0 {
		t.Fatal("a call after the cancel was sent")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("cancelled run left no report: %v", err)
	}
}

func TestFullTestNeedsSession(t *testing.T) {
	a := newApp()
	a.reportPath = filepath.Join(t.TempDir(), reportName)
	srv := testServer(t, a)
	res, _ := postJSON(t, srv.URL+"/api/fulltest", `{}`)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("status %d", res.StatusCode)
	}
	if status, _, _ := getText(t, srv.URL+"/api/report"); status != http.StatusNotFound {
		t.Fatalf("report status %d", status)
	}
}

// Every operation in the table is a Get and none changes the device.
func TestFullOpsAreReadOnly(t *testing.T) {
	if len(fullOps) < 100 {
		t.Fatalf("only %d operations", len(fullOps))
	}
	for _, op := range fullOps {
		if !strings.HasPrefix(op.name, "Get") {
			t.Errorf("%s.%s is not a Get", op.service, op.name)
		}
		if op.skip == "" && op.call == nil {
			t.Errorf("%s.%s has no call", op.service, op.name)
		}
	}
	for _, name := range []string{"SetVideoEncoderConfiguration", "CreateProfile", "DeleteProfile", "RemovePreset", "AddScopes", "StartRecording", "StopRecording", "SendAuxiliaryCommand", "PullMessages", "Seek", "GotoPreset", "Move", "UpgradeSystemFirmware", "RestoreSystem", "Unsubscribe", "SystemReboot", "SetSystemFactoryDefault", "GetMessages"} {
		if readOnly(name) {
			t.Errorf("%s is treated as read only", name)
		}
	}
	plan := planFull(fullOps, map[string]bool{strings.ToLower("http://www.onvif.org/ver10/deviceIO/wsdl"): true})
	var deviceio, device bool
	for _, op := range plan {
		deviceio = deviceio || op.service == "deviceio"
		device = device || op.service == "device"
	}
	if !deviceio || !device {
		t.Fatalf("plan lacks deviceio %v or device %v", deviceio, device)
	}
}

func TestReportTextRedacts(t *testing.T) {
	in := "bad\n<wsse:Password Type=\"#PasswordText\">s3cret</wsse:Password> rtsp://u:p@h/x s3cret"
	out := reportText(in, "s3cret")
	if strings.Contains(out, "s3cret") || strings.Contains(out, "u:p@") || strings.Contains(out, "\n") {
		t.Fatalf("redact %q", out)
	}
}

func lineWith(text, prefix string) string {
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, prefix) {
			return l
		}
	}
	return ""
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestPageHasFullTest(t *testing.T) {
	page, err := pageFS.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(page)
	for _, needle := range []string{`"Testing… "`, `"/api/fulltest"`, `"/api/report"`} {
		if !strings.Contains(s, needle) {
			t.Fatalf("page missing %s", needle)
		}
	}
	// Full test lives inside Debug, which every camera has.
	ws, err := renderWorkspace(buildPlan(nil))
	if err != nil {
		t.Fatal(err)
	}
	w := string(ws)
	debug := w[strings.Index(w, `id="pane-debug"`):]
	for _, needle := range []string{`id="full-test"`, `>Full test</button>`, `id="full-copy"`, `id="full-faults"`, `id="full-counts"`, `id="debug-log"`} {
		if !strings.Contains(debug, needle) {
			t.Fatalf("Debug missing %s", needle)
		}
	}
	if strings.Contains(w[:strings.Index(w, `id="pane-debug"`)], `id="full-test"`) {
		t.Fatal("Full test is outside Debug")
	}
}
