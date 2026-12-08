package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/deepch/onvif"
	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/media"
	"github.com/deepch/onvif/svc/media2"
)

// posterTimeout bounds the snapshot URI request and the image download.
const posterTimeout = 15 * time.Second

var errNoSnapshotURI = errors.New("the camera returned an empty snapshot URI")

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
	password := a.password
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
		image, kind, getErr = session.Snapshot(ctx, uri)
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
