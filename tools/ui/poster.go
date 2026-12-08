package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/deepch/onvif"
	"github.com/deepch/onvif/internal/auth"
	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/media"
	"github.com/deepch/onvif/svc/media2"
)

// posterLimit bounds one snapshot. A camera still is far smaller.
const posterLimit = 8 << 20

// posterTimeout bounds the snapshot URI request and the image download.
const posterTimeout = 15 * time.Second

var (
	errNoSnapshotURI = errors.New("the camera returned an empty snapshot URI")
	errNotImage      = errors.New("the snapshot URI did not return an image")
)

// handlePoster returns a still of the main profile, the first profile in
// the list, taken from its snapshot URI. On any failure it answers with
// a JSON error, so the page can show an empty state.
func (a *app) handlePoster(w http.ResponseWriter, r *http.Request) {
	session := a.currentSession()
	if session == nil {
		a.write(w, http.StatusConflict, &response{Error: errNotConnected.Error()}, "")
		return
	}
	a.mu.Lock()
	var first onvif.Profile
	n := len(a.profiles)
	if n > 0 {
		first = a.profiles[0]
	}
	username, password, insecure := a.username, a.password, a.insecure
	a.mu.Unlock()
	if n == 0 {
		a.write(w, http.StatusConflict, &response{Error: errNoProfiles.Error(), Step: "Profiles"}, "")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), posterTimeout)
	defer cancel()

	var uri string
	err := a.call("GetSnapshotUri", password, func() error {
		got, err := a.snapshotURI(ctx, session, first)
		uri = got
		return err
	})
	if err != nil {
		a.write(w, http.StatusBadGateway, &response{Error: err.Error(), Step: "GetSnapshotUri", Unauthorized: unauthorized(err)}, password)
		return
	}
	var image []byte
	var kind string
	err = a.call("Snapshot", password, func() error {
		var getErr error
		image, kind, getErr = fetchSnapshot(ctx, uri, username, password, insecure)
		return getErr
	})
	if err != nil {
		a.write(w, http.StatusBadGateway, &response{Error: err.Error(), Step: "Snapshot", Unauthorized: unauthorized(err)}, password)
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Profile-Token", headerSafe(first.Token))
	w.Header().Set("X-Profile-Name", headerSafe(first.Name))
	_, _ = w.Write(image)
}

// headerSafe keeps a header value on one printable ASCII line.
func headerSafe(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e {
			return -1
		}
		return r
	}, s)
}

// snapshotURI asks the profile's own media service for the snapshot URI.
func (a *app) snapshotURI(ctx context.Context, session *onvif.Session, p onvif.Profile) (string, error) {
	c, err := a.via(session, p.Service)
	if err != nil {
		return "", err
	}
	var uri string
	if p.Service == onvif.NamespaceMedia2 {
		resp, err := media2.GetSnapshotUri(ctx, c, media2.GetSnapshotUriRequest{ProfileToken: schema.ReferenceToken(p.Token)})
		if err != nil {
			return "", err
		}
		uri = resp.Uri
	} else {
		resp, err := media.GetSnapshotUri(ctx, c, media.GetSnapshotUriRequest{ProfileToken: schema.ReferenceToken(p.Token)})
		if err != nil {
			return "", err
		}
		uri = resp.MediaUri.Uri
	}
	uri = strings.TrimSpace(uri)
	if uri == "" {
		return "", errNoSnapshotURI
	}
	return uri, nil
}

// fetchSnapshot downloads the still. It sends no credentials first, then
// HTTP Digest, then HTTP Basic, as the camera asks.
func fetchSnapshot(ctx context.Context, raw, username, password string, insecure bool) ([]byte, string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, "", errors.New("snapshot URI must be an absolute http or https URL")
	}
	if u.User != nil {
		username = u.User.Username()
		password, _ = u.User.Password()
		u.User = nil
	}
	client := &http.Client{
		Timeout: posterTimeout,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: insecure}, //nolint:gosec // the developer chose it
		},
	}
	defer client.CloseIdleConnections()
	var resp *http.Response
	for _, mode := range []auth.Mode{auth.ModeHTTPDigest, auth.ModeHTTPBasic} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, "", err
		}
		c := auth.New(username, password)
		if err := c.SetMode(mode); err != nil {
			return nil, "", err
		}
		got, err := c.Do(ctx, client, req)
		if err != nil && !errors.Is(err, auth.ErrNotAuthorized) {
			return nil, "", err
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
		return nil, "", errors.New("snapshot: no response")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, "", errors.New("snapshot: status 401, the camera refused the login")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("snapshot: status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, posterLimit+1))
	if err != nil {
		return nil, "", err
	}
	if len(body) > posterLimit {
		return nil, "", errors.New("snapshot is larger than 8 MB")
	}
	kind := imageType(resp.Header.Get("Content-Type"), body)
	if kind == "" {
		return nil, "", errNotImage
	}
	return body, kind, nil
}

// imageType trusts an image Content-Type, and otherwise sniffs the body.
func imageType(header string, body []byte) string {
	if mt, _, err := mime.ParseMediaType(header); err == nil && strings.HasPrefix(mt, "image/") && mt != "image/svg+xml" {
		return mt
	}
	sniff := http.DetectContentType(body)
	if strings.HasPrefix(sniff, "image/") {
		return sniff
	}
	return ""
}
