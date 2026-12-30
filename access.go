package onvif

import (
	"context"
	"errors"
	"strings"

	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/accesscontrol"
	"github.com/deepch/onvif/svc/accessrules"
	"github.com/deepch/onvif/svc/credential"
	"github.com/deepch/onvif/svc/door"
	"github.com/deepch/onvif/svc/schedule"
)

// accessList follows opaque start references and returns partial results on failure.
func accessList[T any](ctx context.Context, limit int, page func(*string, int) ([]T, *string, error)) ([]T, error) {
	if limit < 1 || limit > 10000 {
		return nil, errors.New("onvif: access list limit must be 1..10000")
	}
	var out []T
	var cursor *string
	seen := map[string]bool{}
	for len(out) < limit {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		n := min(100, limit-len(out))
		items, next, e := page(cursor, n)
		if e != nil {
			return out, e
		}
		out = append(out, items[:min(len(items), n)]...)
		if next == nil || *next == "" || len(out) == limit {
			break
		}
		if seen[*next] || len(seen) >= 10000 {
			return out, errors.New("onvif: invalid access list pagination")
		}
		seen[*next] = true
		cursor = next
	}
	return out, nil
}

var errAccessToken = errors.New("onvif: missing access token")

// Doors retrieves at most limit entries across pages (1..10000).
func (s *Session) Doors(ctx context.Context, limit int) ([]door.Door, error) {
	return accessList(ctx, limit, func(cursor *string, n int) ([]door.Door, *string, error) {
		r, e := door.GetDoorList(ctx, s, door.GetDoorListRequest{Limit: &n, StartReference: cursor})
		if e != nil {
			return nil, nil, e
		}
		return r.Door, r.NextStartReference, nil
	})
}

// DoorState reads the current state by token.
func (s *Session) DoorState(ctx context.Context, token string) (door.DoorState, error) {
	if strings.TrimSpace(token) == "" {
		return door.DoorState{}, errAccessToken
	}
	r, e := door.GetDoorState(ctx, s, door.GetDoorStateRequest{Token: schema.PacsReferenceToken(token)})
	if e != nil {
		return door.DoorState{}, e
	}
	return r.DoorState, nil
}

// AccessPoints retrieves at most limit entries across pages (1..10000).
func (s *Session) AccessPoints(ctx context.Context, limit int) ([]accesscontrol.AccessPoint, error) {
	return accessList(ctx, limit, func(cursor *string, n int) ([]accesscontrol.AccessPoint, *string, error) {
		r, e := accesscontrol.GetAccessPointList(ctx, s, accesscontrol.GetAccessPointListRequest{Limit: &n, StartReference: cursor})
		if e != nil {
			return nil, nil, e
		}
		return r.AccessPoint, r.NextStartReference, nil
	})
}

// AccessPointState reads the current state by token.
func (s *Session) AccessPointState(ctx context.Context, token string) (accesscontrol.AccessPointState, error) {
	if strings.TrimSpace(token) == "" {
		return accesscontrol.AccessPointState{}, errAccessToken
	}
	r, e := accesscontrol.GetAccessPointState(ctx, s, accesscontrol.GetAccessPointStateRequest{Token: schema.PacsReferenceToken(token)})
	if e != nil {
		return accesscontrol.AccessPointState{}, e
	}
	return r.AccessPointState, nil
}

// Areas retrieves at most limit entries across pages (1..10000).
func (s *Session) Areas(ctx context.Context, limit int) ([]accesscontrol.Area, error) {
	return accessList(ctx, limit, func(cursor *string, n int) ([]accesscontrol.Area, *string, error) {
		r, e := accesscontrol.GetAreaList(ctx, s, accesscontrol.GetAreaListRequest{Limit: &n, StartReference: cursor})
		if e != nil {
			return nil, nil, e
		}
		return r.Area, r.NextStartReference, nil
	})
}

// AccessProfiles retrieves at most limit entries across pages (1..10000).
func (s *Session) AccessProfiles(ctx context.Context, limit int) ([]accessrules.AccessProfile, error) {
	return accessList(ctx, limit, func(cursor *string, n int) ([]accessrules.AccessProfile, *string, error) {
		r, e := accessrules.GetAccessProfileList(ctx, s, accessrules.GetAccessProfileListRequest{Limit: &n, StartReference: cursor})
		if e != nil {
			return nil, nil, e
		}
		return r.AccessProfile, r.NextStartReference, nil
	})
}

// SetAccessProfile submits a complete AccessProfile value to the device.
func (s *Session) SetAccessProfile(ctx context.Context, value accessrules.AccessProfile) error {
	if value.Token == "" {
		return errAccessToken
	}
	_, e := accessrules.SetAccessProfile(ctx, s, accessrules.SetAccessProfileRequest{AccessProfile: value})
	return e
}

// Credentials retrieves at most limit entries across pages (1..10000).
func (s *Session) Credentials(ctx context.Context, limit int) ([]credential.Credential, error) {
	return accessList(ctx, limit, func(cursor *string, n int) ([]credential.Credential, *string, error) {
		r, e := credential.GetCredentialList(ctx, s, credential.GetCredentialListRequest{Limit: &n, StartReference: cursor})
		if e != nil {
			return nil, nil, e
		}
		return r.Credential, r.NextStartReference, nil
	})
}

// SetCredential submits a complete Credential value to the device.
func (s *Session) SetCredential(ctx context.Context, value credential.CredentialData) error {
	if value.Credential.Token == "" {
		return errAccessToken
	}
	_, e := credential.SetCredential(ctx, s, credential.SetCredentialRequest{CredentialData: value})
	return e
}

// Schedules retrieves at most limit entries across pages (1..10000).
func (s *Session) Schedules(ctx context.Context, limit int) ([]schedule.Schedule, error) {
	return accessList(ctx, limit, func(cursor *string, n int) ([]schedule.Schedule, *string, error) {
		r, e := schedule.GetScheduleList(ctx, s, schedule.GetScheduleListRequest{Limit: &n, StartReference: cursor})
		if e != nil {
			return nil, nil, e
		}
		return r.Schedule, r.NextStartReference, nil
	})
}

// SetSchedule submits a complete Schedule value to the device.
func (s *Session) SetSchedule(ctx context.Context, value schedule.Schedule) error {
	if value.Token == "" {
		return errAccessToken
	}
	_, e := schedule.SetSchedule(ctx, s, schedule.SetScheduleRequest{Schedule: value})
	return e
}

// LockDoor sends a physical door command using device defaults.
func (s *Session) LockDoor(ctx context.Context, token string) error {
	if strings.TrimSpace(token) == "" {
		return errAccessToken
	}
	_, e := door.LockDoor(ctx, s, door.LockDoorRequest{Token: schema.PacsReferenceToken(token)})
	return e
}

// UnlockDoor sends a physical door command using device defaults.
func (s *Session) UnlockDoor(ctx context.Context, token string) error {
	if strings.TrimSpace(token) == "" {
		return errAccessToken
	}
	_, e := door.UnlockDoor(ctx, s, door.UnlockDoorRequest{Token: schema.PacsReferenceToken(token)})
	return e
}

// AccessDoor sends a physical door command using device defaults.
func (s *Session) AccessDoor(ctx context.Context, token string) error {
	if strings.TrimSpace(token) == "" {
		return errAccessToken
	}
	_, e := door.AccessDoor(ctx, s, door.AccessDoorRequest{Token: schema.PacsReferenceToken(token)})
	return e
}

// ExternalAuthorization submits an explicit decision for a pending access request.
func (s *Session) ExternalAuthorization(ctx context.Context, point, credentialToken string, decision accesscontrol.Decision) error {
	if strings.TrimSpace(point) == "" {
		return errAccessToken
	}
	if decision != "Granted" && decision != "Denied" {
		return errors.New("onvif: invalid authorization decision")
	}
	req := accesscontrol.ExternalAuthorizationRequest{AccessPointToken: schema.PacsReferenceToken(point), Decision: decision}
	if credentialToken != "" {
		token := schema.PacsReferenceToken(credentialToken)
		req.CredentialToken = &token
	}
	_, e := accesscontrol.ExternalAuthorization(ctx, s, req)
	return e
}
