package auth_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/deepch/onvif/internal/auth"
)

// The passwords in these tests are public fixtures from the UsernameToken
// profile examples and RFC 2617. They are not device secrets.

func TestPasswordDigestKnownVector(t *testing.T) {
	const (
		nonceB64 = "LKqI6G/AikKCQrN0zqZFlg=="
		created  = "2010-09-16T07:50:45Z"
		password = "userpassword"
		want     = "tuOSpGlFlIXsozq4HFNeeGeFLEI="
	)
	raw, err := base64.StdEncoding.DecodeString(nonceB64)
	if err != nil {
		t.Fatal(err)
	}
	if got := auth.PasswordDigest(raw, created, password); got != want {
		t.Fatalf("PasswordDigest = %s, want %s", got, want)
	}
	if got := auth.PasswordDigest([]byte(nonceB64), created, password); got == want {
		t.Fatal("digest of the base64 nonce text matched the raw-nonce vector")
	}
}

func TestHTTPDigestResponseRFC2617(t *testing.T) {
	// RFC 2617 section 3.5.
	got, err := auth.HTTPDigestResponse(
		"MD5",
		"Mufasa",
		"testrealm@host.com",
		"Circle Of Life",
		"dcd98b7102dd2f0e8b11d0f600bfb0c093",
		"00000001",
		"0a4f113b",
		"auth",
		"GET",
		"/dir/index.html",
	)
	if err != nil {
		t.Fatal(err)
	}
	const want = "6629fae49393a05397450978507c4ef1"
	if got != want {
		t.Fatalf("response = %s, want %s", got, want)
	}
}

func TestCreatedFollowsDeviceOffset(t *testing.T) {
	sample := time.Date(2020, 1, 2, 3, 4, 5, 0, time.FixedZone("L", 2*3600))
	device := time.Date(2020, 1, 2, 1, 5, 35, 0, time.UTC)
	const password = "userpassword"
	nonce := []byte{
		0x2c, 0xaa, 0x88, 0xe8, 0x6f, 0xc0, 0x8a, 0x42,
		0x82, 0x42, 0xb3, 0x74, 0xce, 0xa6, 0x45, 0x96,
	}
	var calls int
	clock := func() time.Time {
		calls++
		if calls == 1 {
			return sample
		}
		return sample.Add(time.Minute)
	}

	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("PasswordDigest request set Authorization")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		bodies = append(bodies, string(body))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(okEnvelope))
	}))
	defer srv.Close()

	client := auth.New("alice", password)
	if err := client.SetMode(auth.ModePasswordDigest); err != nil {
		t.Fatal(err)
	}
	client.SetClock(clock)
	client.SetDeviceTime(device, sample)
	client.SetRandom(&cycleReader{b: nonce})

	cases := []struct{ created, expires string }{
		{"2020-01-02T01:05:35Z", "2020-01-02T01:10:35Z"},
		{"2020-01-02T01:06:35Z", "2020-01-02T01:11:35Z"},
	}
	for i, want := range cases {
		resp, err := client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, envelopeWithHeader), true)
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		resp.Body.Close()
		body := bodies[i]
		security := elementText(t, body, "Security")
		token := elementText(t, security, "UsernameToken")
		stamp := elementText(t, security, "Timestamp")
		created := elementText(t, token, "Created")
		if created != want.created {
			t.Fatalf("UsernameToken Created = %s, want %s", created, want.created)
		}
		if got := elementText(t, stamp, "Created"); got != want.created {
			t.Fatalf("Timestamp Created = %s, want %s", got, want.created)
		}
		if got := elementText(t, stamp, "Expires"); got != want.expires {
			t.Fatalf("Timestamp Expires = %s, want %s", got, want.expires)
		}
		if !strings.Contains(body, `<Timestamp xmlns="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd">`) {
			t.Fatalf("Timestamp is not in the wsu namespace: %s", body)
		}
		if strings.Contains(token, "Expires") {
			t.Fatalf("UsernameToken carries Expires: %s", token)
		}
		raw, err := base64.StdEncoding.DecodeString(elementText(t, token, "Nonce"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(raw, nonce) {
			t.Fatalf("nonce = %x, want %x", raw, nonce)
		}
		got := elementText(t, token, "Password")
		wantDigest := auth.PasswordDigest(raw, created, password)
		if got != wantDigest {
			t.Fatalf("Password = %s, want digest of the UsernameToken Created string %s", got, wantDigest)
		}
		if !strings.Contains(body, "s:mustUnderstand=\"1\"") {
			t.Fatalf("security header missing mustUnderstand: %s", body)
		}
		if !strings.Contains(body, "urn:device") {
			t.Fatalf("existing header child was dropped: %s", body)
		}
	}
}

func TestHTTPDigestChallengePrefersMD5(t *testing.T) {
	const (
		user     = "Mufasa"
		password = "Circle Of Life"
		realm    = "testrealm@host.com"
		nonce    = "dcd98b7102dd2f0e8b11d0f600bfb0c093"
		opaque   = "5ccc069c403ebaf9f0171e9517f40e41"
		wantMD5  = "bfd55a53ca2682597ab18687816d88db"
		wantSHA  = "9e27a4006dc8ba3e88c5d73b178595758da53dc030d3f1c73c068527b520ee43"
	)
	cnonce := []byte{0x0a, 0x4f, 0x11, 0x3b, 0x0a, 0x4f, 0x11, 0x3b}
	original := envelopeWithHeader

	var requests []seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readBody(t, r)
		requests = append(requests, seen{authz: r.Header.Get("Authorization"), body: body})
		if len(requests) == 1 {
			w.Header().Set("WWW-Authenticate", `Digest realm="`+realm+`", qop="auth", nonce="`+nonce+`", algorithm=SHA-256, algorithm=MD5, opaque="`+opaque+`"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(okEnvelope))
	}))
	defer srv.Close()

	client := auth.New(user, password)
	if err := client.SetMode(auth.ModeHTTPDigest); err != nil {
		t.Fatal(err)
	}
	client.SetRandom(bytes.NewReader(cnonce))

	resp, err := client.Do(context.Background(), srv.Client(), newReq(t, http.MethodGet, srv.URL+"/dir/index.html", original), true)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want challenge then Authorization", len(requests))
	}
	if requests[0].authz != "" {
		t.Fatalf("probe Authorization = %q", requests[0].authz)
	}
	if strings.Contains(requests[0].body, "UsernameToken") {
		t.Fatalf("probe sent a UsernameToken: %s", requests[0].body)
	}
	authz := requests[1].authz
	if !strings.Contains(authz, "algorithm=MD5") {
		t.Fatalf("Authorization = %s, want algorithm=MD5", authz)
	}
	if strings.Contains(authz, "SHA-256") || strings.Contains(authz, wantSHA) {
		t.Fatalf("Authorization offered SHA-256: %s", authz)
	}
	if !strings.Contains(authz, `response="`+wantMD5+`"`) {
		t.Fatalf("Authorization = %s, want response %s", authz, wantMD5)
	}
	if strings.Contains(authz, password) {
		t.Fatalf("Authorization contains the password: %s", authz)
	}
	if strings.Contains(requests[1].body, "UsernameToken") || strings.Contains(requests[1].body, "PasswordDigest") {
		t.Fatalf("digest request also sent a UsernameToken: %s", requests[1].body)
	}
	if requests[1].body != original {
		t.Fatalf("digest body = %s, want the original envelope", requests[1].body)
	}
	if client.Remembered() != "" {
		t.Fatalf("fixed mode remembered %q", client.Remembered())
	}
}

func TestPasswordTextIsSeparate(t *testing.T) {
	const (
		user     = "a&b"
		password = `p&ss<w"ord`
	)
	var got seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = seen{authz: r.Header.Get("Authorization"), body: readBody(t, r)}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(okEnvelope))
	}))
	defer srv.Close()

	client := auth.New(user, password)
	if err := client.SetMode(auth.ModePasswordText); err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, envelopeWithHeader), true)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got.authz != "" {
		t.Fatalf("Authorization = %q", got.authz)
	}
	if !strings.Contains(got.body, "PasswordText") {
		t.Fatalf("body missing PasswordText: %s", got.body)
	}
	if strings.Contains(got.body, "PasswordDigest") || strings.Contains(got.body, "<Nonce") || strings.Contains(got.body, "<Timestamp") {
		t.Fatalf("PasswordText request carried digest material: %s", got.body)
	}
	if !strings.Contains(got.body, "a&amp;b") || !strings.Contains(got.body, "p&amp;ss&lt;w&#34;ord") {
		t.Fatalf("credentials were not escaped: %s", got.body)
	}
	if strings.Contains(got.body, password) {
		t.Fatalf("raw password was written into XML: %s", got.body)
	}
	if !strings.Contains(got.body, "urn:device") {
		t.Fatalf("existing header child was dropped: %s", got.body)
	}
}

func TestHTTPBasicIsSeparate(t *testing.T) {
	const (
		user     = "alice"
		password = "userpassword"
	)
	original := envelopeWithHeader
	var got seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = seen{authz: r.Header.Get("Authorization"), body: readBody(t, r)}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(okEnvelope))
	}))
	defer srv.Close()

	client := auth.New(user, password)
	if err := client.SetMode(auth.ModeHTTPBasic); err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, original), true)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
	if got.authz != want {
		t.Fatalf("Authorization = %q, want %q", got.authz, want)
	}
	if got.body != original {
		t.Fatalf("body changed: %s", got.body)
	}
	if strings.Contains(got.body, "UsernameToken") {
		t.Fatalf("Basic request sent a UsernameToken")
	}
}

func TestAutoLadderRemembersSuccess(t *testing.T) {
	const challenge = `Digest realm="camera", qop="auth", nonce="nonce-1", algorithm=SHA-256, algorithm=MD5`
	var kinds []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readBody(t, r)
		kind := classify(r.Header.Get("Authorization"), body)
		kinds = append(kinds, kind)
		if kind == "digest-and-token" {
			t.Errorf("one request carried Digest and a UsernameToken")
		}
		switch kind {
		case "password-digest":
			if r.Header.Get("Authorization") != "" {
				t.Errorf("PasswordDigest also set Authorization")
			}
			writeFault(w, http.StatusOK, "NotAuthorized")
		case "probe":
			w.Header().Set("WWW-Authenticate", challenge)
			w.WriteHeader(http.StatusUnauthorized)
		case "http-digest":
			authz := r.Header.Get("Authorization")
			if !strings.Contains(authz, "algorithm=MD5") || strings.Contains(authz, "SHA-256") {
				t.Errorf("Authorization = %s, want MD5 before SHA-256", authz)
			}
			if body != envelopeWithHeader {
				t.Errorf("digest body was rewritten")
			}
			w.WriteHeader(http.StatusUnauthorized)
		case "password-text":
			if r.Header.Get("Authorization") != "" {
				t.Errorf("PasswordText also set Authorization")
			}
			w.WriteHeader(http.StatusUnauthorized)
		case "http-basic":
			if strings.Contains(body, "UsernameToken") {
				t.Errorf("Basic request sent a UsernameToken")
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(okEnvelope))
		default:
			t.Errorf("unexpected request %q", kind)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	client := auth.New("alice", "userpassword")
	resp, err := client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, envelopeWithHeader), true)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	want := []string{"password-digest", "probe", "http-digest", "password-text", "http-basic"}
	if strings.Join(kinds, ",") != strings.Join(want, ",") {
		t.Fatalf("ladder = %v, want %v", kinds, want)
	}
	if client.Remembered() != auth.ModeHTTPBasic {
		t.Fatalf("Remembered = %q", client.Remembered())
	}

	resp, err = client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, envelopeWithHeader), true)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if strings.Join(kinds[len(want):], ",") != "http-basic" {
		t.Fatalf("second call = %v", kinds[len(want):])
	}
}

func TestHTTP401AdvancesAndDigestOmitsUsernameToken(t *testing.T) {
	const challenge = `Digest realm="camera", qop="auth", nonce="nonce-1", algorithm=SHA-256, algorithm=MD5`
	var kinds []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readBody(t, r)
		kind := classify(r.Header.Get("Authorization"), body)
		kinds = append(kinds, kind)
		switch kind {
		case "password-digest":
			w.Header().Set("WWW-Authenticate", challenge)
			w.WriteHeader(http.StatusUnauthorized)
		case "http-digest":
			if strings.Contains(body, "UsernameToken") {
				t.Errorf("digest request sent a UsernameToken")
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(okEnvelope))
		default:
			t.Errorf("unexpected request %q", kind)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	client := auth.New("alice", "userpassword")
	resp, err := client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, envelopeWithHeader), true)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if strings.Join(kinds, ",") != "password-digest,http-digest" {
		t.Fatalf("calls = %v", kinds)
	}
	if client.Remembered() != auth.ModeHTTPDigest {
		t.Fatalf("Remembered = %q", client.Remembered())
	}

	resp, err = client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, envelopeWithHeader), true)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if strings.Join(kinds[2:], ",") != "http-digest" {
		t.Fatalf("second call = %v", kinds[2:])
	}
}

func TestOtherFaultStopsTheLadder(t *testing.T) {
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		_ = readBody(t, r)
		writeFault(w, http.StatusInternalServerError, "ActionNotSupported")
	}))
	defer srv.Close()

	client := auth.New("alice", "userpassword")
	resp, err := client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, envelopeWithHeader), true)
	if err != nil {
		t.Fatal(err)
	}
	body := readResp(t, resp)
	if n != 1 {
		t.Fatalf("requests = %d, want 1", n)
	}
	if !strings.Contains(body, "ActionNotSupported") {
		t.Fatalf("body = %s", body)
	}
	if client.Remembered() != auth.ModePasswordDigest {
		t.Fatalf("Remembered = %q, want password-digest", client.Remembered())
	}
}

func TestNotAuthorizedOutsideFaultDoesNotAdvance(t *testing.T) {
	const body = `<?xml version="1.0" encoding="UTF-8"?>` +
		`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope">` +
		`<s:Body><Message>NotAuthorized is not a fault code</Message></s:Body>` +
		`</s:Envelope>`
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		_ = readBody(t, r)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	client := auth.New("alice", "userpassword")
	resp, err := client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, envelopeWithHeader), true)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if n != 1 {
		t.Fatalf("requests = %d, want 1", n)
	}
	if client.Remembered() != auth.ModePasswordDigest {
		t.Fatalf("Remembered = %q", client.Remembered())
	}
}

func TestLadderExhausted(t *testing.T) {
	var kinds []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readBody(t, r)
		kind := classify(r.Header.Get("Authorization"), body)
		kinds = append(kinds, kind)
		switch kind {
		case "password-digest":
			writeFault(w, http.StatusOK, "NotAuthorized")
		case "probe":
			w.Header().Set("WWW-Authenticate", `Digest realm="camera", nonce="n", qop="auth", algorithm=MD5`)
			w.WriteHeader(http.StatusUnauthorized)
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer srv.Close()

	client := auth.New("alice", "userpassword")
	resp, err := client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, envelopeWithHeader), true)
	if !errors.Is(err, auth.ErrNotAuthorized) {
		t.Fatalf("err = %v", err)
	}
	if resp == nil {
		t.Fatal("missing last response")
	}
	resp.Body.Close()
	want := "password-digest,probe,http-digest,password-text,http-basic"
	if strings.Join(kinds, ",") != want {
		t.Fatalf("ladder = %v", kinds)
	}
	if client.Remembered() != "" {
		t.Fatalf("Remembered = %q", client.Remembered())
	}
}

func TestRememberedModeFallsThroughOnce(t *testing.T) {
	var phase int
	var kinds []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readBody(t, r)
		kind := classify(r.Header.Get("Authorization"), body)
		kinds = append(kinds, kind)
		if phase == 0 {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(okEnvelope))
			return
		}
		switch kind {
		case "password-digest":
			w.WriteHeader(http.StatusUnauthorized)
		case "probe":
			w.Header().Set("WWW-Authenticate", `Digest realm="camera", nonce="n", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
		case "http-digest":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(okEnvelope))
		default:
			t.Errorf("fell through to %s", kind)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	client := auth.New("alice", "userpassword")
	resp, err := client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, envelopeWithHeader), true)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if client.Remembered() != auth.ModePasswordDigest {
		t.Fatalf("Remembered = %q", client.Remembered())
	}
	phase = 1
	resp, err = client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, envelopeWithHeader), true)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if strings.Join(kinds, ",") != "password-digest,password-digest,probe,http-digest" {
		t.Fatalf("calls = %v", kinds)
	}
	if client.Remembered() != auth.ModeHTTPDigest {
		t.Fatalf("Remembered = %q", client.Remembered())
	}
}

func TestDigestStaleNonceRetriesOnce(t *testing.T) {
	var nonces []string
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		body := readBody(t, r)
		if strings.Contains(body, "UsernameToken") {
			t.Errorf("digest exchange sent a UsernameToken")
		}
		authz := r.Header.Get("Authorization")
		if authz != "" {
			nonces = append(nonces, param(authz, "nonce"))
		}
		switch n {
		case 1:
			w.Header().Set("WWW-Authenticate", `Digest realm="camera", nonce="nonce-a", qop="auth", algorithm=MD5`)
			w.WriteHeader(http.StatusUnauthorized)
		case 2:
			w.Header().Set("WWW-Authenticate", `Digest realm="camera", nonce="nonce-b", qop="auth", algorithm=MD5, stale=true`)
			w.WriteHeader(http.StatusUnauthorized)
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(okEnvelope))
		}
	}))
	defer srv.Close()

	client := auth.New("alice", "userpassword")
	if err := client.SetMode(auth.ModeHTTPDigest); err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL+"/onvif/device_service", envelopeWithHeader), true)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if n != 3 {
		t.Fatalf("requests = %d, want probe, stale, retry", n)
	}
	if strings.Join(nonces, ",") != "nonce-a,nonce-b" {
		t.Fatalf("nonces = %v", nonces)
	}
}

func TestFixedModeDoesNotWalk(t *testing.T) {
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		body := readBody(t, r)
		if !strings.Contains(body, "PasswordText") {
			t.Errorf("body = %s", body)
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	client := auth.New("alice", "userpassword")
	if err := client.SetMode(auth.ModePasswordText); err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, envelopeWithHeader), true)
	if !errors.Is(err, auth.ErrNotAuthorized) {
		t.Fatalf("err = %v", err)
	}
	resp.Body.Close()
	if n != 1 {
		t.Fatalf("requests = %d, want 1", n)
	}
}

func TestUnknownMode(t *testing.T) {
	client := auth.New("alice", "userpassword")
	if err := client.SetMode("nope"); err == nil {
		t.Fatal("SetMode accepted an unknown mode")
	}
}

func TestTransportErrorStopsTheLadder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Close()

	client := auth.New("alice", "userpassword")
	_, err := client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, envelopeWithHeader), true)
	if err == nil || errors.Is(err, auth.ErrNotAuthorized) {
		t.Fatalf("err = %v", err)
	}
	if client.Remembered() != "" {
		t.Fatalf("Remembered = %q", client.Remembered())
	}
}

const envelopeWithHeader = `<?xml version="1.0" encoding="UTF-8"?>` +
	`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope">` +
	`<s:Header><wsa:To xmlns:wsa="http://www.w3.org/2005/08/addressing">urn:device</wsa:To></s:Header>` +
	`<s:Body><GetSystemDateAndTime xmlns="http://www.onvif.org/ver10/device/wsdl"/></s:Body>` +
	`</s:Envelope>`

const okEnvelope = `<?xml version="1.0" encoding="UTF-8"?>` +
	`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope">` +
	`<s:Body><ok/></s:Body></s:Envelope>`

type seen struct {
	authz string
	body  string
}

// exchange stands in for the SOAP encoder: it places the security block
// first in the SOAP header, as the encoder does.
type exchange struct {
	method, url, body string
}

func (e exchange) HTTP(ctx context.Context, security string) (*http.Request, error) {
	body := e.body
	if security != "" {
		body = strings.Replace(body, "<s:Header>", "<s:Header>"+security, 1)
	}
	req, err := http.NewRequestWithContext(ctx, e.method, e.url, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", `application/soap+xml; charset=utf-8`)
	return req, nil
}

func newReq(t *testing.T, method, url, body string) exchange {
	t.Helper()
	return exchange{method: method, url: url, body: body}
}

func readBody(t *testing.T, r *http.Request) string {
	t.Helper()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func readResp(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func writeFault(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`+
		`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope">`+
		`<s:Body><s:Fault><s:Code><s:Value>s:Sender</s:Value>`+
		`<s:Subcode><s:Value>ter:`+code+`</s:Value></s:Subcode>`+
		`</s:Code><s:Reason><s:Text xml:lang="en">Sender not Authorized</s:Text></s:Reason>`+
		`</s:Fault></s:Body></s:Envelope>`)
}

func classify(authz, body string) string {
	switch {
	case strings.HasPrefix(authz, "Digest ") && strings.Contains(body, "UsernameToken"):
		return "digest-and-token"
	case strings.HasPrefix(authz, "Digest "):
		return "http-digest"
	case strings.HasPrefix(authz, "Basic "):
		return "http-basic"
	case strings.Contains(body, "#PasswordDigest"):
		return "password-digest"
	case strings.Contains(body, "#PasswordText"):
		return "password-text"
	default:
		return "probe"
	}
}

func elementText(t *testing.T, body, local string) string {
	t.Helper()
	open := "<" + local
	i := strings.Index(body, open)
	if i < 0 {
		t.Fatalf("missing <%s> in %s", local, body)
	}
	gt := strings.IndexByte(body[i:], '>')
	if gt < 0 {
		t.Fatalf("missing end of <%s>", local)
	}
	start := i + gt + 1
	close := "</" + local + ">"
	j := strings.Index(body[start:], close)
	if j < 0 {
		t.Fatalf("missing </%s>", local)
	}
	return body[start : start+j]
}

func param(header, name string) string {
	key := name + `="`
	i := strings.Index(header, key)
	if i < 0 {
		return ""
	}
	rest := header[i+len(key):]
	j := strings.IndexByte(rest, '"')
	if j < 0 {
		return ""
	}
	return rest[:j]
}

type cycleReader struct {
	b []byte
	i int
}

func (c *cycleReader) Read(p []byte) (int, error) {
	if len(c.b) == 0 {
		return 0, io.EOF
	}
	for i := range p {
		p[i] = c.b[c.i%len(c.b)]
		c.i++
	}
	return len(p), nil
}

// A long poll such as PullMessages can hold its HTTP exchange for a
// minute. Another call to the same device must not wait for it.
func TestSlowCallDoesNotBlockAnother(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
		_, _ = io.WriteString(w, okEnvelope)
	}))
	defer srv.Close()
	defer close(release)

	client := auth.New("alice", "userpassword")
	slowDone := make(chan error, 1)
	go func() {
		resp, err := client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL+"/slow", envelopeWithHeader), true)
		if resp != nil {
			resp.Body.Close()
		}
		slowDone <- err
	}()
	// Let the slow call reach the server first.
	time.Sleep(100 * time.Millisecond)

	// The fast call runs on its own goroutine, so a client that waits for
	// the slow call fails here instead of hanging the test.
	fastDone := make(chan error, 1)
	go func() {
		resp, err := client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL+"/fast", envelopeWithHeader), true)
		if resp != nil {
			resp.Body.Close()
		}
		fastDone <- err
	}()
	select {
	case err := <-fastDone:
		if err != nil {
			t.Fatalf("fast call behind a slow one: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("fast call waited for the slow call to finish")
	}
	select {
	case err := <-slowDone:
		t.Fatalf("slow call ended early: %v", err)
	default:
	}
}

// Over plain HTTP the automatic ladder stops after the two modes that do
// not send the password in the clear.
func TestPlainHTTPNeverFallsToCleartext(t *testing.T) {
	var kinds []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kinds = append(kinds, classify(r.Header.Get("Authorization"), readBody(t, r)))
		w.Header().Set("WWW-Authenticate", `Digest realm="onvif", nonce="n1", qop="auth"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	client := auth.New("alice", "userpassword")
	resp, err := client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, envelopeWithHeader), false)
	if !errors.Is(err, auth.ErrNotAuthorized) {
		t.Fatalf("err = %v", err)
	}
	resp.Body.Close()
	for _, k := range kinds {
		if k == "password-text" || k == "http-basic" {
			t.Fatalf("cleartext mode %s over plain HTTP; sequence %v", k, kinds)
		}
	}
	if len(kinds) == 0 || kinds[0] != "password-digest" {
		t.Fatalf("sequence = %v", kinds)
	}
}

// PasswordText and HTTP Basic stay available over plain HTTP when the
// caller selects them.
func TestExplicitCleartextOverPlainHTTP(t *testing.T) {
	for _, mode := range []auth.Mode{auth.ModePasswordText, auth.ModeHTTPBasic} {
		var kind string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			kind = classify(r.Header.Get("Authorization"), readBody(t, r))
			_, _ = io.WriteString(w, okEnvelope)
		}))
		client := auth.New("alice", "userpassword")
		if err := client.SetMode(mode); err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, envelopeWithHeader), false)
		srv.Close()
		if err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		resp.Body.Close()
		if kind != string(mode) {
			t.Fatalf("%s: sent %s", mode, kind)
		}
	}
}

// A mode remembered while the device clock was unknown is dropped when
// the clock arrives, so the next call tries PasswordDigest again.
func TestFallbackClimbsBack(t *testing.T) {
	digestOK := false
	var kinds []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kind := classify(r.Header.Get("Authorization"), readBody(t, r))
		kinds = append(kinds, kind)
		switch kind {
		case "password-digest":
			if digestOK {
				_, _ = io.WriteString(w, okEnvelope)
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
		case "http-digest":
			_, _ = io.WriteString(w, okEnvelope)
		default:
			w.Header().Set("WWW-Authenticate", `Digest realm="onvif", nonce="n1", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer srv.Close()

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	client := auth.New("alice", "userpassword")
	client.SetClock(func() time.Time { return now })
	resp, err := client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, envelopeWithHeader), false)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if client.Remembered() != auth.ModeHTTPDigest {
		t.Fatalf("Remembered = %q", client.Remembered())
	}

	digestOK = true
	client.SetDeviceTime(now, now)
	kinds = nil
	resp, err = client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, envelopeWithHeader), false)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(kinds) != 1 || kinds[0] != "password-digest" || client.Remembered() != auth.ModePasswordDigest {
		t.Fatalf("after the clock: sequence %v, remembered %q", kinds, client.Remembered())
	}
}

// Without a new clock, a fallback mode is retried from the top after a
// while.
func TestFallbackClimbsBackAfterAWhile(t *testing.T) {
	digestOK := false
	var kinds []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kind := classify(r.Header.Get("Authorization"), readBody(t, r))
		kinds = append(kinds, kind)
		switch {
		case kind == "password-digest" && digestOK, kind == "http-digest":
			_, _ = io.WriteString(w, okEnvelope)
		default:
			w.Header().Set("WWW-Authenticate", `Digest realm="onvif", nonce="n1", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer srv.Close()

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	client := auth.New("alice", "userpassword")
	client.SetClock(func() time.Time { return now })
	do := func() {
		t.Helper()
		resp, err := client.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, envelopeWithHeader), false)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	do()
	digestOK = true
	kinds = nil
	do()
	if len(kinds) != 1 || kinds[0] != "http-digest" {
		t.Fatalf("within the window: %v", kinds)
	}
	now = now.Add(6 * time.Minute)
	kinds = nil
	do()
	if len(kinds) != 1 || kinds[0] != "password-digest" {
		t.Fatalf("after the window: %v", kinds)
	}
}
