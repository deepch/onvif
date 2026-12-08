package main

import (
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// quickPost fails the test when the program does not answer within
// limit, so a request stuck behind a slow camera call fails instead of
// hanging the run.
func quickPost(t *testing.T, url, body string, limit time.Duration) (int, string) {
	t.Helper()
	client := &http.Client{Timeout: limit}
	start := time.Now()
	res, err := client.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST %s did not answer within %s: %v", url, limit, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if strings.Contains(string(b), testPassword) {
		t.Fatalf("password leaked: %s", b)
	}
	t.Logf("POST %s answered %d in %s", url, res.StatusCode, time.Since(start).Round(time.Millisecond))
	return res.StatusCode, string(b)
}

// slowPullApp connects a camera whose PullMessages then waits the whole
// long poll, as the event service of a real camera does when nothing
// happens. Every later call is sent while that pull is open.
func slowPullApp(t *testing.T) (*fakeCam, *app, string, *recordDial) {
	t.Helper()
	cam := newFakeCam(t, twoProfiles()...)
	cam.services = []string{nsDevice, nsMedia2, nsPTZ, nsEvents}
	// Like the real camera, every call but the clock read needs a login,
	// so each call goes through the session's authentication client.
	cam.loginOnly = true
	a := fastEvents(newApp())
	dialer := &recordDial{}
	a.dial = dialer.dial
	srv := testServer(t, a)
	connectTo(t, srv.URL, cam)
	cam.holdPulls(t)
	waitFor(t, "a held PullMessages", func() bool { return cam.heldPulls() > 0 })
	t.Cleanup(a.close)
	return cam, a, srv.URL, dialer
}

// Play after a profile change asks for the stream URI and dials. Before
// the fix the camera call waited for the open PullMessages, and the
// picture stayed frozen for up to a minute.
func TestPlaybackIsNotStalledBySlowONVIFCall(t *testing.T) {
	cam, _, url, dialer := slowPullApp(t)
	before := len(dialer.list())

	status, body := quickPost(t, url+"/api/stream", `{"token":"p2","service":"http://www.onvif.org/ver20/media/wsdl"}`, 3*time.Second)
	if status != http.StatusOK || !strings.Contains(body, "192.0.2.10/sub") {
		t.Fatalf("stream %d %s", status, body)
	}

	client := &http.Client{Timeout: 3 * time.Second}
	res, err := client.Get(url + "/api/mse")
	if err != nil {
		t.Fatalf("play did not answer: %v", err)
	}
	res.Body.Close()
	if got := dialer.list(); len(got) != before+1 || !strings.Contains(got[len(got)-1], "192.0.2.10/sub") {
		t.Fatalf("dial targets %v", got)
	}
	if cam.heldPulls() == 0 {
		t.Fatal("the slow pull was not open during the test")
	}
}

// A media read is another camera call that used to wait for the pull.
func TestMediaReadIsNotStalledBySlowPull(t *testing.T) {
	_, _, url, _ := slowPullApp(t)
	status, body := quickPost(t, url+"/api/tool", `{"group":"media","token":"p1","service":"http://www.onvif.org/ver20/media/wsdl"}`, 3*time.Second)
	if status != http.StatusOK || !strings.Contains(body, "GetVideoEncoderConfigurations") {
		t.Fatalf("media %d %s", status, body)
	}
}

// A pad press right after connect moves the camera. Before the fix it
// was refused until the PTZ tab was read, and the refusal never reached
// the call log, so no PTZ operation appeared at all.
func TestPTZPadPressSendsMove(t *testing.T) {
	cam, _, url, _ := slowPullApp(t)

	status, body := quickPost(t, url+"/api/ptz", `{"token":"p1","service":"http://www.onvif.org/ver20/media/wsdl","command":"left"}`, 3*time.Second)
	if status != http.StatusOK {
		t.Fatalf("move %d %s", status, body)
	}
	if n := cam.count("ContinuousMove"); n != 1 {
		t.Fatalf("ContinuousMove sent %d times", n)
	}
	move := cam.lastBody("ContinuousMove")
	if !strings.Contains(move, `x="-0.5"`) || !strings.Contains(move, ">p1<") {
		t.Fatalf("move body %s", move)
	}
	// A pan-only move sets only x. It must not carry a zoom.
	if strings.Contains(move, "Zoom") {
		t.Fatalf("pan move carries a zoom: %s", move)
	}
	if paths := cam.pathsOf("ContinuousMove"); len(paths) != 1 || paths[0] != "/onvif/ptz" {
		t.Fatalf("move went to %v", paths)
	}
	if !strings.Contains(body, `"operation":"ContinuousMove"`) {
		t.Fatalf("move is not in the call log: %s", body)
	}

	status, body = quickPost(t, url+"/api/ptz", `{"token":"p1","service":"http://www.onvif.org/ver20/media/wsdl","command":"stop"}`, 3*time.Second)
	if status != http.StatusOK || cam.count("Stop") != 1 {
		t.Fatalf("stop %d %s", status, body)
	}
}

// A refused press is written to the call log with its reason.
func TestPTZRefusalIsLogged(t *testing.T) {
	cam := newFakeCam(t, twoProfiles()...)
	a := newApp()
	a.dial = refuseDial(t)
	srv := testServer(t, a)
	connectTo(t, srv.URL, cam)

	status, body := quickPost(t, srv.URL+"/api/ptz", `{"token":"p2","service":"http://www.onvif.org/ver20/media/wsdl","command":"up"}`, 3*time.Second)
	if status != http.StatusConflict {
		t.Fatalf("status %d %s", status, body)
	}
	if !strings.Contains(body, `"operation":"ContinuousMove"`) || !strings.Contains(body, errNoPTZ.Error()) {
		t.Fatalf("refusal is not in the log: %s", body)
	}
	if cam.count("ContinuousMove") != 0 {
		t.Fatal("a profile without PTZ was moved")
	}
}

// The page keeps the playhead inside the buffered media. The first
// fragment from the camera starts after time 0, and a playhead left at 0
// showed one frame and froze. The pad sends a move on press and Stop on
// release, and shows the answer on the picture.
func TestPageKeepsLiveEdgeAndPadMoves(t *testing.T) {
	raw, err := os.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	page := string(raw)
	for _, needle := range []string{
		`function keepLive()`,
		`video.currentTime = Math.max(start, end - LIVE_LAG_SEEK)`,
		`sourceBuffer.addEventListener("updateend", bufferUpdated)`,
		`sourceBuffer.remove(start, cut)`,
		`err.name === "QuotaExceededError"`,
		`button.addEventListener("pointerdown"`,
		`button.addEventListener("pointerup", ptzRelease)`,
		`queuePTZ("stop", "Stop")`,
		`post("/api/ptz", { token: profile.token, service: profile.service, command: command })`,
		`var note = el("ptz-note")`,
	} {
		if !strings.Contains(page, needle) {
			t.Errorf("page is missing %q", needle)
		}
	}
	if strings.Contains(page, `sourceBuffer.addEventListener("updateend", drain)`) {
		t.Error("updateend still only drains, so the playhead is never moved to the buffered media")
	}
}
