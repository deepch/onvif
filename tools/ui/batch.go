package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/deepch/onvif"
	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/imaging"
	"github.com/deepch/onvif/svc/media"
	"github.com/deepch/onvif/svc/media2"
)

// A batch belongs to one tab. connectMu serializes enrollment, camera changes,
// preview and commit. Dedicated sessions never inherit another camera's login.
type cameraBatch struct {
	owner   string
	expires time.Time
	timer   *time.Timer
	cameras []batchCamera
	preview *batchPreview
}
type batchCamera struct {
	session      *onvif.Session
	host, serial string
	profile      onvif.Profile
}
type imageChange struct {
	Host, Source      string
	Current, Min, Max float64
}
type batchPreview struct {
	id, field string
	value     float64
	changes   []imageChange
	expires   time.Time
}
type batchRequest struct {
	Action, Owner, ID, Field string
	Generation               uint64
	Profile                  profileView
	Value                    *float64
	Confirm                  bool
}

func (a *app) clearBatch() {
	if a.batch.timer != nil {
		a.batch.timer.Stop()
	}
	for _, cam := range a.batch.cameras {
		cam.session.Close()
	}
	a.batch = cameraBatch{}
}
func (a *app) beginBatch() {
	owner := rand.Text()
	a.batch = cameraBatch{owner: owner, expires: time.Now().Add(10 * time.Minute)}
	a.batch.timer = time.AfterFunc(10*time.Minute, func() {
		a.connectMu.Lock()
		defer a.connectMu.Unlock()
		if a.batch.owner == owner {
			a.clearBatch()
		}
	})
}

func (b batchCamera) read(ctx context.Context, field string) (imageChange, error) {
	fail := errors.New("cannot establish device identity, source or imaging limits")
	s := b.session
	info, e := s.Information(ctx)
	if e != nil || info.SerialNumber == "" || info.SerialNumber != b.serial {
		return imageChange{}, fail
	}
	var source schema.ReferenceToken
	if b.profile.Service == onvif.NamespaceMedia2 {
		list, e := media2.GetProfiles(ctx, s, media2.GetProfilesRequest{Type: []string{"All"}})
		if e != nil || len(list.DecodeIssues()) > 0 {
			return imageChange{}, fail
		}
		for _, p := range list.Profiles {
			if string(p.Token) == b.profile.Token {
				source = val(p.Configurations.VideoSource).SourceToken
			}
		}
	} else {
		list, e := media.GetProfiles(ctx, s, media.GetProfilesRequest{})
		if e != nil || len(list.DecodeIssues()) > 0 {
			return imageChange{}, fail
		}
		for _, p := range list.Profiles {
			if string(p.Token) == b.profile.Token {
				source = val(p.VideoSourceConfiguration).SourceToken
			}
		}
	}
	if source == "" {
		return imageChange{}, fail
	}
	options, e := imaging.GetOptions(ctx, s, imaging.GetOptionsRequest{VideoSourceToken: source})
	if e != nil || len(options.DecodeIssues()) != 0 {
		return imageChange{}, fail
	}
	settings, e := imaging.GetImagingSettings(ctx, s, imaging.GetImagingSettingsRequest{VideoSourceToken: source})
	if e != nil || len(settings.DecodeIssues()) != 0 {
		return imageChange{}, fail
	}
	o, v := options.ImagingOptions, settings.ImagingSettings
	bounds := map[string]*schema.FloatRange{"Brightness": o.Brightness, "Sharpness": o.Sharpness, "Contrast": o.Contrast}[field]
	current := map[string]*float64{"Brightness": v.Brightness, "Sharpness": v.Sharpness, "Contrast": v.Contrast}[field]
	if bounds == nil || current == nil || !(bounds.Min <= *current && *current <= bounds.Max) || math.IsInf(bounds.Min, 0) || math.IsInf(bounds.Max, 0) {
		return imageChange{}, fail
	}
	return imageChange{b.host, string(source), *current, bounds.Min, bounds.Max}, nil
}

func (a *app) handleBatch(w http.ResponseWriter, r *http.Request) {
	var req batchRequest
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	send := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	fail := func(msg string) { w.WriteHeader(http.StatusConflict); send(map[string]string{"error": msg}) }
	if decodeJSON(w, r, &req) != nil {
		fail("Invalid batch request.")
		return
	}
	a.connectMu.Lock()
	defer a.connectMu.Unlock()
	b := &a.batch
	if b.owner != "" && time.Now().After(b.expires) {
		a.clearBatch()
	}
	if req.Owner != b.owner {
		fail("Batch unavailable or expired. Reopen the camera and start again.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	switch req.Action {
	case "clear":
		a.clearBatch()
		send(struct{}{})
		return
	case "add":
		if req.Generation != a.generation || a.session == nil || a.insecure || len(b.cameras) >= 8 {
			fail("Connect a verified camera. Maximum eight cameras.")
			return
		}
		p, ok := a.cachedProfile(req.Profile.Token, req.Profile.Service)
		if !ok {
			fail("Select a profile.")
			return
		}
		u, e := url.Parse(a.endpoint)
		if e != nil || u.User != nil {
			fail("Invalid camera address.")
			return
		}
		host := strings.ToLower(u.Host)
		for _, other := range b.cameras {
			if other.host == host {
				fail("Camera already selected.")
				return
			}
		}
		s, e := openSession(onvif.Config{Endpoint: a.endpoint, Username: a.username, Password: a.password})
		if e != nil {
			fail("Cannot open camera.")
			return
		}
		if e = s.Connect(ctx); e != nil {
			s.Close()
			fail("Cannot verify camera.")
			return
		}
		info, e := s.Information(ctx)
		if e != nil || info.SerialNumber == "" {
			s.Close()
			fail("Camera identity unavailable.")
			return
		}
		for _, other := range b.cameras {
			if other.serial == info.SerialNumber {
				s.Close()
				fail("Duplicate camera serial number.")
				return
			}
		}
		if b.owner == "" {
			a.beginBatch()
		}
		b.preview = nil
		b.cameras = append(b.cameras, batchCamera{s, host, info.SerialNumber, p})
		hosts := []string{}
		for _, c := range b.cameras {
			hosts = append(hosts, c.host)
		}
		send(map[string]any{"owner": b.owner, "hosts": hosts})
		return
	case "preview", "apply":
	default:
		fail("Unknown batch action.")
		return
	}
	previous := b.preview
	b.preview = nil
	if len(b.cameras) < 2 {
		fail("Add at least two cameras.")
		return
	}
	if req.Action == "apply" {
		if previous == nil || previous.id != req.ID || !req.Confirm || time.Now().After(previous.expires) || req.Field != "" || req.Value != nil {
			fail("Preview and confirm the exact batch first.")
			return
		}
		req.Field, req.Value = previous.field, &previous.value
	}
	if req.Value == nil {
		fail("Choose a value.")
		return
	}
	changes := make([]imageChange, 0, len(b.cameras))
	for _, c := range b.cameras {
		row, e := c.read(ctx, req.Field)
		if e != nil || *req.Value < row.Min || *req.Value > row.Max {
			fail("Preflight failed for " + c.host + ". No changes sent.")
			return
		}
		changes = append(changes, row)
	}
	if time.Now().After(b.expires) {
		fail("Batch expired.")
		return
	}
	if req.Action == "preview" {
		b.preview = &batchPreview{rand.Text(), req.Field, *req.Value, changes, time.Now().Add(time.Minute)}
		send(map[string]any{"id": b.preview.id, "changes": changes, "value": *req.Value, "field": req.Field})
		return
	}
	if !slices.Equal(previous.changes, changes) || time.Now().After(previous.expires) {
		fail("Preview expired or camera changed. Preview again.")
		return
	}
	var update schema.ImagingSettings20
	switch req.Field {
	case "Brightness":
		update.Brightness = req.Value
	case "Contrast":
		update.Contrast = req.Value
	case "Sharpness":
		update.Sharpness = req.Value
	default:
		fail("Unsupported field.")
		return
	}
	statuses := make([]string, len(changes))
	for i := range statuses {
		statuses[i] = "not attempted"
	}
	for i, c := range b.cameras {
		if ctx.Err() != nil {
			break
		}
		_, e := imaging.SetImagingSettings(ctx, c.session, imaging.SetImagingSettingsRequest{VideoSourceToken: schema.ReferenceToken(changes[i].Source), ImagingSettings: update, ForcePersistence: ptr(false)})
		statuses[i] = "unverified"
		if e != nil {
			break
		}
		check, e := c.read(ctx, req.Field)
		if e != nil || check.Source != changes[i].Source || check.Current != *req.Value {
			break
		}
		statuses[i] = "verified"
	}
	send(map[string]any{"statuses": statuses})
}
