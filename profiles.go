package onvif

import (
	"context"
	"errors"
)

// Profiles returns the media profiles for this session.
//
// A cached successful list is returned as a copy and no SOAP is sent.
// Otherwise Profiles fetches once through the media facade. That facade
// prefers Media2 when it is bound. A failed fetch is not cached.
// The caller cannot change the cache through the returned slice.
// Connect does not call GetProfiles. Before Connect, Services is empty
// and Profiles returns the media facade error.
func (s *Session) Profiles(ctx context.Context) (ProfileList, error) {
	return s.profileList(ctx, false)
}

// RefreshProfiles fetches the media profiles once and replaces the cache.
// A failed refresh leaves the previous cache in place.
// The returned list is a copy.
func (s *Session) RefreshProfiles(ctx context.Context) (ProfileList, error) {
	return s.profileList(ctx, true)
}

// Stream asks GetStreamUri for profile. It does not call GetProfiles.
// The token is sent only to profile.Service.
func (s *Session) Stream(ctx context.Context, profile Profile) (Stream, error) {
	return s.StreamWithTransport(ctx, profile, TransportTCP)
}

// StreamWithTransport asks the issuing service for a unicast stream URI.
func (s *Session) StreamWithTransport(ctx context.Context, profile Profile, t StreamTransport) (Stream, error) {
	if s == nil || s.transport == nil {
		return Stream{}, errors.New("onvif: session is not open")
	}
	m, err := NewMedia(s, s.Services())
	if err != nil {
		return Stream{}, err
	}
	return m.StreamWithTransport(ctx, profile, t)
}

func (s *Session) fetchProfiles(ctx context.Context) (ProfileList, error) {
	m, err := NewMedia(s, s.Services())
	if err != nil {
		return ProfileList{}, err
	}
	list, e := m.GetProfiles(ctx)
	if s.profileLimit > 0 && len(list.Profiles) > s.profileLimit {
		list.Profiles = list.Profiles[:s.profileLimit:s.profileLimit]
	}
	return list, e
}

func (s *Session) profileList(ctx context.Context, refresh bool) (ProfileList, error) {
	if s == nil || s.transport == nil || ctx == nil {
		return ProfileList{}, errors.New("onvif: missing session or context")
	}
	select {
	case <-ctx.Done():
		return ProfileList{}, ctx.Err()
	case <-s.ctx.Done():
		return ProfileList{}, ErrClosed
	case s.profileGate <- struct{}{}:
	}
	defer func() { <-s.profileGate }()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ProfileList{}, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return ProfileList{}, err
	}
	if s.profilesSet && !refresh {
		out := cloneProfileList(s.profiles)
		s.mu.Unlock()
		return out, nil
	}
	gen := s.generation
	s.mu.Unlock()
	list, err := s.fetchProfiles(ctx)
	if err != nil {
		return ProfileList{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ProfileList{}, ErrClosed
	}
	if gen != s.generation {
		return ProfileList{}, ErrServicesChanged
	}
	s.profiles = cloneProfileList(list)
	s.profilesSet = true
	return list, nil
}

func cloneProfileList(in ProfileList) ProfileList {
	out := ProfileList{Service: in.Service, Issues: append([]DecodeIssue(nil), in.Issues...)}
	if len(in.Profiles) == 0 {
		return out
	}
	out.Profiles = make([]Profile, len(in.Profiles))
	copy(out.Profiles, in.Profiles)
	return out
}
