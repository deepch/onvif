package onvif

import (
	"errors"

	"github.com/deepch/onvif/internal/soap"
)

var (
	// ErrNotImplemented is returned by stubs in this revision.
	ErrNotImplemented = errors.New("onvif: not implemented")

	// ErrNotAuthorized matches a call the camera rejected for its
	// credentials: HTTP 401, or a NotAuthorized fault, after every mode
	// of the authentication ladder was tried. Use errors.Is.
	ErrNotAuthorized = soap.ErrNotAuthorized

	// ErrActionNotSupported matches a fault whose code or subcode is
	// ActionNotSupported, as the camera sent it. It lets a media call
	// fall through to the next service. Any other fault stops the
	// ladder. Use errors.Is.
	ErrActionNotSupported = soap.ErrActionNotSupported
)
