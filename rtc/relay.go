package rtc

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"time"

	"github.com/deepch/onvif/internal/wss"
	"github.com/pion/webrtc/v4"
)

// Endpoint is an authenticated registration owned by the caller until Relay.
type Endpoint struct {
	id   string
	conn *socket
}

func (p *Endpoint) Close() error { return p.conn.Close() }

// Accept authenticates the upgrade and completes one registration. Assign
// id from a trusted identity. Verify must validate the Bearer token and role.
func Accept(w http.ResponseWriter, r *http.Request, id string, verify func(*http.Request) bool) (*Endpoint, error) {
	if id == "" {
		http.Error(w, "unknown endpoint", 401)
		return nil, errProtocol
	}
	ws, e := wss.Accept(w, r, protocol, verify)
	if e != nil {
		return nil, e
	}
	c := &socket{Conn: ws}
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	m, e := c.read()
	if e != nil || m.Method != "register" || len(m.ID) == 0 {
		c.Close()
		return nil, errProtocol
	}
	c.SetReadDeadline(time.Time{})
	if e = c.send(message{ID: m.ID, Result: &params{ID: id}}); e != nil {
		c.Close()
		return nil, e
	}
	return &Endpoint{id, c}, nil
}

// Relay pairs one device and one viewer and closes both endpoints on return.
// authorize verifies the connect token for this exact viewer, device and profile.
// Provide ICE servers trusted by both peers. Set a deadline for session expiry.
func Relay(ctx context.Context, device, viewer *Endpoint, servers []webrtc.ICEServer, authorize func(viewerID, deviceID, profile, token string) bool) error {
	if device == nil || viewer == nil || device == viewer {
		return errProtocol
	}
	closeBoth := func() { device.Close(); viewer.Close() }
	defer closeBoth()
	stop := context.AfterFunc(ctx, closeBoth)
	defer stop()
	v := viewer.conn
	m, e := v.read()
	if e != nil {
		return e
	}
	if m.Method != "connect" || len(m.ID) == 0 {
		return errProtocol
	}
	if m.Params.Peer != device.id || authorize == nil || m.Params.Authorization == "" || !authorize(viewer.id, device.id, m.Params.Profile, m.Params.Authorization) {
		_ = v.send(message{ID: m.ID, Error: &fault{Code: 403, Message: "Forbidden"}})
		return errors.New("rtc: connect denied")
	}
	return bridge(ctx, device, viewer, servers, m)
}
func bridge(ctx context.Context, device, viewer *Endpoint, servers []webrtc.ICEServer, m message) error {
	d, v := device.conn, viewer.conn
	closeBoth := func() { device.Close(); viewer.Close() }
	var e error
	session := params{Session: rand.Text(), Profile: m.Params.Profile, Servers: servers}
	if e = d.request("1", "connect", session); e != nil {
		return e
	}
	if _, e = d.result("1"); e != nil {
		_ = v.send(message{ID: m.ID, Error: &fault{Code: 480, Message: "Device unavailable"}})
		return e
	}
	session.Profile = ""
	if e = v.send(message{ID: m.ID, Result: &session}); e != nil {
		return e
	}
	done := make(chan error, 2)
	go func() { done <- forward(d, v, session.Session, true) }()
	go func() { done <- forward(v, d, session.Session, false) }()
	e = <-done
	closeBoth()
	<-done
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return e
}

func forward(from, to *socket, session string, device bool) error {
	negotiated := false
	for {
		m, e := from.read()
		if e != nil {
			return e
		}
		if m.Params != nil && m.Params.Session != session {
			return errProtocol
		}
		switch {
		case m.Method == "trickle" && m.Params.Candidate != nil && len(m.ID) == 0:
		case device && !negotiated && m.Method == "invite" && m.Params.Offer != "" && len(m.ID) > 0:
			negotiated = true
		case !device && !negotiated && m.Result != nil && m.Result.Answer != "":
			negotiated = true
		default:
			return errProtocol
		}
		if e = to.send(m); e != nil {
			return e
		}
	}
}
