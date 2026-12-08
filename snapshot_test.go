package onvif

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/deepch/onvif/internal/auth"
)

var pngHeader = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")

// stillCam serves /snap.png. It asks for HTTP Digest when digest is
// true, and otherwise for HTTP Basic.
type stillCam struct {
	srv    *httptest.Server
	digest bool
	body   []byte
	mu     sync.Mutex
	authz  []string
}

func newStillCam(t *testing.T, digest bool) *stillCam {
	t.Helper()
	c := &stillCam{digest: digest, body: pngHeader}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authz := r.Header.Get("Authorization")
		c.mu.Lock()
		c.authz = append(c.authz, authz)
		c.mu.Unlock()
		ok := false
		if c.digest {
			ok = strings.HasPrefix(authz, "Digest ") && getDigestMatches(authz)
		} else {
			user, pass, basic := r.BasicAuth()
			ok = basic && user == "admin" && pass == "secret"
		}
		if !ok {
			if c.digest {
				w.Header().Set("WWW-Authenticate", `Digest realm="cam", qop="auth", nonce="n1", algorithm=MD5`)
			} else {
				w.Header().Set("WWW-Authenticate", `Basic realm="cam"`)
			}
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(c.body)
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *stillCam) headers() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.authz...)
}

func openFor(t *testing.T, endpoint string, opts ...Option) *Session {
	t.Helper()
	s, err := Open(Config{Endpoint: endpoint + "/onvif/device_service", Username: "admin", Password: "secret"}, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestSnapshotDigest(t *testing.T) {
	cam := newStillCam(t, true)
	s := openFor(t, cam.srv.URL)
	image, kind, err := s.Snapshot(context.Background(), cam.srv.URL+"/snap.png")
	if err != nil {
		t.Fatal(err)
	}
	if kind != "image/png" || !bytes.Equal(image, pngHeader) {
		t.Fatalf("got %q %q", kind, image)
	}
	got := cam.headers()
	if got[0] != "" {
		t.Fatalf("first request carried credentials: %q", got[0])
	}
}

// A Basic-only camera over plain HTTP gets no cleartext password unless
// the caller asked for Basic.
func TestSnapshotNoBasicOverHTTP(t *testing.T) {
	cam := newStillCam(t, false)
	s := openFor(t, cam.srv.URL)
	_, _, err := s.Snapshot(context.Background(), cam.srv.URL+"/snap.png")
	if !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("err = %v", err)
	}
	for _, h := range cam.headers() {
		if strings.HasPrefix(h, "Basic ") {
			t.Fatalf("Basic sent over HTTP: %q", h)
		}
	}

	explicit := openFor(t, cam.srv.URL, WithAuth(AuthHTTPBasic))
	if _, _, err := explicit.Snapshot(context.Background(), cam.srv.URL+"/snap.png"); err != nil {
		t.Fatalf("explicit Basic: %v", err)
	}
}

func TestSnapshotCredentialsStayOnConfiguredHost(t *testing.T) {
	cam := newStillCam(t, true)
	u, _ := url.Parse(cam.srv.URL)
	s := openFor(t, "http://localhost:"+u.Port())
	_, _, err := s.Snapshot(context.Background(), cam.srv.URL+"/snap.png")
	if !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("err = %v", err)
	}
	for _, h := range cam.headers() {
		if h != "" {
			t.Fatalf("credentials went to another host: %q", h)
		}
	}

	// User information in the URI is for that URI.
	withUser := strings.Replace(cam.srv.URL, "http://", "http://admin:secret@", 1) + "/snap.png"
	if _, _, err := s.Snapshot(context.Background(), withUser); err != nil {
		t.Fatalf("userinfo: %v", err)
	}
}

func TestSnapshotLimits(t *testing.T) {
	cam := newStillCam(t, true)
	s := openFor(t, cam.srv.URL)
	big := make([]byte, SnapshotLimit+10)
	copy(big, pngHeader)
	cam.body = big
	if _, _, err := s.Snapshot(context.Background(), cam.srv.URL+"/snap.png"); !errors.Is(err, ErrSnapshotTooLarge) {
		t.Fatalf("large: %v", err)
	}
	if _, _, err := s.Snapshot(context.Background(), "ftp://camera/snap"); err == nil {
		t.Fatal("ftp URI accepted")
	}
}

func TestSnapshotNotImage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>login</html>"))
	}))
	defer srv.Close()
	s := openFor(t, srv.URL)
	if _, _, err := s.Snapshot(context.Background(), srv.URL+"/snap"); !errors.Is(err, ErrNotImage) {
		t.Fatalf("err = %v", err)
	}
}

func getDigestMatches(header string) bool {
	params, ok := digestParams(header)
	if !ok || params["username"] != "admin" || params["realm"] != "cam" || params["nonce"] != "n1" {
		return false
	}
	sum, err := auth.HTTPDigestResponse("MD5", "admin", "cam", "secret", "n1", params["nc"], params["cnonce"], "auth", http.MethodGet, params["uri"])
	return err == nil && params["response"] == sum
}
