package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"encoding/xml"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The library builds each session's HTTP client from a clone of
// http.DefaultTransport. This program taps the dialers of that default
// transport, so every SOAP exchange of every session passes through a
// tapConn. The tap parses the bytes as HTTP/1.1 and keeps the XML bodies
// for the Debug section. TLS is done here so https calls are readable too.

const (
	wireLimit     = 200
	wireBodyLimit = 256 << 10
)

type wireEntry struct {
	Time     string `json:"time"`
	Method   string `json:"method"`
	URL      string `json:"url"`
	Action   string `json:"action,omitempty"`
	Status   string `json:"status,omitempty"`
	Fault    string `json:"fault,omitempty"`
	Error    string `json:"error,omitempty"`
	Request  string `json:"request"`
	Response string `json:"response,omitempty"`
}

type wireLog struct {
	mu       sync.Mutex
	entries  []wireEntry
	secrets  []string
	insecure atomic.Bool
}

var (
	wire        = &wireLog{}
	installWire sync.Once
)

// install puts the tap on http.DefaultTransport. Sessions opened later
// clone it with the tap in place.
func (w *wireLog) install() {
	installWire.Do(func() {
		base, ok := http.DefaultTransport.(*http.Transport)
		if !ok {
			return
		}
		dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
		base.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dialer.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return w.tap(conn, "http"), nil
		}
		base.DialTLSContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dialer.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			host, _, _ := net.SplitHostPort(addr)
			tc := tls.Client(conn, &tls.Config{
				ServerName: host,
				// The session's TLS setting is copied here at connect,
				// because a custom TLS dialer replaces TLSClientConfig.
				InsecureSkipVerify: w.insecure.Load(),
				NextProtos:         []string{"http/1.1"},
			})
			if err := tc.HandshakeContext(ctx); err != nil {
				conn.Close()
				return nil, err
			}
			return w.tap(tc, "https"), nil
		}
		base.ForceAttemptHTTP2 = false
	})
}

// addSecret remembers a password so every later entry redacts it.
func (w *wireLog) addSecret(secret string) {
	if secret == "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, have := range w.secrets {
		if have == secret {
			return
		}
	}
	w.secrets = append(w.secrets, secret)
}

func (w *wireLog) add(e wireEntry) {
	w.mu.Lock()
	defer w.mu.Unlock()
	e.URL = w.redactLocked(e.URL)
	e.Request = w.redactLocked(e.Request)
	e.Response = w.redactLocked(e.Response)
	e.Fault = w.redactLocked(e.Fault)
	e.Error = w.redactLocked(e.Error)
	w.entries = append(w.entries, e)
	if len(w.entries) > wireLimit {
		w.entries = append([]wireEntry(nil), w.entries[len(w.entries)-wireLimit:]...)
	}
}

// newest returns the entries, newest first.
func (w *wireLog) newest() []wireEntry {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]wireEntry, len(w.entries))
	for i, e := range w.entries {
		out[len(out)-1-i] = e
	}
	return out
}

func (w *wireLog) clear() {
	w.mu.Lock()
	w.entries = nil
	w.mu.Unlock()
}

var (
	passwordElement = regexp.MustCompile(`(?s)(<(?:[A-Za-z_][\w.-]*:)?Password\b[^>]*>)(.*?)(</(?:[A-Za-z_][\w.-]*:)?Password>)`)
	rtspUserinfo    = regexp.MustCompile(`(?i)(rtsps?://)[^/\s<>"'@]*@`)
)

// redact removes Password element values (PasswordText, PasswordDigest,
// and user passwords), RTSP userinfo, and any known password string.
func redactXML(s string, secrets []string) string {
	if s == "" {
		return s
	}
	s = passwordElement.ReplaceAllString(s, "${1}REDACTED${3}")
	s = rtspUserinfo.ReplaceAllString(s, "${1}REDACTED@")
	for _, secret := range secrets {
		s = strings.ReplaceAll(s, secret, "REDACTED")
		var esc bytes.Buffer
		_ = xml.EscapeText(&esc, []byte(secret))
		if esc.String() != secret {
			s = strings.ReplaceAll(s, esc.String(), "REDACTED")
		}
	}
	return s
}

func (w *wireLog) redactLocked(s string) string {
	return redactXML(s, w.secrets)
}

type tapConn struct {
	net.Conn
	out       *io.PipeWriter
	in        *io.PipeWriter
	closeOnce sync.Once
}

func (c *tapConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 {
		_, _ = c.out.Write(p[:n])
	}
	return n, err
}

func (c *tapConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		_, _ = c.in.Write(p[:n])
	}
	return n, err
}

func (c *tapConn) Close() error {
	c.closeOnce.Do(func() {
		c.out.Close()
		c.in.Close()
	})
	return c.Conn.Close()
}

type wireRequest struct {
	when   time.Time
	method string
	url    string
	action string
	body   string
	soap   bool
}

// tap copies both directions of conn into two parsers. A parser that
// fails keeps draining its pipe, so the connection never blocks on it.
func (w *wireLog) tap(conn net.Conn, scheme string) net.Conn {
	outR, outW := io.Pipe()
	inR, inW := io.Pipe()
	reqs := make(chan wireRequest, 16)
	go func() {
		defer close(reqs)
		br := bufio.NewReader(outR)
		for {
			req, err := http.ReadRequest(br)
			if err != nil {
				_, _ = io.Copy(io.Discard, br)
				return
			}
			body, _ := io.ReadAll(io.LimitReader(req.Body, wireBodyLimit))
			_, _ = io.Copy(io.Discard, req.Body)
			req.Body.Close()
			ct := req.Header.Get("Content-Type")
			wr := wireRequest{
				when:   time.Now(),
				method: req.Method,
				url:    scheme + "://" + req.Host + req.URL.RequestURI(),
				action: soapAction(ct, req.Header.Get("SOAPAction")),
				body:   string(body),
				soap:   isSOAP(ct, body),
			}
			reqs <- wr
		}
	}()
	go func() {
		br := bufio.NewReader(inR)
		for wr := range reqs {
			resp, err := http.ReadResponse(br, &http.Request{Method: wr.method})
			if err != nil {
				if wr.soap {
					w.add(wireEntry{Time: wr.when.UTC().Format(time.RFC3339Nano), Method: wr.method, URL: wr.url, Action: wr.action, Request: wr.body, Error: "no response: " + err.Error()})
				}
				break
			}
			var reader io.Reader = resp.Body
			if strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") {
				if gz, gzErr := gzip.NewReader(resp.Body); gzErr == nil {
					reader = gz
				}
			}
			body, _ := io.ReadAll(io.LimitReader(reader, wireBodyLimit))
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if wr.soap {
				w.add(wireEntry{
					Time:     wr.when.UTC().Format(time.RFC3339Nano),
					Method:   wr.method,
					URL:      wr.url,
					Action:   wr.action,
					Status:   resp.Status,
					Fault:    faultText(body),
					Request:  wr.body,
					Response: string(body),
				})
			}
		}
		// Keep reading so the connection never waits on the tap.
		go func() { _, _ = io.Copy(io.Discard, br) }()
		for range reqs {
		}
	}()
	return &tapConn{Conn: conn, out: outW, in: inW}
}

func isSOAP(contentType string, body []byte) bool {
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "soap+xml") || strings.Contains(ct, "text/xml") {
		return true
	}
	return bytes.Contains(body, []byte("Envelope"))
}

func soapAction(contentType, header string) string {
	if header != "" {
		return strings.Trim(header, `"`)
	}
	for _, part := range strings.Split(contentType, ";") {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(strings.ToLower(part), "action=") {
			return strings.Trim(part[len("action="):], `"`)
		}
	}
	return ""
}

// faultText returns the reason of a SOAP 1.2 or 1.1 fault, with the
// subcode values when present.
func faultText(body []byte) string {
	if !bytes.Contains(body, []byte("Fault")) {
		return ""
	}
	dec := xml.NewDecoder(bytes.NewReader(body))
	inFault := false
	var codes []string
	var reason string
	var stack []string
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			stack = append(stack, t.Name.Local)
			if t.Name.Local == "Fault" {
				inFault = true
			}
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if !inFault || len(stack) == 0 {
				continue
			}
			text := strings.TrimSpace(string(t))
			if text == "" {
				continue
			}
			switch stack[len(stack)-1] {
			case "Value":
				codes = append(codes, text)
			case "Text", "faultstring":
				if reason == "" {
					reason = text
				}
			case "faultcode":
				codes = append(codes, text)
			}
		}
	}
	if !inFault {
		return ""
	}
	out := reason
	if len(codes) > 0 {
		out = strings.Join(codes, " / ") + ": " + reason
	}
	if out == "" {
		out = "SOAP fault"
	}
	return out
}
