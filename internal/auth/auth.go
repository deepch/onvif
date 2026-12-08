// Package auth is the ONVIF authentication ladder.
//
// auto tries one mode at a time: UsernameToken PasswordDigest, then HTTP
// Digest, then PasswordText, then HTTP Basic. The mode that succeeds is
// remembered and used on the next call. HTTP 401 or a SOAP NotAuthorized
// fault tries the next mode once. Any other result stops the ladder.
//
// A request never sends HTTP Digest and a UsernameToken together.
// HTTP Digest selects MD5 before any other algorithm.
//
// Created comes from an injected clock plus the offset learned from one
// device UTC time. The digest hashes that exact Created string. A
// PasswordDigest request also carries a wsu:Timestamp with the same Created
// and an Expires five minutes later; the Timestamp is not hashed.
package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

const (
	nonceSize  = 16
	cnonceSize = 8
)

// Mode names one authentication method.
type Mode string

const (
	// ModeAuto tries PasswordDigest, HTTP Digest, PasswordText, and HTTP
	// Basic, in that order. It remembers the mode that succeeded.
	ModeAuto Mode = "auto"

	// ModePasswordDigest sends a WS-Security UsernameToken PasswordDigest.
	ModePasswordDigest Mode = "password-digest"

	// ModeHTTPDigest sends an HTTP Digest Authorization header.
	// MD5 is selected before any other algorithm.
	ModeHTTPDigest Mode = "http-digest"

	// ModePasswordText sends a WS-Security UsernameToken PasswordText.
	ModePasswordText Mode = "password-text"

	// ModeHTTPBasic sends an HTTP Basic Authorization header.
	ModeHTTPBasic Mode = "http-basic"
)

// ErrNotAuthorized is returned when every tried mode is rejected.
// A mode is rejected by HTTP 401 or by a SOAP NotAuthorized fault.
var ErrNotAuthorized = errors.New("auth: not authorized")

// Client authenticates requests to one device.
//
// A Client is safe for concurrent use. The lock covers the remembered
// mode, the digest challenge and its nonce counter, and the clock, but
// never an HTTP exchange. A slow call, such as a PullMessages long poll,
// does not hold up other calls to the same device.
type Client struct {
	username string
	password string
	mode     Mode

	clock  func() time.Time
	offset time.Duration
	random io.Reader

	mu         sync.Mutex
	remembered Mode
	digest     *digestChallenge
	nc         uint32
}

// New returns a client that uses ModeAuto.
// username and password are sent only as the selected mode requires.
func New(username, password string) *Client {
	return &Client{
		username: username,
		password: password,
		mode:     ModeAuto,
	}
}

// SetMode selects the mode used by Do.
// ModeAuto is the ladder. Any other known mode is used alone.
func (c *Client) SetMode(mode Mode) error {
	switch mode {
	case ModeAuto, ModePasswordDigest, ModeHTTPDigest, ModePasswordText, ModeHTTPBasic:
	default:
		return fmt.Errorf("auth: unknown mode %q", mode)
	}
	c.mu.Lock()
	c.mode = mode
	c.mu.Unlock()
	return nil
}

// SetClock sets the clock used to build Created.
// Tests pass a fixed clock. A nil clock uses time.Now.
// The clock must not call this client.
func (c *Client) SetClock(now func() time.Time) {
	c.mu.Lock()
	c.clock = now
	c.mu.Unlock()
}

// SetDeviceTime records the gap between local time and one device UTC time.
//
// deviceUTC is the UTC time from one GetSystemDateAndTime.
// sampledLocal is the local clock at the moment that device time was read.
// The offset is deviceUTC minus sampledLocal. Created is the injected
// clock plus that offset, written in UTC.
func (c *Client) SetDeviceTime(deviceUTC, sampledLocal time.Time) {
	c.mu.Lock()
	c.offset = deviceUTC.Sub(sampledLocal)
	c.mu.Unlock()
}

// SetRandom sets the reader for nonce bytes.
// PasswordDigest reads 16 bytes. HTTP Digest reads 8 bytes for the cnonce.
// A nil reader uses crypto/rand.
func (c *Client) SetRandom(r io.Reader) {
	c.mu.Lock()
	c.random = r
	c.mu.Unlock()
}

// Remembered returns the mode ModeAuto kept after a success.
// The zero Mode means no call has succeeded yet.
func (c *Client) Remembered() Mode {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.remembered
}

type decision int

const (
	decisionNext decision = iota
	decisionSuccess
	decisionStop
)

// Do sends req with the configured mode.
//
// ModeAuto tries PasswordDigest, HTTP Digest, PasswordText, and HTTP
// Basic. Each mode is tried once. HTTP 401 or a SOAP NotAuthorized fault
// tries the next mode. A 2xx result, or a SOAP fault other than
// NotAuthorized, stops the ladder. The successful mode is remembered and
// the next Do starts there. A later 401 or NotAuthorized continues with
// the modes after the remembered one.
//
// HTTP Digest answers a 401 challenge. That challenge request carries no
// UsernameToken. MD5 is chosen before SHA-256 and SHA-512-256.
//
// Created is the injected clock plus the device offset. The PasswordDigest
// hashes the exact Created string placed in the element.
//
// On success Do returns the response and a nil error. When every mode is
// rejected it returns ErrNotAuthorized and the last response. The caller
// closes a non-nil response body in both cases. A transport error stops
// the ladder and returns that error.
func (c *Client) Do(ctx context.Context, client *http.Client, req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, errors.New("auth: nil request")
	}
	if ctx == nil {
		ctx = req.Context()
	}
	if client == nil {
		client = &http.Client{}
	}
	body, err := readRequestBody(req)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	modes := c.modes()
	c.mu.Unlock()

	var last *http.Response
	for _, mode := range modes {
		resp, dec, err := c.attempt(ctx, client, req, body, mode)
		if err != nil {
			if last != nil && last.Body != nil {
				last.Body.Close()
			}
			return nil, err
		}
		if last != nil && last.Body != nil {
			last.Body.Close()
		}
		last = resp
		switch dec {
		case decisionSuccess:
			c.mu.Lock()
			if c.mode == ModeAuto || c.mode == "" {
				c.remembered = mode
			}
			c.mu.Unlock()
			return resp, nil
		case decisionStop:
			return resp, nil
		}
	}
	return last, ErrNotAuthorized
}

func (c *Client) modes() []Mode {
	order := []Mode{ModePasswordDigest, ModeHTTPDigest, ModePasswordText, ModeHTTPBasic}
	if c.mode != ModeAuto && c.mode != "" {
		return []Mode{c.mode}
	}
	if c.remembered == "" {
		return order
	}
	for i, mode := range order {
		if mode == c.remembered {
			return order[i:]
		}
	}
	return order
}

func (c *Client) attempt(ctx context.Context, client *http.Client, req *http.Request, body []byte, mode Mode) (*http.Response, decision, error) {
	switch mode {
	case ModePasswordDigest:
		return c.attemptSOAP(ctx, client, req, body, true)
	case ModePasswordText:
		return c.attemptSOAP(ctx, client, req, body, false)
	case ModeHTTPDigest:
		return c.attemptDigest(ctx, client, req, body)
	case ModeHTTPBasic:
		return c.attemptBasic(ctx, client, req, body)
	default:
		return nil, decisionStop, fmt.Errorf("auth: unknown mode %q", mode)
	}
}

func (c *Client) attemptSOAP(ctx context.Context, client *http.Client, req *http.Request, body []byte, digest bool) (*http.Response, decision, error) {
	c.mu.Lock()
	secured, err := c.secureBody(body, digest)
	c.mu.Unlock()
	if err != nil {
		return nil, decisionStop, err
	}
	resp, respBody, err := c.send(ctx, client, req, secured, "")
	if err != nil {
		return nil, decisionStop, err
	}
	c.mu.Lock()
	c.noteChallenge(resp)
	c.mu.Unlock()
	return resp, decide(resp.StatusCode, respBody), nil
}

func (c *Client) attemptBasic(ctx context.Context, client *http.Client, req *http.Request, body []byte) (*http.Response, decision, error) {
	resp, respBody, err := c.send(ctx, client, req, body, basicValue(c.username, c.password))
	if err != nil {
		return nil, decisionStop, err
	}
	return resp, decide(resp.StatusCode, respBody), nil
}

func (c *Client) attemptDigest(ctx context.Context, client *http.Client, req *http.Request, body []byte) (*http.Response, decision, error) {
	c.mu.Lock()
	known := c.digest != nil
	c.mu.Unlock()
	if !known {
		resp, respBody, err := c.send(ctx, client, req, body, "")
		if err != nil {
			return nil, decisionStop, err
		}
		if resp.StatusCode != http.StatusUnauthorized {
			return resp, decide(resp.StatusCode, respBody), nil
		}
		ch := chooseChallenge(resp.Header)
		if ch == nil {
			return resp, decisionNext, nil
		}
		c.mu.Lock()
		c.keepChallenge(ch)
		c.mu.Unlock()
		resp.Body.Close()
	}
	return c.sendDigest(ctx, client, req, body, false)
}

func (c *Client) sendDigest(ctx context.Context, client *http.Client, req *http.Request, body []byte, retried bool) (*http.Response, decision, error) {
	c.mu.Lock()
	header, err := c.digestHeader(req)
	c.mu.Unlock()
	if err != nil {
		return nil, decisionStop, err
	}
	resp, respBody, err := c.send(ctx, client, req, body, header)
	if err != nil {
		return nil, decisionStop, err
	}
	if !retried && resp.StatusCode == http.StatusUnauthorized {
		if next := chooseChallenge(resp.Header); next != nil && next.stale {
			c.mu.Lock()
			c.keepChallenge(next)
			c.mu.Unlock()
			resp.Body.Close()
			return c.sendDigest(ctx, client, req, body, true)
		}
	}
	return resp, decide(resp.StatusCode, respBody), nil
}

func (c *Client) secureBody(body []byte, digest bool) ([]byte, error) {
	env, ns, err := findEnvelope(string(body))
	if err != nil {
		return nil, err
	}
	var nonce []byte
	var created, expires string
	if digest {
		nonce, err = c.readRandom(nonceSize)
		if err != nil {
			return nil, err
		}
		now := c.deviceNow()
		created = formatTime(now)
		expires = formatTime(now.Add(timestampTTL))
	}
	block := usernameToken(env.prefix, ns, c.username, c.password, digest, nonce, created, expires)
	return insertSecurity(string(body), env, block)
}

// timestampTTL is the gap between wsu:Timestamp Created and Expires. The
// UsernameToken profile, section 3.1, gives five minutes as the guideline
// freshness window for rejecting stale tokens.
const timestampTTL = 5 * time.Minute

// deviceNow is the injected clock plus the device offset, in UTC.
func (c *Client) deviceNow() time.Time {
	now := time.Now()
	if c.clock != nil {
		now = c.clock()
	}
	return now.Add(c.offset).UTC()
}

// formatTime writes t as xsd:dateTime in UTC with whole seconds.
func formatTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

func (c *Client) readRandom(n int) ([]byte, error) {
	buf := make([]byte, n)
	r := c.random
	if r == nil {
		r = rand.Reader
	}
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, fmt.Errorf("auth: read nonce: %w", err)
	}
	return buf, nil
}

func (c *Client) noteChallenge(resp *http.Response) {
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		return
	}
	if ch := chooseChallenge(resp.Header); ch != nil {
		c.keepChallenge(ch)
	}
}

func (c *Client) keepChallenge(ch *digestChallenge) {
	if c.digest == nil || c.digest.nonce != ch.nonce {
		c.nc = 0
	}
	c.digest = ch
}

func (c *Client) send(ctx context.Context, client *http.Client, orig *http.Request, body []byte, authorization string) (*http.Response, []byte, error) {
	req := orig.Clone(ctx)
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	req.TransferEncoding = nil
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(body)), nil
	}
	if authorization == "" {
		req.Header.Del("Authorization")
	} else {
		req.Header.Set("Authorization", authorization)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	respBody, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return nil, nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(respBody))
	resp.ContentLength = int64(len(respBody))
	return resp, respBody, nil
}

func readRequestBody(req *http.Request) ([]byte, error) {
	if req.Body == nil {
		return nil, nil
	}
	body, err := io.ReadAll(req.Body)
	req.Body.Close()
	if err != nil {
		return nil, err
	}
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	req.TransferEncoding = nil
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(body)), nil
	}
	return body, nil
}

func decide(status int, body []byte) decision {
	if status == http.StatusUnauthorized || isNotAuthorizedFault(body) {
		return decisionNext
	}
	if status >= 200 && status < 300 {
		return decisionSuccess
	}
	if isSOAPFault(body) {
		// The device accepted the credentials and rejected the call
		// for another reason. That mode is kept.
		return decisionSuccess
	}
	return decisionStop
}
