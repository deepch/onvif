package auth_test

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deepch/onvif/internal/auth"
	"github.com/deepch/onvif/internal/soap"
)

func TestSetTimestamp(t *testing.T) {
	const password = "userpassword"
	nonce := []byte("0123456789abcdef")
	clock := func() time.Time { return time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC) }
	for _, tt := range []struct {
		name string
		set  *bool
		want bool
	}{
		{"default", nil, true},
		{"on", ptr(true), true},
		{"off", ptr(false), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var body string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body = readBody(t, r)
				_, _ = io.WriteString(w, okEnvelope)
			}))
			defer srv.Close()
			c := auth.New("alice", password)
			if err := c.SetMode(auth.ModePasswordDigest); err != nil {
				t.Fatal(err)
			}
			c.SetClock(clock)
			c.SetRandom(&cycleReader{b: nonce})
			if tt.set != nil {
				c.SetTimestamp(*tt.set)
			}
			resp, err := c.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, envelopeWithHeader), false)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			security := elementText(t, body, "Security")
			if got := strings.Contains(security, "<Timestamp"); got != tt.want {
				t.Fatalf("Timestamp present = %v, want %v: %s", got, tt.want, security)
			}
			if !tt.want && strings.Contains(security, "Expires") {
				t.Fatalf("Expires without a Timestamp: %s", security)
			}
			token := elementText(t, security, "UsernameToken")
			created := elementText(t, token, "Created")
			if created != "2020-01-02T03:04:05Z" {
				t.Fatalf("Created = %s", created)
			}
			raw, err := base64.StdEncoding.DecodeString(elementText(t, token, "Nonce"))
			if err != nil {
				t.Fatal(err)
			}
			if got, want := elementText(t, token, "Password"), auth.PasswordDigest(raw, created, password); got != want {
				t.Fatalf("Password = %s, want %s", got, want)
			}
		})
	}
}

// PasswordText carries no Created and no Timestamp, whatever SetTimestamp says.
func TestSetTimestampLeavesPasswordTextAlone(t *testing.T) {
	c := auth.New("alice", "pw")
	c.SetTimestamp(true)
	h, err := c.SecurityHeader(false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(h, "Timestamp") || strings.Contains(h, "Created") {
		t.Fatalf("PasswordText header = %s", h)
	}
}

func ptr[T any](v T) *T { return &v }

// padded is okEnvelope padded with spaces before the Envelope end tag to
// exactly n bytes.
func padded(t *testing.T, n int) string {
	t.Helper()
	const end = "</s:Envelope>"
	i := strings.LastIndex(okEnvelope, end)
	if i < 0 || n < len(okEnvelope) {
		t.Fatalf("cannot pad okEnvelope to %d bytes", n)
	}
	return okEnvelope[:i] + strings.Repeat(" ", n-len(okEnvelope)) + okEnvelope[i:]
}

func TestSetMaxResponseBytes(t *testing.T) {
	const limit = 1024
	for _, tt := range []struct {
		name    string
		mode    auth.Mode
		limit   int64
		size    int
		status  int
		wantErr error
		wantLen int
	}{
		{"digest at the limit", auth.ModePasswordDigest, limit, limit, 200, nil, limit},
		{"digest over the limit", auth.ModePasswordDigest, limit, limit + 1, 200, soap.ErrResponseTooLarge, 0},
		{"basic over the limit", auth.ModeHTTPBasic, limit, limit + 1, 200, soap.ErrResponseTooLarge, 0},
		{"http digest over the limit", auth.ModeHTTPDigest, limit, limit + 1, 200, soap.ErrResponseTooLarge, 0},
		{"default limit, at it", auth.ModePasswordDigest, 0, soap.DefaultMaxResponseBytes, 200, nil, soap.DefaultMaxResponseBytes},
		{"default limit, over it", auth.ModePasswordDigest, -1, soap.DefaultMaxResponseBytes + 1, 200, soap.ErrResponseTooLarge, 0},
		{"error status over the limit keeps the status", auth.ModePasswordDigest, limit, limit + 1, 500, nil, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			doc := padded(t, tt.size)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, doc)
			}))
			defer srv.Close()
			c := auth.New("alice", "pw")
			if err := c.SetMode(tt.mode); err != nil {
				t.Fatal(err)
			}
			c.SetMaxResponseBytes(tt.limit)
			resp, err := c.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, envelopeWithHeader), true)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) || resp != nil {
					t.Fatalf("resp = %v, err = %v", resp, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tt.status {
				t.Fatalf("status = %d", resp.StatusCode)
			}
			if tt.status >= 400 {
				// The dropped body reads as the limit error, not as an
				// empty body.
				defer resp.Body.Close()
				if b, err := io.ReadAll(resp.Body); len(b) != 0 || !errors.Is(err, soap.ErrResponseTooLarge) {
					t.Fatalf("dropped body read %d bytes, err = %v", len(b), err)
				}
				return
			}
			if got := len(readResp(t, resp)); got != tt.wantLen {
				t.Fatalf("body is %d bytes, want %d", got, tt.wantLen)
			}
		})
	}
}

// An oversized HTTP 401 moves the ladder on; it is not a hard error.
func TestOversizedUnauthorizedAdvancesTheLadder(t *testing.T) {
	var mu sync.Mutex
	var kinds []string
	big := strings.Repeat("x", 4096)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readBody(t, r)
		mu.Lock()
		kinds = append(kinds, classify(r.Header.Get("Authorization"), body))
		mu.Unlock()
		if strings.Contains(body, "PasswordDigest") {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, big)
			return
		}
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("WWW-Authenticate", `Digest realm="r", nonce="n", qop="auth", algorithm=MD5`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, okEnvelope)
	}))
	defer srv.Close()
	c := auth.New("alice", "pw")
	c.SetMaxResponseBytes(1024)
	resp, err := c.Do(context.Background(), srv.Client(), newReq(t, http.MethodPost, srv.URL, envelopeWithHeader), false)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if c.Remembered() != auth.ModeHTTPDigest {
		t.Fatalf("remembered %q, requests %v", c.Remembered(), kinds)
	}
}
