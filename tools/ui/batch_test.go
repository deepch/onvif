package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"testing"
	"time"
)

func batchFixtures(t *testing.T) (*app, string, *fakeCam, *fakeCam) {
	t.Helper()
	var cameras []*fakeCam
	for _, serial := range []string{"cam1", "cam2"} {
		p := twoProfiles()[0]
		p.URI = ""
		c := newFakeCam(t, p)
		c.serial = serial
		c.services = []string{nsDevice, nsMedia2, nsImg}
		cameras = append(cameras, c)
	}
	a := newApp()
	a.dial = refuseDial(t)
	srv := testServer(t, a)
	return a, srv.URL, cameras[0], cameras[1]
}
func TestBatchPreflightAndCommit(t *testing.T) {
	a, url, c1, c2 := batchFixtures(t)
	var owner string
	call := func(req batchRequest, status int) string {
		t.Helper()
		req.Owner = owner
		b, _ := json.Marshal(req)
		res, body := postJSON(t, url+"/api/batch", string(b))
		if res.StatusCode != status {
			t.Fatalf("%d %s", res.StatusCode, body)
		}
		var out struct{ ID, Owner string }
		if e := json.Unmarshal(body, &out); e != nil {
			t.Fatal(e)
		}
		if out.Owner != "" {
			owner = out.Owner
		}
		return out.ID
	}
	for i, c := range []*fakeCam{c1, c2} {
		connectTo(t, url, c)
		add := batchRequest{Action: "add", Generation: uint64(i + 1), Profile: profileView{Token: "p1", Service: nsMedia2}}
		call(add, 200)
		call(add, 409)
	}
	preview := batchRequest{Action: "preview", Field: "Brightness", Value: ptr(40.0)}
	apply := batchRequest{Action: "apply", ID: call(preview, 200)}
	call(apply, 409)
	apply.Confirm = true
	apply.ID = call(preview, 200)
	c2.mu.Lock()
	c2.brightness = 27
	c2.mu.Unlock()
	call(apply, 409)
	apply.ID = call(preview, 200)
	a.connectMu.Lock()
	a.batch.preview.expires = time.Now().Add(-time.Minute)
	a.connectMu.Unlock()
	call(apply, 409)
	if c1.count("SetImagingSettings")+c2.count("SetImagingSettings") != 0 {
		t.Fatal("unconfirmed or stale write")
	}
	apply.ID = call(preview, 200)
	call(apply, 200)
	call(apply, 409)
	for _, c := range []*fakeCam{c1, c2} {
		if c.count("SetImagingSettings") != 1 {
			t.Fatal("wrong write count")
		}
	}
	c1.fault("SetImagingSettings", "refused")
	preview.Value = ptr(42.0)
	apply.ID = call(preview, 200)
	call(apply, 200)
	if c2.count("SetImagingSettings") != 1 {
		t.Fatal("continued after error")
	}
	call(batchRequest{Action: "clear"}, 200)
}
func TestBatchBrowser(t *testing.T) {
	if os.Getenv("CODEC_FIXTURES") == "" {
		t.Skip("requires Playwright")
	}
	_, url, c1, c2 := batchFixtures(t)
	b, e := exec.CommandContext(t.Context(), "node", "testdata/batch.cjs", url, c1.endpoint(), c2.endpoint()).CombinedOutput()
	if e != nil {
		t.Fatal(e, string(b))
	}
	if c1.count("SetVideoEncoderConfiguration") != 0 || c2.count("SetVideoEncoderConfiguration") != 1 {
		t.Fatal("wrong encoder target or count")
	}
	if c1.count("SetImagingSettings") != 1 || c2.count("SetImagingSettings") != 1 {
		t.Fatal("expected one write per camera")
	}
}
