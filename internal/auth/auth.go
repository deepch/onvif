// Package auth is the ONVIF authentication ladder.
//
// auto tries one mode at a time: UsernameToken PasswordDigest, then HTTP
// Digest, and, only over HTTPS, PasswordText and then HTTP Basic. Over
// plain HTTP the ladder never falls through to a mode that sends the
// password in the clear; PasswordText and HTTP Basic are used there only
// when the caller selects them with SetMode. The mode that succeeds is
// remembered and used on the next call. HTTP 401 or a SOAP NotAuthorized
// fault tries the next mode once. Any other result stops the ladder.
//
// A remembered mode below PasswordDigest is not permanent. A new device
// time, or five minutes, sends the next call from the top of the ladder
// again, so a path that fell back while the clock was unknown climbs back.
//
// The request is built per attempt by the Exchange, so the WS-Security
// header is written by the SOAP encoder rather than spliced into a body.
//
// A request never sends HTTP Digest and a UsernameToken together.
// HTTP Digest selects MD5 before any other algorithm.
//
// Created comes from an injected clock plus the offset learned from one
// device UTC time. The digest hashes that exact Created string. A
// PasswordDigest request also carries a wsu:Timestamp with the same Created
// and an Expires five minutes later, unless SetTimestamp turns it off; the
// Timestamp is not hashed.
//
// Every response body the ladder reads is capped by SetMaxResponseBytes,
// 4 MiB by default.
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

	"github.com/deepch/onvif/internal/soap"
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

	mu           sync.Mutex
	remembered   Mode
	rememberedAt time.Time
	digest       *digestChallenge
	nc           uint32
	noTimestamp  bool
	maxBody      int64
}

// Exchange builds one HTTP request. security is a complete WS-Security
// header block to place first in the SOAP header, or empty.
type Exchange interface {
	HTTP(ctx context.Context, security string) (*http.Request, error)
}

// climbAfter is how long a remembered mode below PasswordDigest is kept
// before the ladder starts from the top again.
const climbAfter = 5 * time.Minute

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

// SetTimestamp selects whether a PasswordDigest request carries a
// wsu:Timestamp. It does by default. The UsernameToken Created, Nonce,
// and digest are the same either way.
func (c *Client) SetTimestamp(on bool) {
	c.mu.Lock()
	c.noTimestamp = !on
	c.mu.Unlock()
}

// SetMaxResponseBytes caps every response body the ladder reads. Zero or
// less uses soap.DefaultMaxResponseBytes, 4 MiB. A longer body with a
// status below 400 fails Do with an error that matches
// soap.ErrResponseTooLarge. A longer body with a status of 400 or higher
// is dropped, and the status alone decides the next step; reading the
// body of such a response returns the soap.ErrResponseTooLarge error.
func (c *Client) SetMaxResponseBytes(n int64) {
	c.mu.Lock()
	c.maxBody = n
	c.mu.Unlock()
}

// SetDeviceTime records the gap between local time and one device UTC time.
//
// deviceUTC is the UTC time from one GetSystemDateAndTime.
// sampledLocal is the local clock at the moment that device time was read.
// The offset is deviceUTC minus sampledLocal. Created is the injected
// clock plus that offset, written in UTC.
//
// A remembered mode below PasswordDigest is dropped, so the next call
// tries PasswordDigest again with the new Created.
func (c *Client) SetDeviceTime(deviceUTC, sampledLocal time.Time) {
	c.mu.Lock()
	c.offset = deviceUTC.Sub(sampledLocal)
	if c.remembered != "" && c.remembered != ModePasswordDigest {
		c.remembered = ""
	}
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

// Do sends one request built by ex with the configured mode. secure says
// whether the request goes over TLS; the ladder uses PasswordText and
// HTTP Basic only then.
//
// ModeAuto tries PasswordDigest and HTTP Digest, then, when secure,
// PasswordText and HTTP Basic. Each mode is tried once. HTTP 401 or a
// SOAP NotAuthorized fault tries the next mode. A 2xx result, or a SOAP
// fault other than NotAuthorized, stops the ladder. The successful mode
// is remembered and the next Do starts there. A later 401 or
// NotAuthorized continues with the modes after the remembered one.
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
func (c *Client) Do(ctx context.Context, client *http.Client, ex Exchange, secure bool) (*http.Response, error) {
	if ex == nil {
		return nil, errors.New("auth: nil request")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if client == nil {
		client = &http.Client{}
	}

	c.mu.Lock()
	modes := c.modes(secure)
	c.mu.Unlock()

	var last *http.Response
	for _, mode := range modes {
		resp, dec, err := c.attempt(ctx, client, ex, mode)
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
				if c.remembered != mode {
					c.rememberedAt = c.now()
				}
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

func (c *Client) now() time.Time {
	if c.clock != nil {
		return c.clock()
	}
	return time.Now()
}

// modes is the order Do tries. The cleartext modes are on the automatic
// ladder only over TLS.
func (c *Client) modes(secure bool) []Mode {
	if c.mode != ModeAuto && c.mode != "" {
		return []Mode{c.mode}
	}
	order := []Mode{ModePasswordDigest, ModeHTTPDigest}
	if secure {
		order = append(order, ModePasswordText, ModeHTTPBasic)
	}
	if c.remembered == "" {
		return order
	}
	if c.remembered != ModePasswordDigest && c.now().Sub(c.rememberedAt) >= climbAfter {
		// Try the stronger modes again.
		c.remembered = ""
		return order
	}
	for i, mode := range order {
		if mode == c.remembered {
			return order[i:]
		}
	}
	return order
}

func (c *Client) attempt(ctx context.Context, client *http.Client, ex Exchange, mode Mode) (*http.Response, decision, error) {
	switch mode {
	case ModePasswordDigest:
		return c.attemptSOAP(ctx, client, ex, true)
	case ModePasswordText:
		return c.attemptSOAP(ctx, client, ex, false)
	case ModeHTTPDigest:
		return c.attemptDigest(ctx, client, ex)
	case ModeHTTPBasic:
		return c.attemptBasic(ctx, client, ex)
	default:
		return nil, decisionStop, fmt.Errorf("auth: unknown mode %q", mode)
	}
}

func (c *Client) attemptSOAP(ctx context.Context, client *http.Client, ex Exchange, digest bool) (*http.Response, decision, error) {
	c.mu.Lock()
	security, err := c.securityHeader(digest)
	c.mu.Unlock()
	if err != nil {
		return nil, decisionStop, err
	}
	resp, respBody, err := c.send(ctx, client, ex, security, nil)
	if err != nil {
		return nil, decisionStop, err
	}
	c.mu.Lock()
	c.noteChallenge(resp)
	c.mu.Unlock()
	return resp, decide(resp.StatusCode, respBody), nil
}

func (c *Client) attemptBasic(ctx context.Context, client *http.Client, ex Exchange) (*http.Response, decision, error) {
	value := basicValue(c.username, c.password)
	resp, respBody, err := c.send(ctx, client, ex, "", func(*http.Request) (string, error) { return value, nil })
	if err != nil {
		return nil, decisionStop, err
	}
	return resp, decide(resp.StatusCode, respBody), nil
}

func (c *Client) attemptDigest(ctx context.Context, client *http.Client, ex Exchange) (*http.Response, decision, error) {
	c.mu.Lock()
	known := c.digest != nil
	c.mu.Unlock()
	if !known {
		resp, respBody, err := c.send(ctx, client, ex, "", nil)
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
	return c.sendDigest(ctx, client, ex, false)
}

func (c *Client) sendDigest(ctx context.Context, client *http.Client, ex Exchange, retried bool) (*http.Response, decision, error) {
	header := func(req *http.Request) (string, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.digestHeader(req)
	}
	resp, respBody, err := c.send(ctx, client, ex, "", header)
	if err != nil {
		return nil, decisionStop, err
	}
	if !retried && resp.StatusCode == http.StatusUnauthorized {
		if next := chooseChallenge(resp.Header); next != nil && next.stale {
			c.mu.Lock()
			c.keepChallenge(next)
			c.mu.Unlock()
			resp.Body.Close()
			return c.sendDigest(ctx, client, ex, true)
		}
	}
	return resp, decide(resp.StatusCode, respBody), nil
}

// SecurityHeader returns a WS-Security header block for a SOAP 1.2
// envelope whose prefix is s. digest selects PasswordDigest; otherwise the
// block carries PasswordText.
func (c *Client) SecurityHeader(digest bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.securityHeader(digest)
}

func (c *Client) securityHeader(digest bool) (string, error) {
	var nonce []byte
	var created, expires string
	if digest {
		var err error
		nonce, err = c.readRandom(nonceSize)
		if err != nil {
			return "", err
		}
		now := c.deviceNow()
		created = formatTime(now)
		if !c.noTimestamp {
			expires = formatTime(now.Add(timestampTTL))
		}
	}
	return usernameToken("s", soap12NS, c.username, c.password, digest, nonce, created, expires), nil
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

// send builds the request with security in the SOAP header and, when
// authorization is not nil, the Authorization header it returns. The
// response body is read and kept so the caller can read it again.
func (c *Client) send(ctx context.Context, client *http.Client, ex Exchange, security string, authorization func(*http.Request) (string, error)) (*http.Response, []byte, error) {
	req, err := ex.HTTP(ctx, security)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Del("Authorization")
	if authorization != nil {
		value, err := authorization(req)
		if err != nil {
			return nil, nil, err
		}
		req.Header.Set("Authorization", value)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	c.mu.Lock()
	limit := c.maxBody
	c.mu.Unlock()
	respBody, err := soap.ReadLimited(resp.Body, limit)
	resp.Body.Close()
	if err != nil {
		if !errors.Is(err, soap.ErrResponseTooLarge) || resp.StatusCode < 400 {
			return nil, nil, err
		}
		// An error status decides the ladder by itself. The body is
		// dropped, as the SOAP transport drops it, and a later read of
		// it fails with the same error, so the caller sees the body was
		// over the limit and not an empty one.
		resp.Body = tooLargeBody{err: err}
		resp.ContentLength = -1
		return resp, nil, nil
	}
	resp.Body = io.NopCloser(bytes.NewReader(respBody))
	resp.ContentLength = int64(len(respBody))
	return resp, respBody, nil
}

// tooLargeBody stands for a response body over the limit that was not
// kept. Read returns the limit error.
type tooLargeBody struct{ err error }

func (b tooLargeBody) Read([]byte) (int, error) { return 0, b.err }
func (b tooLargeBody) Close() error             { return nil }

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
