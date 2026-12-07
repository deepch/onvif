package onvif

import "errors"

var (
	// ErrNotImplemented is returned by stubs in this revision.
	ErrNotImplemented = errors.New("onvif: not implemented")

	// ErrNotAuthorized is returned when the camera rejects every mode on
	// the authentication ladder. The ladder advances on HTTP 401 and on
	// the NotAuthorized fault.
	ErrNotAuthorized = errors.New("onvif: not authorized")

	// ErrActionNotSupported is the fault that lets a media call fall
	// through to the next service. Any other fault stops the ladder.
	ErrActionNotSupported = errors.New("onvif: action not supported")
)
