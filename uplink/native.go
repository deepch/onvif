package uplink

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// buffered preserves any HTTP/2 preface bytes already read during upgrade.
type buffered struct {
	net.Conn
	reader *bufio.Reader
}

func (c *buffered) Read(p []byte) (int, error) { return c.reader.Read(p) }

func upgrade(h http.Header) bool {
	if !strings.EqualFold(h.Get("Upgrade"), protocol) {
		return false
	}
	for _, line := range h.Values("Connection") {
		for _, field := range strings.Split(line, ",") {
			if strings.EqualFold(strings.TrimSpace(field), "upgrade") {
				return true
			}
		}
	}
	return false
}

func acceptNative(w http.ResponseWriter, r *http.Request, verify func(*http.Request) bool) (net.Conn, error) {
	if r.Method != "GET" || r.ProtoMajor != 1 || r.ProtoMinor != 1 || r.TLS == nil || r.TLS.Version < tls.VersionTLS12 || r.ContentLength != 0 || !upgrade(r.Header) {
		http.Error(w, "invalid upgrade", 400)
		return nil, errors.New("uplink: invalid native upgrade")
	}
	if verify == nil || !verify(r) {
		http.Error(w, "unauthorized", 401)
		return nil, errors.New("uplink: unauthorized")
	}
	conn, rw, e := http.NewResponseController(w).Hijack()
	if e != nil {
		return nil, e
	}
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, e = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: h2c-reverse\r\n\r\n"); e == nil {
		e = rw.Flush()
	}
	if e != nil {
		conn.Close()
		return nil, e
	}
	conn.SetDeadline(time.Time{})
	return &buffered{conn, rw.Reader}, nil
}

func (d Device) native(ctx context.Context, u *url.URL, token string) (net.Conn, error) {
	if u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("uplink: invalid HTTPS URL")
	}
	cfg := &tls.Config{}
	if d.TLS != nil {
		cfg = d.TLS.Clone()
	}
	if cfg.InsecureSkipVerify || cfg.ServerName != "" && cfg.ServerName != u.Hostname() {
		return nil, errors.New("uplink: server verification required")
	}
	if token == "" && len(cfg.Certificates) == 0 && cfg.GetClientCertificate == nil {
		return nil, errors.New("uplink: authentication required")
	}
	cfg.ServerName = u.Hostname()
	cfg.MinVersion = max(cfg.MinVersion, tls.VersionTLS12)
	cfg.NextProtos = []string{"http/1.1"}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	handshake, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	dialer := tls.Dialer{Config: cfg}
	conn, e := dialer.DialContext(handshake, "tcp", net.JoinHostPort(u.Hostname(), port))
	if e != nil {
		return nil, e
	}
	ok := false
	defer func() {
		if !ok {
			conn.Close()
		}
	}()
	stop := context.AfterFunc(handshake, func() { conn.Close() })
	defer stop()
	deadline, _ := handshake.Deadline()
	conn.SetDeadline(deadline)
	req, e := http.NewRequestWithContext(handshake, "GET", u.String(), nil)
	if e != nil {
		return nil, e
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", protocol)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if e = req.Write(conn); e != nil {
		return nil, e
	}
	reader := bufio.NewReader(conn)
	// Cap the upgrade response without limiting the subsequent HTTP/2 stream.
	var headers strings.Builder
	for headers.Len() < 65536 {
		line, e := reader.ReadSlice('\n')
		if e != nil {
			return nil, e
		}
		headers.Write(line)
		if string(line) == "\r\n" {
			break
		}
	}
	resp, e := http.ReadResponse(bufio.NewReader(strings.NewReader(headers.String())), req)
	if e != nil || resp.StatusCode != 101 || !upgrade(resp.Header) {
		return nil, errors.New("uplink: native upgrade rejected")
	}
	if !stop() {
		return nil, handshake.Err()
	}
	conn.SetDeadline(time.Time{})
	ok = true
	return &buffered{conn, reader}, nil
}
