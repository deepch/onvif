package main

import (
	"context"
	"encoding/json"
	"github.com/deepch/onvif"
	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/imaging"
	"net/http"
	"time"
)

type inspectRequest struct {
	Action     string
	Profiles   []profileView
	Confirm    bool
	Generation uint64
	Field      string
	Value      float64
	Recording  string
}

type recordingRow struct{ Token, Start, End string }

// Only emit fixed capability labels and counters in the downloadable summary.
func (a *app) summary(s *onvif.Session) map[string]any {
	plan := buildPlan(s.Services())
	a.events.mu.Lock()
	snap := a.events.snap
	a.events.mu.Unlock()
	a.mu.Lock()
	count := len(a.profiles)
	a.mu.Unlock()
	_, search := s.XAddr(onvif.NamespaceSearch)
	_, replay := s.XAddr(onvif.NamespaceReplay)
	return map[string]any{"Video": plan.Video, "PTZ": plan.PTZ, "Imaging": plan.Imaging, "Events": plan.Events, "Analytics": plan.Analytics, "Recording search": search, "Replay": replay, "Profiles": count, "Recent events": len(snap.Items), "Event gap": snap.Gap, "Active alarm": snap.Alarm}
}

func (a *app) handleInspect(w http.ResponseWriter, r *http.Request) {
	var req inspectRequest
	if !savedReadAllowed(r) || decodeJSON(w, r, &req) != nil {
		http.Error(w, "invalid request", 400)
		return
	}
	a.connectMu.Lock()
	defer a.connectMu.Unlock()
	s := a.currentSession()
	fail := func(status int, msg string) { a.write(w, status, &response{Error: msg}, a.currentPassword()) }
	if s == nil {
		fail(409, "Connect a camera first.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	enc := json.NewEncoder(w)
	if req.Action == "summary" {
		_ = enc.Encode(map[string]any{"summary": a.summary(s), "generation": a.generation})
		return
	}
	if req.Generation != a.generation {
		fail(409, "Camera changed. Reopen diagnostics.")
		return
	}
	switch req.Action {
	case "archive":
		list, e := s.Recordings(ctx, schema.SearchScope{}, 100)
		if e != nil {
			fail(502, "Recording search failed.")
			return
		}
		rows := []recordingRow{}
		for _, rec := range list {
			rows = append(rows, recordingRow{string(rec.RecordingToken), val(rec.EarliestRecording), val(rec.LatestRecording)})
		}
		_ = enc.Encode(map[string]any{"recordings": rows})
	case "replay":
		raw, e := s.ReplayURI(ctx, req.Recording)
		if e != nil || !sameCamera(a.currentEndpoint(), raw) {
			fail(502, "Replay URI unavailable or outside camera host.")
			return
		}
		uri, _, _ := displayStream(raw)
		_ = enc.Encode(map[string]string{"uri": uri})
	case "image":
		if !req.Confirm || len(req.Profiles) == 0 || len(req.Profiles) > 32 {
			fail(400, "Confirm between 1 and 32 profiles.")
			return
		}
		var update schema.ImagingSettings20
		switch req.Field {
		case "Brightness":
			update.Brightness = &req.Value
		case "Contrast":
			update.Contrast = &req.Value
		case "Sharpness":
			update.Sharpness = &req.Value
		default:
			fail(400, "Unknown setting.")
			return
		}
		seen := map[schema.ReferenceToken]bool{}
		var sources []schema.ReferenceToken
		for _, p := range req.Profiles {
			_, d, ok := a.mediaProfile(ctx, s, a.newRun("imaging"), p.Token, p.Service)
			if !ok || d.VideoSource == "" {
				fail(409, "Missing video source.")
				return
			}
			tok := schema.ReferenceToken(d.VideoSource)
			if seen[tok] {
				continue
			}
			seen[tok] = true
			opts, e := imaging.GetOptions(ctx, s, imaging.GetOptionsRequest{VideoSourceToken: tok})
			if e != nil || len(opts.DecodeIssues()) > 0 {
				fail(502, "Cannot verify imaging limits.")
				return
			}
			o := opts.ImagingOptions
			bounds := map[string]*schema.FloatRange{"Brightness": o.Brightness, "Contrast": o.Contrast, "Sharpness": o.Sharpness}[req.Field]
			if bounds == nil || req.Value < bounds.Min || req.Value > bounds.Max {
				fail(400, "Setting unsupported or outside the reported range.")
				return
			}
			sources = append(sources, tok)
		}
		var applied int
		for _, source := range sources {
			_, e := imaging.SetImagingSettings(ctx, s, imaging.SetImagingSettingsRequest{VideoSourceToken: source, ImagingSettings: update, ForcePersistence: ptr(false)})
			if e != nil {
				break
			}
			applied++
		}
		_ = enc.Encode(map[string]int{"applied": applied, "requested": len(sources)})
	default:
		fail(400, "Unknown action.")
	}
}
