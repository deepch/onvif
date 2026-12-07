package onvif

import "context"

// TLSConfig controls transport security for one session.
// Certificate verification stays on unless InsecureSkipVerify is set.
// A zero TLSConfig verifies certificates.
type TLSConfig struct {
	InsecureSkipVerify bool
}

// Config selects one device service endpoint.
type Config struct {
	Endpoint string
	TLS      TLSConfig
}

// Session is one camera.
//
// Open does not touch the network. Connect does. Connect calls
// GetSystemDateAndTime with no authentication. If that demands
// authentication, Connect runs the authentication ladder and repeats
// GetSystemDateAndTime. It then calls GetServices with IncludeCapability
// true and without retry, then GetCapabilities, and binds each advertised
// namespace. A bad optional XAddr does not fail the camera. The
// authentication mode that worked is remembered.
//
// Session has no CallMethod. It does not guess an /onvif/media_service
// path. Connect does not subscribe to events. TLS verification stays on
// unless the caller passes a config that disables it.
type Session struct{}

// Open prepares a session from cfg. It does not touch the network.
// This revision returns ErrNotImplemented.
func Open(cfg Config) (*Session, error) {
	return nil, ErrNotImplemented
}

// Connect identifies the device and binds its services.
// This revision returns ErrNotImplemented and does not touch the network.
func (s *Session) Connect(ctx context.Context) error {
	return ErrNotImplemented
}
