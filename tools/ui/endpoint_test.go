package main

import (
	"net/url"
	"strings"
	"testing"
)

func TestDeviceEndpoint(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "", wantErr: true},
		{in: "   ", wantErr: true},
		{in: "10.1.2.3", want: "http://10.1.2.3/onvif/device_service"},
		{in: "10.1.2.3:8080", want: "http://10.1.2.3:8080/onvif/device_service"},
		{in: "cam.local", want: "http://cam.local/onvif/device_service"},
		{in: "fe80::1", want: "http://[fe80::1]/onvif/device_service"},
		{in: "http://10.1.2.3", want: "http://10.1.2.3"},
		{in: "https://cam.example/custom/device", want: "https://cam.example/custom/device"},
		{in: "http://10.1.2.3/onvif/device_service", want: "http://10.1.2.3/onvif/device_service"},
		{in: "ftp://10.1.2.3/onvif/device_service", wantErr: true},
		{in: "10.1.2.3/onvif/device_service", wantErr: true},
	}
	for _, test := range tests {
		got, err := deviceEndpoint(test.in)
		if test.wantErr {
			if err == nil {
				t.Fatalf("deviceEndpoint(%q) = %q, want error", test.in, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("deviceEndpoint(%q): %v", test.in, err)
		}
		if got != test.want {
			t.Fatalf("deviceEndpoint(%q) = %q, want %q", test.in, got, test.want)
		}
	}
}

func TestDialerURLAddsCredentialsOnlyWhenMissing(t *testing.T) {
	const password = "pw-9f3c2a"
	plain := "rtsp://10.0.0.8/live"
	got, err := dialerURL(plain, "admin", password)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain, password) {
		t.Fatal("display URI contains the password")
	}
	u, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	if u.User == nil || u.User.Username() != "admin" {
		t.Fatalf("dialer URL %q has no username", got)
	}
	pass, ok := u.User.Password()
	if !ok || pass != password {
		t.Fatalf("dialer URL lost the password")
	}
	if got == plain {
		t.Fatal("dialer URL was not updated")
	}

	same, err := dialerURL("rtsp://cam:already@10.0.0.8/live", "admin", password)
	if err != nil {
		t.Fatal(err)
	}
	if same != "rtsp://cam:already@10.0.0.8/live" {
		t.Fatalf("existing userinfo changed to %q", same)
	}

	anon, err := dialerURL(plain, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if anon != plain {
		t.Fatalf("anonymous dialer URL = %q", anon)
	}
}

func TestParseLoopback(t *testing.T) {
	got, err := parseLoopback("127.0.0.1:8787")
	if err != nil || got != "127.0.0.1:8787" {
		t.Fatalf("parseLoopback(127.0.0.1:8787) = %q, %v", got, err)
	}
	v6, err := parseLoopback("[::1]:8787")
	if err != nil || v6 != "[::1]:8787" {
		t.Fatalf("parseLoopback([::1]:8787) = %q, %v", v6, err)
	}
	for _, bad := range []string{"0.0.0.0:8787", "10.0.0.1:8787", "localhost:8787", ":8787", "127.0.0.1"} {
		if _, err := parseLoopback(bad); err == nil {
			t.Fatalf("parseLoopback(%q) succeeded", bad)
		}
	}
}

func TestCameraTrustAndDebug(t *testing.T) {
	if sameCamera("https://camera", "rtsp://other/live") {
		t.Fatal("cross-host playback")
	}
	for _, raw := range []string{"<Uri>rtsp://foo:secret@camera/live?token=secret</Uri>", "https://camera/path?ticket=secret"} {
		if strings.Contains(redactXML(raw, nil), "secret") {
			t.Fatal("URI leaked")
		}
	}
}
