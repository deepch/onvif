// Package wss shares the authenticated WebSocket handshake between ONVIF services.
package wss

import (
	"context"
	"crypto/tls"
	"errors"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/gorilla/websocket"
)

func Dial(ctx context.Context, address, protocol, token string, config *tls.Config) (*websocket.Conn, error) {
	u, e := url.Parse(address)
	if e != nil || u.Scheme != "wss" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("onvif: expected wss URL without credentials")
	}
	cfg := &tls.Config{}
	if config != nil {
		cfg = config.Clone()
	}
	if cfg.InsecureSkipVerify || cfg.ServerName != "" && cfg.ServerName != u.Hostname() {
		return nil, errors.New("onvif: server certificate verification required")
	}
	cfg.ServerName = u.Hostname()
	cfg.MinVersion = max(cfg.MinVersion, tls.VersionTLS12)
	cfg.NextProtos = []string{"http/1.1"}
	h := http.Header{}
	if token != "" {
		h.Set("Authorization", "Bearer "+token)
	} else if len(cfg.Certificates) == 0 && cfg.GetClientCertificate == nil {
		return nil, errors.New("onvif: missing authentication")
	}
	dialer := websocket.Dialer{TLSClientConfig: cfg, HandshakeTimeout: 10 * time.Second, Subprotocols: []string{protocol}}
	c, resp, e := dialer.DialContext(ctx, address, h)
	if e != nil {
		if resp != nil {
			resp.Body.Close()
		}
		return nil, e
	}
	if c.Subprotocol() != protocol {
		c.Close()
		return nil, errors.New("onvif: wrong WebSocket subprotocol")
	}
	c.SetReadLimit(1 << 20)
	return c, nil
}

func Accept(w http.ResponseWriter, r *http.Request, protocol string, verify func(*http.Request) bool) (*websocket.Conn, error) {
	if r.TLS == nil || r.TLS.Version < tls.VersionTLS12 || !slices.Contains(websocket.Subprotocols(r), protocol) {
		http.Error(w, "TLS and a supported subprotocol are required", 400)
		return nil, errors.New("onvif: invalid upgrade")
	}
	if verify == nil || !verify(r) {
		http.Error(w, "unauthorized", 401)
		return nil, errors.New("onvif: unauthorized")
	}
	u := websocket.Upgrader{Subprotocols: []string{protocol}, HandshakeTimeout: 10 * time.Second}
	c, e := u.Upgrade(w, r, nil)
	if e == nil {
		c.SetReadLimit(1 << 20)
	}
	return c, e
}

// Maintain retries a device connection with an individual ascending interval.
func Maintain(ctx context.Context, serve func(context.Context) error, report func(error)) error {
	base := time.Second + time.Duration(rand.Int64N(int64(2*time.Second)))
	delay := base
	for ctx.Err() == nil {
		start := time.Now()
		e := serve(ctx)
		if ctx.Err() != nil {
			break
		}
		if report != nil {
			report(e)
		}
		if time.Since(start) >= 30*time.Second {
			delay = base
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		delay = min(30*time.Second, 2*delay)
	}
	return ctx.Err()
}
