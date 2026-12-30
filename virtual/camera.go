// Package virtual provides a socket-free SOAP camera emulator for tests.
package virtual

import (
	"github.com/deepch/onvif/internal/scripted"
	"net/http"
)

// Camera serves a fixed Media1 and Media2 profile and a sample motion event.
// Authorize runs before reading each request. Nil permits anonymous access.
// Use trusted test endpoints only. No actual RTSP server is started.
type Camera struct {
	Model, StreamURI string
	Authorize        func(*http.Request) bool
}

// Handler returns a concurrent HTTP handler for the device and service paths.
func (c Camera) Handler() http.Handler {
	if c.Model == "" {
		c.Model = "Virtual camera"
	}
	return scripted.Handler(scripted.Camera(c))
}
