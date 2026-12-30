package onvif

import (
	"context"
	"errors"
	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/device"
	"github.com/deepch/onvif/svc/media"
	"github.com/deepch/onvif/svc/media2"
	"github.com/deepch/onvif/svc/ptz"
	"math"
	"net/url"
	"strings"
	"time"
)

// WithSnapshotLimit lowers the image byte budget. Non-positive values use SnapshotLimit.
func WithSnapshotLimit(bytes int64) Option { return func(o *options) { o.snapshotLimit = bytes } }

// WithProfileLimit keeps at most n profiles in camera order after decoding.
// Use WithMaxResponseSize for a wire limit. Non-positive values keep all profiles.
func WithProfileLimit(n int) Option { return func(o *options) { o.profileLimit = n } }

// Information reads the device identity, including model and firmware version.
func (s *Session) Information(ctx context.Context) (*device.GetDeviceInformationResponse, error) {
	return device.GetDeviceInformation(ctx, s, device.GetDeviceInformationRequest{})
}

// SnapshotURI requests a fresh still URI from the profile's issuing service.
// The returned URI can contain secrets.
func (s *Session) SnapshotURI(ctx context.Context, p Profile) (string, error) {
	var raw string
	if _, ok := s.XAddr(p.Service); !ok || p.Token == "" {
		return "", ErrProfileService
	}
	tok := schema.ReferenceToken(p.Token)
	switch p.Service {
	case NamespaceMedia2:
		r, e := media2.GetSnapshotUri(ctx, s, media2.GetSnapshotUriRequest{ProfileToken: tok})
		if e != nil {
			return "", e
		}
		raw = r.Uri
	case NamespaceMedia:
		r, e := media.GetSnapshotUri(ctx, s, media.GetSnapshotUriRequest{ProfileToken: tok})
		if e != nil {
			return "", e
		}
		raw = r.MediaUri.Uri
	default:
		return "", ErrProfileService
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ErrEmptySnapshotURI
	}
	if !validEndpoint(raw) {
		return "", ErrInvalidSnapshotURI
	}
	u, _ := url.Parse(raw)
	if !s.allowed(u) {
		return "", ErrDestination
	}
	return raw, nil
}

// SnapshotForProfile obtains and downloads a fresh still.
func (s *Session) SnapshotForProfile(ctx context.Context, p Profile) ([]byte, string, error) {
	raw, e := s.SnapshotURI(ctx, p)
	if e != nil {
		return nil, "", e
	}
	return s.Snapshot(ctx, raw)
}

// Move sends one bounded continuous move, using normalized velocities.
// The timeout must be a whole number of seconds from one to sixty.
// Stop is independent and can use a fresh context after cancellation.
func (s *Session) Move(ctx context.Context, token string, pan, tilt, zoom float64, timeout time.Duration) error {
	if token == "" || timeout < time.Second || timeout > time.Minute || timeout%time.Second != 0 {
		return errors.New("onvif: invalid move token or duration")
	}
	for _, v := range []float64{pan, tilt, zoom} {
		if math.IsNaN(v) || math.Abs(v) > 1 {
			return errors.New("onvif: velocity outside [-1,1]")
		}
	}
	var speed schema.PTZSpeed
	if pan != 0 || tilt != 0 {
		speed.PanTilt = &schema.Vector2D{X: &pan, Y: &tilt}
	}
	if zoom != 0 {
		speed.Zoom = &schema.Vector1D{X: zoom}
	}
	if speed.Zoom == nil && speed.PanTilt == nil {
		return errors.New("onvif: use Stop for zero velocity")
	}
	d := formatDuration(timeout)
	_, e := ptz.ContinuousMove(ctx, s, ptz.ContinuousMoveRequest{ProfileToken: schema.ReferenceToken(token), Velocity: speed, Timeout: &d})
	return e
}

// Stop stops movement on all axes of the selected profile.
func (s *Session) Stop(ctx context.Context, token string) error {
	if token == "" {
		return errors.New("onvif: missing PTZ token")
	}
	_, e := ptz.Stop(ctx, s, ptz.StopRequest{ProfileToken: schema.ReferenceToken(token)})
	return e
}

// Presets returns a preset token to display name map.
func (s *Session) Presets(ctx context.Context, token string) (map[string]string, error) {
	r, e := ptz.GetPresets(ctx, s, ptz.GetPresetsRequest{ProfileToken: schema.ReferenceToken(token)})
	if e != nil {
		return nil, e
	}
	out := map[string]string{}
	for _, p := range r.Preset {
		if p.Token == nil {
			continue
		}
		k := string(*p.Token)
		out[k] = k
		if p.Name != nil {
			out[k] = string(*p.Name)
		}
	}
	return out, nil
}

// GotoPreset checks membership before sending the command.
func (s *Session) GotoPreset(ctx context.Context, token, preset string) error {
	_, err := s.GotoPresetWithPresets(ctx, token, preset)
	return err
}

// GotoPresetWithPresets reads the preset map once and returns it even if
// validation or movement fails. No command is sent for an unknown token.
func (s *Session) GotoPresetWithPresets(ctx context.Context, token, preset string) (map[string]string, error) {
	if token == "" {
		return nil, errors.New("onvif: missing PTZ token")
	}
	presets, e := s.Presets(ctx, token)
	if e != nil {
		return nil, e
	}
	if _, ok := presets[preset]; !ok || preset == "" {
		return presets, ErrUnknownPreset
	}
	_, e = ptz.GotoPreset(ctx, s, ptz.GotoPresetRequest{ProfileToken: schema.ReferenceToken(token), PresetToken: schema.ReferenceToken(preset)})
	return presets, e
}

var (
	// ErrUnknownPreset means the requested preset was absent from GetPresets.
	ErrUnknownPreset = errors.New("onvif: unknown preset")
	// ErrEmptySnapshotURI matches a missing or blank snapshot address.
	ErrEmptySnapshotURI = errors.New("onvif: empty snapshot URI")
	// ErrInvalidSnapshotURI matches malformed or non-HTTP snapshot addresses.
	ErrInvalidSnapshotURI = errors.New("onvif: invalid snapshot URI")
)

// AbsoluteMove uses ONVIF generic position spaces with the device's default
// speed. Pan and tilt range from -1 to 1, zoom from 0 to 1.
func (s *Session) AbsoluteMove(ctx context.Context, token string, pan, tilt, zoom float64) error {
	if strings.TrimSpace(token) == "" || !(pan >= -1 && pan <= 1 && tilt >= -1 && tilt <= 1 && zoom >= 0 && zoom <= 1) {
		return errors.New("onvif: invalid absolute position or token")
	}
	xy := "http://www.onvif.org/ver10/tptz/PanTiltSpaces/PositionGenericSpace"
	z := "http://www.onvif.org/ver10/tptz/ZoomSpaces/PositionGenericSpace"
	_, err := ptz.AbsoluteMove(ctx, s, ptz.AbsoluteMoveRequest{ProfileToken: schema.ReferenceToken(token), Position: schema.PTZVector{PanTilt: &schema.Vector2D{X: &pan, Y: &tilt, Space: &xy}, Zoom: &schema.Vector1D{X: zoom, Space: &z}}})
	return err
}
