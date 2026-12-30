// Package uplink serves ONVIF HTTP requests on a device-initiated TLS
// connection following ONVIF Uplink 26.06 section 5.1.1.
package uplink

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/deepch/onvif/internal/wss"
	"github.com/gorilla/websocket"
	"golang.org/x/net/http2"
)

const protocol = "h2c-reverse"

// stream joins binary WebSocket payloads into a byte stream. HTTP/2 frame
// boundaries are independent of WebSocket message boundaries.
type stream struct {
	net.Conn
	ws     *websocket.Conn
	reader io.Reader
}

func wrap(ws *websocket.Conn) *stream { return &stream{Conn: ws.UnderlyingConn(), ws: ws} }
func (s *stream) Read(p []byte) (int, error) {
	for {
		if s.reader == nil {
			kind, r, e := s.ws.NextReader()
			if e != nil {
				return 0, e
			}
			if kind != websocket.BinaryMessage {
				return 0, errors.New("uplink: expected binary data")
			}
			s.reader = r
		}
		n, e := s.reader.Read(p)
		if e != io.EOF {
			return n, e
		}
		s.reader = nil
		if n > 0 {
			return n, nil
		}
	}
}
func (s *stream) Write(p []byte) (int, error) {
	total := len(p)
	for len(p) > 0 {
		n := min(len(p), 64<<10)
		s.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if e := s.ws.WriteMessage(websocket.BinaryMessage, p[:n]); e != nil {
			return total - len(p), e
		}
		p = p[n:]
	}
	return total, nil
}

// Accept upgrades an incoming device request. Verify must authenticate and
// authorize the device before upgrade. The caller owns the returned connection.
// Use it as http.Client.Transport. It never dials an advertised service address.
func Accept(w http.ResponseWriter, r *http.Request, verify func(*http.Request) bool) (*http.ClientConn, error) {
	var conn net.Conn
	if strings.EqualFold(r.Header.Get("Upgrade"), protocol) {
		native, e := acceptNative(w, r, verify)
		if e != nil {
			return nil, e
		}
		conn = native
	} else {
		ws, e := wss.Accept(w, r, protocol, verify)
		if e != nil {
			return nil, e
		}
		conn = wrap(ws)
	}
	protocols := &http.Protocols{}
	protocols.SetUnencryptedHTTP2(true)
	t := http.Transport{Protocols: protocols, HTTP2: &http.HTTP2Config{SendPingTimeout: 15 * time.Second, PingTimeout: 10 * time.Second, WriteByteTimeout: 10 * time.Second},
		DialContext: func(context.Context, string, string) (net.Conn, error) { return conn, nil }}
	cc, e := t.NewClientConn(r.Context(), "http", r.Host)
	if e != nil {
		conn.Close()
	}
	return cc, e
}

// Device exposes only Handler to the authenticated cloud. Provide a dedicated
// handler restricted to the configured Uplink UserLevel. Token runs on every
// connection attempt. Omit it for client certificate authentication.
type Device struct {
	URL     string
	TLS     *tls.Config
	Token   func(context.Context) (string, error)
	Handler http.Handler
}

// Serve connects once and blocks until cancellation or disconnection.
func (d Device) Serve(ctx context.Context) error {
	if d.Handler == nil {
		return errors.New("uplink: handler required")
	}
	var token string
	if d.Token != nil {
		var e error
		token, e = d.Token(ctx)
		if e != nil {
			return e
		}
		if token == "" {
			return errors.New("uplink: empty token")
		}
	}
	u, e := url.Parse(d.URL)
	if e != nil {
		return errors.New("uplink: invalid address")
	}
	var conn net.Conn
	if u.Scheme == "https" {
		conn, e = d.native(ctx, u, token)
		if e != nil {
			return e
		}
	} else {
		ws, err := wss.Dial(ctx, d.URL, protocol, token, d.TLS)
		if err != nil {
			return err
		}
		conn = wrap(ws)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	srv := http2.Server{ReadIdleTimeout: 15 * time.Second, PingTimeout: 10 * time.Second, WriteByteTimeout: 10 * time.Second}
	srv.ServeConn(conn, &http2.ServeConnOpts{Context: ctx, Handler: d.Handler})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return io.ErrUnexpectedEOF
}

// Run maintains one uplink until cancellation. report may be nil. Backoff
// resets after a stable connection, and is capped at 30 seconds.
func (d Device) Run(ctx context.Context, report func(error)) error {
	return wss.Maintain(ctx, d.Serve, report)
}
