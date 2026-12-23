package onvif

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/deepch/onvif/internal/auth"
	"github.com/deepch/onvif/internal/soap"
)

// SnapshotLimit is the largest image Snapshot reads, in bytes.
const SnapshotLimit = 8 << 20

var (
	// ErrNotImage is returned by Snapshot when the answer is not an
	// image.
	ErrNotImage = errors.New("onvif: snapshot is not an image")

	// ErrSnapshotTooLarge is returned by Snapshot when the image is
	// larger than SnapshotLimit.
	ErrSnapshotTooLarge = errors.New("onvif: snapshot is larger than the limit")
)

// Snapshot downloads the still image at uri, such as the answer of a
// media GetSnapshotUri call. It returns the image and its media type.
//
// The request goes without credentials first. When the camera answers
// HTTP 401, Snapshot retries with HTTP Digest. HTTP Basic is tried only
// over HTTPS, or when the session was opened with WithAuth(AuthHTTPBasic).
// The session credentials go only to the scheme and host of the device
// endpoint or of a WithXAddr address; user information in uri is used
// for uri itself. A redirect to another scheme or host is not followed.
//
// The context and the session timeout bound the whole download. Close
// cancels it.
func (s *Session) Snapshot(ctx context.Context, uri string) ([]byte, string, error) {
	if s == nil || s.raw == nil {
		return nil, "", errors.New("onvif: session is not open")
	}
	if ctx == nil {
		return nil, "", errors.New("onvif: nil context")
	}
	if s.isClosed() {
		return nil, "", ErrClosed
	}
	if strings.TrimSpace(uri) == "" {
		return nil, "", ErrEmptySnapshotURI
	}
	u, err := url.Parse(strings.TrimSpace(uri))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, "", ErrInvalidSnapshotURI
	}
	if !s.allowed(u) {
		return nil, "", ErrDestination
	}
	username, password, haveCreds := s.username, s.password, s.auth != nil && s.trustedURL(u)
	if u.User != nil {
		username = u.User.Username()
		password, _ = u.User.Password()
		haveCreds = true
		u.User = nil
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.timeout)
		defer cancel()
	}
	ctx, stop := s.link(ctx)
	defer stop()

	limit := s.snapshotLimit
	if limit <= 0 || limit > SnapshotLimit {
		limit = SnapshotLimit
	}
	client := *s.raw
	client.Transport = limitedTransport{limit: limit, next: s.raw.Transport}
	get := getExchange{url: u.String()}

	req, err := get.HTTP(ctx, "")
	if err != nil {
		return nil, "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", s.closedErr(err)
	}
	if resp.StatusCode == http.StatusUnauthorized && haveCreds {
		resp.Body.Close()
		resp = nil
		for _, mode := range s.snapshotModes(u) {
			c := auth.New(username, password)
			if err := c.SetMode(mode); err != nil {
				return nil, "", err
			}
			// limitedTransport already stops one byte past the
			// image limit; the size check below reports it.
			c.SetMaxResponseBytes(limit + 1)
			got, err := c.Do(ctx, &client, get, strings.EqualFold(u.Scheme, "https"))
			if err != nil && !errors.Is(err, auth.ErrNotAuthorized) {
				if got != nil {
					got.Body.Close()
				}
				return nil, "", s.closedErr(err)
			}
			if resp != nil {
				resp.Body.Close()
			}
			resp = got
			if resp != nil && resp.StatusCode != http.StatusUnauthorized {
				break
			}
		}
		if resp == nil {
			return nil, "", fmt.Errorf("onvif: snapshot: %w", ErrNotAuthorized)
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("onvif: snapshot: %w", &soap.StatusError{StatusCode: resp.StatusCode})
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, "", s.closedErr(err)
	}
	if int64(len(body)) > limit {
		return nil, "", ErrSnapshotTooLarge
	}
	kind := imageType(resp.Header.Get("Content-Type"), body)
	if kind == "" {
		return nil, "", ErrNotImage
	}
	return body, kind, nil
}

// snapshotModes is the HTTP authentication order for a snapshot.
func (s *Session) snapshotModes(u *url.URL) []auth.Mode {
	switch s.mode {
	case AuthHTTPBasic:
		return []auth.Mode{auth.ModeHTTPBasic}
	case AuthHTTPDigest:
		return []auth.Mode{auth.ModeHTTPDigest}
	}
	if strings.EqualFold(u.Scheme, "https") {
		return []auth.Mode{auth.ModeHTTPDigest, auth.ModeHTTPBasic}
	}
	return []auth.Mode{auth.ModeHTTPDigest}
}

func (s *Session) closedErr(err error) error {
	if s.isClosed() {
		return fmt.Errorf("%w: %w", ErrClosed, err)
	}
	return err
}

// getExchange is a plain HTTP GET for the authentication ladder.
type getExchange struct{ url string }

func (g getExchange) HTTP(ctx context.Context, _ string) (*http.Request, error) {
	return http.NewRequestWithContext(ctx, http.MethodGet, g.url, nil)
}

// limitedTransport stops reading a response one byte past
// SnapshotLimit, so the ladder, which reads whole answers, stays bounded.
type limitedTransport struct {
	limit int64
	next  http.RoundTripper
}

func (t limitedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	next := t.next
	if next == nil {
		next = http.DefaultTransport
	}
	resp, err := next.RoundTrip(req)
	if err != nil || resp.Body == nil {
		return resp, err
	}
	resp.Body = limitedBody{Reader: io.LimitReader(resp.Body, t.limit+1), Closer: resp.Body}
	return resp, nil
}

type limitedBody struct {
	io.Reader
	io.Closer
}

// imageType trusts an image Content-Type other than SVG and otherwise
// sniffs the body. It returns "" for anything else.
func imageType(header string, body []byte) string {
	if mt, _, err := mime.ParseMediaType(header); err == nil && strings.HasPrefix(mt, "image/") && mt != "image/svg+xml" {
		return mt
	}
	if sniff := http.DetectContentType(body); strings.HasPrefix(sniff, "image/") {
		return sniff
	}
	return ""
}
