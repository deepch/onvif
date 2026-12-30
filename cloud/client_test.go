package cloud

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCloudExchange(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/startDeviceSharing":
			if !strings.Contains(string(b), `"shareToken":"AQI="`) {
				t.Error(string(b))
			}
		case "POST /v1/deviceSharingCompleted":
			if !strings.Contains(string(b), `"devicePublicKey":"Aw=="`) {
				t.Error(string(b))
			}
		case "POST /v1/getAvailableFWImages":
			if string(b) != `{"model":"Cam"}` {
				t.Error(string(b))
			}
			fmt.Fprint(w, `["2.1"]`)
		case "GET /v1/Configuration-Renewal":
			fmt.Fprint(w, `{"storageUri":"https://storage.example/","user":{"token":"abc"},"expiresAt":"2099-01-01T00:00:00Z"}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	c := Client{server.URL + "/v1", server.Client()}
	ctx := t.Context()
	if e := c.StartDeviceSharing(ctx, []DeviceConfiguration{{[]byte{1, 2}, []string{"urn:uuid:a"}, []Uplink{}, []AuthorizationServer{}, []Policy{}}}); e != nil {
		t.Fatal(e)
	}
	if e := c.DeviceSharingCompleted(ctx, "token", []byte{3}); e != nil {
		t.Fatal(e)
	}
	if v, e := c.AvailableFWImages(ctx, "Cam"); e != nil || len(v) != 1 || v[0] != "2.1" {
		t.Fatal(e)
	}
	if v, e := c.RenewStorage(ctx); e != nil || v.User.Token != "abc" {
		t.Fatal(e)
	}
}
func TestCloudRejections(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{{307, ""}, {400, `{"error":"Invalid JWT"}`}, {200, "null"}, {200, strings.Repeat("x", 1<<20+1)}, {200, `{"storageUri":"https://bucket","expiresAt":"2000-01-01T00:00:00Z"}`}} {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/redirect" {
				t.Error("followed redirect")
			}
			w.Header().Set("Location", "/redirect")
			w.WriteHeader(tc.status)
			fmt.Fprint(w, tc.body)
		}))
		c := Client{server.URL, server.Client()}
		_, e := c.RenewStorage(t.Context())
		server.Close()
		if e == nil {
			t.Fatal("accepted invalid response")
		}
		var status *StatusError
		if tc.status != 200 && (!errors.As(e, &status) || status.Code != tc.status) {
			t.Fatal(e)
		}
	}
}
