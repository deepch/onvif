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
	if s == nil || s.transport == nil {
		return ProfileList{}, errors.New("onvif: session is not open")
	}
	if list, ok := s.loadProfiles(); ok {
		return list, nil
	}
	list, err := s.fetchProfiles(ctx)
	if err != nil {
		return ProfileList{}, err
	}
	return s.rememberProfiles(list, false), nil
}

// RefreshProfiles fetches the media profiles once and replaces the cache.
// A failed refresh leaves the previous cache in place.
// The returned list is a copy.
func (s *Session) RefreshProfiles(ctx context.Context) (ProfileList, error) {
	if s == nil || s.transport == nil {
		return ProfileList{}, errors.New("onvif: session is not open")
	}
	list, err := s.fetchProfiles(ctx)
	if err != nil {
		return ProfileList{}, err
	}
	return s.rememberProfiles(list, true), nil
}

// Stream asks GetStreamUri for profile. It does not call GetProfiles.
// The token is sent only to profile.Service.
func (s *Session) Stream(ctx context.Context, profile Profile) (Stream, error) {
	if s == nil || s.transport == nil {
		return Stream{}, errors.New("onvif: session is not open")
	}
	m, err := NewMedia(s, s.Services())
	if err != nil {
		return Stream{}, err
	}
	return m.GetStreamUri(ctx, profile)
}

func (s *Session) fetchProfiles(ctx context.Context) (ProfileList, error) {
	m, err := NewMedia(s, s.Services())
	if err != nil {
		return ProfileList{}, err
	}
	return m.GetProfiles(ctx)
}

func (s *Session) loadProfiles() (ProfileList, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.profilesSet {
		return ProfileList{}, false
	}
	return cloneProfileList(s.profiles), true
}

// rememberProfiles stores list when replace is set or the cache is empty.
// It returns a copy of the list the cache holds after the call.
func (s *Session) rememberProfiles(list ProfileList, replace bool) ProfileList {
	s.mu.Lock()
	defer s.mu.Unlock()
	if replace || !s.profilesSet {
		s.profiles = cloneProfileList(list)
		s.profilesSet = true
	}
	return cloneProfileList(s.profiles)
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
