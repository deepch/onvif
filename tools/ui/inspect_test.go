package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestInspectConfirmation(t *testing.T) {
	c := newFakeCam(t, twoProfiles()...)
	c.services = []string{nsDevice, nsMedia2, nsImg}
	a := newApp()
	defer a.close()
	srv := testServer(t, a)
	connectTo(t, srv.URL, c)
	request := `{"action":"image","generation":1,"confirm":true,"field":"Brightness","value":35,"profiles":[{"token":"p1","service":"http://www.onvif.org/ver20/media/wsdl"},{"token":"p2","service":"http://www.onvif.org/ver20/media/wsdl"}]}`
	for _, bad := range []string{strings.Replace(request, "true", "false", 1), strings.Replace(request, "35", "135", 1), strings.Replace(request, "1,", "0,", 1)} {
		res, _ := postJSON(t, srv.URL+"/api/inspect", bad)
		if res.StatusCode < 400 || c.count("SetImagingSettings") != 0 {
			t.Fatal("unverified write")
		}
	}
	res, b := postJSON(t, srv.URL+"/api/inspect", request)
	if res.StatusCode != 200 || c.count("SetImagingSettings") != 1 {
		t.Fatalf("%d %s", res.StatusCode, b)
	}
}

func TestSessionTLSIsolation(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) }))
	defer server.Close()
	strict := wire.client(false)
	defer strict.CloseIdleConnections()
	relaxed := wire.client(true)
	defer relaxed.CloseIdleConnections()
	if resp, e := relaxed.Get(server.URL); e != nil {
		t.Fatal(e)
	} else {
		resp.Body.Close()
	}
	if resp, e := strict.Get(server.URL); e == nil {
		resp.Body.Close()
		t.Fatal("strict client accepted untrusted certificate")
	}
}
