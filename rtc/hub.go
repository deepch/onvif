package rtc

import (
	"context"
	"errors"
	"sync"

	"github.com/pion/webrtc/v4"
)

// Hub matches independent viewer requests to waiting device registrations.
// A device registration is consumed once. Use a fresh registration per pair.
// Configure the fields before concurrent use and close unmatched endpoints.
type Hub struct {
	Servers   []webrtc.ICEServer
	Authorize func(viewerID, deviceID, profile, token string) bool
	mu        sync.Mutex
	devices   map[string]*registration
}

type registration struct {
	device *Endpoint
	stop   func() bool
}

// Register takes ownership on success. A registration expires with ctx.
func (h *Hub) Register(ctx context.Context, d *Endpoint) error {
	if d == nil || d.conn == nil || ctx.Err() != nil {
		return errProtocol
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.devices == nil {
		h.devices = make(map[string]*registration)
	}
	if h.devices[d.id] != nil {
		return errors.New("rtc: duplicate device")
	}
	reg := &registration{device: d}
	h.devices[d.id] = reg
	reg.stop = context.AfterFunc(ctx, func() {
		h.mu.Lock()
		if h.devices[d.id] == reg {
			delete(h.devices, d.id)
		}
		h.mu.Unlock()
		d.Close()
	})
	return nil
}

// ServeViewer owns viewer and blocks for the lifetime of the selected pair.
func (h *Hub) ServeViewer(ctx context.Context, viewer *Endpoint) error {
	if viewer == nil || viewer.conn == nil {
		return errProtocol
	}
	defer viewer.Close()
	stop := context.AfterFunc(ctx, func() { viewer.Close() })
	defer stop()
	m, e := viewer.conn.read()
	if e != nil {
		return e
	}
	if m.Method != "connect" || len(m.ID) == 0 {
		return errProtocol
	}
	p := m.Params
	if h.Authorize == nil || p.Authorization == "" || !h.Authorize(viewer.id, p.Peer, p.Profile, p.Authorization) {
		_ = viewer.conn.send(message{ID: m.ID, Error: &fault{Code: 403, Message: "Forbidden"}})
		return errors.New("rtc: connect denied")
	}
	h.mu.Lock()
	reg := h.devices[p.Peer]
	delete(h.devices, p.Peer)
	h.mu.Unlock()
	if reg == nil {
		_ = viewer.conn.send(message{ID: m.ID, Error: &fault{Code: 480, Message: "Device unavailable"}})
		return errors.New("rtc: device unavailable")
	}
	defer reg.stop()
	d := reg.device
	defer d.Close()
	stopDevice := context.AfterFunc(ctx, func() { d.Close() })
	defer stopDevice()
	return bridge(ctx, d, viewer, h.Servers, m)
}
