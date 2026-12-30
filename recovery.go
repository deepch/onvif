package onvif

import (
	"context"
	"errors"
	"time"
)

// Compatibility lists bound service families and the outcome of an actual
// media profile read. No addresses, credentials or profile tokens are retained.
type Compatibility struct {
	Media, Media2, Events, Recording, Search, Replay, PTZ, Analytics bool
	ProfileService                                                   string
	Profiles, DecodeIssues                                           int
}

// Diagnose probes profiles when media is bound. Other flags indicate only
// service binding. The partial result remains available after a probe error.
func (s *Session) Diagnose(ctx context.Context) (Compatibility, error) {
	var c Compatibility
	if s == nil || s.isClosed() {
		return c, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return c, err
	}
	for ns, b := range map[string]*bool{NamespaceMedia: &c.Media, NamespaceMedia2: &c.Media2, NamespaceEvents: &c.Events, NamespaceRecording: &c.Recording, NamespaceSearch: &c.Search, NamespaceReplay: &c.Replay, NamespacePTZ: &c.PTZ, NamespaceAnalytics: &c.Analytics} {
		_, *b = s.XAddr(ns)
	}
	if !c.Media && !c.Media2 {
		return c, nil
	}
	list, e := s.RefreshProfiles(ctx)
	c.ProfileService, c.Profiles, c.DecodeIssues = list.Service, len(list.Profiles), len(list.Issues)
	return c, e
}

// FollowEvents owns each session returned by open. It reconnects, obtains
// fresh credentials from open and creates a new subscription after failures.
// Callback errors stop immediately. No device writes are replayed.
func FollowEvents(ctx context.Context, open func(context.Context) (*Session, error), cfg SubscriptionConfig, handle func(PullResult) error) error {
	if open == nil || handle == nil {
		return errors.New("onvif: session factory and event callback required")
	}
	delay := 250 * time.Millisecond
	gap := false
	for ctx.Err() == nil {
		s, e := open(ctx)
		if e == nil && s == nil {
			return errors.New("onvif: missing session")
		}
		if e == nil {
			e = s.Connect(ctx)
		}
		if e == nil {
			if _, ok := s.XAddr(NamespaceEvents); cfg.Endpoint == "" && !ok {
				s.Close()
				return ErrNoService
			}
			var callbackErr error
			e = s.watchEvents(ctx, cfg, func(r PullResult) error {
				r.Gap = r.Gap || gap
				gap = false
				delay = 250 * time.Millisecond
				callbackErr = handle(r)
				return callbackErr
			}, true)
			if callbackErr != nil {
				s.Close()
				return callbackErr
			}
		}
		if s != nil {
			s.Close()
		}
		if errors.Is(e, ErrDestination) || errors.Is(e, ErrActionNotSupported) || errors.Is(e, ErrNoService) {
			return e
		}
		gap = true
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		delay = min(30*time.Second, 2*delay)
	}
	return ctx.Err()
}
