package onvif

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/deepch/onvif/internal/auth"
	"github.com/deepch/onvif/internal/soap"
	"github.com/deepch/onvif/svc/device"
)

// Service namespaces the session binds by name.
const (
	// NamespaceDevice is the ONVIF device service.
	NamespaceDevice = "http://www.onvif.org/ver10/device/wsdl"

	// NamespaceEvents is the ONVIF event service.
	NamespaceEvents = "http://www.onvif.org/ver10/events/wsdl"

	// NamespaceDeviceIO is the ONVIF DeviceIO service as the WSDL spells
	// it. Cameras also advertise it as .../deviceio/wsdl; both match.
	NamespaceDeviceIO = "http://www.onvif.org/ver10/deviceIO/wsdl"

	// NamespacePTZ is the ONVIF PTZ service.
	NamespacePTZ = "http://www.onvif.org/ver20/ptz/wsdl"

	// NamespaceImaging is the ONVIF imaging service.
	NamespaceImaging = "http://www.onvif.org/ver20/imaging/wsdl"

	// NamespaceAnalytics is the ONVIF analytics service.
	NamespaceAnalytics = "http://www.onvif.org/ver20/analytics/wsdl"

	// NamespaceRecording is the ONVIF recording control service.
	NamespaceRecording = "http://www.onvif.org/ver10/recording/wsdl"

	// NamespaceSearch is the ONVIF recording search service.
	NamespaceSearch = "http://www.onvif.org/ver10/search/wsdl"

	// NamespaceReplay is the ONVIF replay service.
	NamespaceReplay = "http://www.onvif.org/ver10/replay/wsdl"

	// NamespaceReceiver is the ONVIF receiver service.
	NamespaceReceiver = "http://www.onvif.org/ver10/receiver/wsdl"

	// NamespaceDisplay is the ONVIF display service.
	NamespaceDisplay = "http://www.onvif.org/ver10/display/wsdl"
)

// DefaultTimeout bounds a call whose context has no deadline.
const DefaultTimeout = 30 * time.Second

// TLSConfig controls transport security for one session.
// Certificate verification stays on unless InsecureSkipVerify is set.
// A zero TLSConfig verifies certificates.
type TLSConfig struct {
	InsecureSkipVerify bool
}

// Config selects one device service endpoint.
//
// Username and Password are optional. When both are empty, the session
// stays anonymous and does not run the authentication ladder.
//
// Credentials are sent only to the scheme and host of Endpoint, and to
// the hosts of addresses given with WithXAddr. A service address the
// camera returns on another host or scheme, and a redirect to one, is
// sent without them.
type Config struct {
	Endpoint string
	TLS      TLSConfig
	Username string
	Password string
}

// AuthMode selects how the session authenticates.
type AuthMode string

const (
	// AuthAuto tries UsernameToken PasswordDigest and HTTP Digest. Over
	// HTTPS it then tries PasswordText and HTTP Basic. It never sends the
	// password in the clear over plain HTTP. It is the default.
	AuthAuto AuthMode = "auto"

	// AuthPasswordDigest sends only a WS-Security PasswordDigest.
	AuthPasswordDigest AuthMode = "password-digest"

	// AuthHTTPDigest sends only HTTP Digest.
	AuthHTTPDigest AuthMode = "http-digest"

	// AuthPasswordText sends only a WS-Security PasswordText, also over
	// plain HTTP. Use it only when the camera accepts nothing else.
	AuthPasswordText AuthMode = "password-text"

	// AuthHTTPBasic sends only HTTP Basic, also over plain HTTP. Use it
	// only when the camera accepts nothing else.
	AuthHTTPBasic AuthMode = "http-basic"
)

// Option changes how Open builds a session.
type Option func(*options)

type options struct {
	snapshotLimit int64
	profileLimit  int
	timeout       time.Duration
	client        *http.Client
	auth          AuthMode
	xaddrs        []Service
	maxResponse   int64
	noTimestamp   bool
	noCheck       bool
	allow         func(*url.URL) bool
}

// WithTimeout sets the bound of a call whose context has no deadline.
// Zero or less uses DefaultTimeout.
func WithTimeout(d time.Duration) Option {
	return func(o *options) { o.timeout = d }
}

// WithHTTPClient sends calls with client instead of a client built from
// Config.TLS. The client is copied; the caller's value is not changed.
//
// The session keeps its own redirect rule: a redirect to another scheme
// or host is not followed, so credentials never leave the configured
// hosts. That rule runs first. A CheckRedirect on client then runs for
// the redirects the session allows, so it can refuse more, for example
// every redirect with http.ErrUseLastResponse, but cannot allow one the
// session refuses.
func WithHTTPClient(client *http.Client) Option {
	return func(o *options) { o.client = client }
}

// WithAuth selects the authentication mode. The default is AuthAuto.
func WithAuth(mode AuthMode) Option {
	return func(o *options) { o.auth = mode }
}

// DefaultMaxResponseSize is the response body limit of a session opened
// without WithMaxResponseSize: 4 MiB.
const DefaultMaxResponseSize = soap.DefaultMaxResponseBytes

// WithMaxResponseSize caps every SOAP response body the session reads,
// also the ones the authentication ladder reads. A body of exactly n
// bytes is accepted. A longer body with a status below 400 fails the call
// with an error that matches ErrResponseTooLarge; with a status of 400 or
// higher the call fails with an HTTPStatusError. Zero or less uses
// DefaultMaxResponseSize; math.MaxInt64 sets no limit. Snapshot images
// have their own limit, SnapshotLimit. A larger limit does not lift the
// decoder's caps on element count and nesting depth (65,536 elements,
// depth 64), which still apply to every reply.
func WithMaxResponseSize(n int64) Option {
	return func(o *options) { o.maxResponse = n }
}

// WithoutTimestamp leaves the wsu:Timestamp out of the WS-Security header
// of a PasswordDigest request. By default the header carries one, with
// Created and an Expires five minutes later. Some cameras whose clock is
// off reject the Timestamp although they accept the UsernameToken. The
// UsernameToken, its Nonce, Created, and digest are sent the same way.
func WithoutTimestamp() Option {
	return func(o *options) { o.noTimestamp = true }
}

// WithoutResponseCheck decodes a reply whatever element its SOAP Body
// holds, as releases before this option did. By default a reply whose
// body element is not the operation's WSDL output element, compared by
// local name, fails with an *UnexpectedResponseError that matches
// ErrUnexpectedResponse. Use it for a camera that answers with a
// misnamed element. Unchecked turns the check off for chosen calls only.
// The clock read of Connect never fails on a misnamed element.
func WithoutResponseCheck() Option {
	return func(o *options) { o.noCheck = true }
}

// WithXAddr routes namespace to xaddr instead of the address the camera
// advertises. The address is sent as given, and it is trusted with the
// credentials like Config.Endpoint.
func WithXAddr(namespace, xaddr string) Option {
	return func(o *options) {
		o.xaddrs = append(o.xaddrs, Service{Namespace: namespace, XAddr: xaddr})
	}
}

var (
	// ErrClosed is returned by a call on a closed session.
	ErrClosed = errors.New("onvif: session is closed")

	// ErrNoService is returned when the camera did not advertise the
	// service a call needs, or advertised it with no address.
	ErrNoService = errors.New("onvif: service is not advertised")
)

// Session is one camera.
//
// Open does not touch the network. Connect does. Connect calls
// GetSystemDateAndTime with no authentication. On HTTP 401 or a
// NotAuthorized fault, and when Config carries credentials, Connect
// runs the internal/auth ladder and repeats GetSystemDateAndTime. When
// the anonymous call answered and credentials are set, Connect asks
// once more with authentication and takes the clock from that answer,
// so Created never rests on an unauthenticated time when an
// authenticated one is available. Connect then calls GetServices with
// IncludeCapability true and without retry, then GetCapabilities, and
// binds each advertised service. GetServices wins; GetCapabilities adds
// the services GetServices did not list. A failed GetServices or
// GetCapabilities fails Connect and binds nothing. A bad optional XAddr
// does not fail the camera.
//
// Call implements soap.Caller. A call is routed by the service of its
// operation to the address the camera advertised. When the camera spells
// the namespace differently from the WSDL, by case or by a known alias,
// both match, and the call is encoded with the camera's spelling. A call
// that names an endpoint is sent there as given. A call for a service
// the camera did not advertise returns ErrNoService and sends nothing.
// Before Connect, the device service uses Config.Endpoint.
//
// A call whose context has no deadline is bounded by the session
// timeout. Close cancels calls in flight and makes later calls return
// ErrClosed.
//
// A Session must not be copied.
type Session struct {
	snapshotLimit int64
	profileLimit  int
	endpoint      string
	base          *url.URL
	tls           TLSConfig
	timeout       time.Duration
	client        *http.Client
	raw           *http.Client
	auth          *auth.Client
	username      string
	password      string
	mode          AuthMode

	transport *soap.Transport

	ctx    context.Context
	cancel context.CancelFunc

	mu          sync.Mutex
	authOn      bool
	closed      bool
	services    []Service
	explicit    []Service
	trusted     map[string]bool
	profiles    ProfileList
	profilesSet bool
	generation  uint64
	profileGate chan struct{}
	allow       func(*url.URL) bool
}

// Open prepares a session from cfg. It stores the device endpoint and
// TLS config and does not touch the network.
func Open(cfg Config, opts ...Option) (*Session, error) {
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if !validEndpoint(endpoint) {
		return nil, fmt.Errorf("onvif: device endpoint %q is not an absolute http or https URL", cfg.Endpoint)
	}
	base, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("onvif: device endpoint: %w", err)
	}
	var o options
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	if o.timeout <= 0 {
		o.timeout = DefaultTimeout
	}
	if o.auth == "" {
		o.auth = AuthAuto
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Session{
		snapshotLimit: o.snapshotLimit,
		profileLimit:  o.profileLimit,
		endpoint:      endpoint,
		profileGate:   make(chan struct{}, 1),
		allow:         o.allow,
		base:          base,
		tls:           cfg.TLS,
		timeout:       o.timeout,
		username:      cfg.Username,
		password:      cfg.Password,
		mode:          o.auth,
		ctx:           ctx,
		cancel:        cancel,
		trusted:       map[string]bool{trustKey(base): true},
	}
	for _, svc := range o.xaddrs {
		ns := strings.TrimSpace(svc.Namespace)
		xaddr := strings.TrimSpace(svc.XAddr)
		if ns == "" || !validEndpoint(xaddr) {
			cancel()
			return nil, fmt.Errorf("onvif: XAddr %q for %q is not an absolute http or https URL", svc.XAddr, svc.Namespace)
		}
		u, _ := url.Parse(xaddr)
		s.trusted[trustKey(u)] = true
		s.explicit = append(s.explicit, Service{Namespace: ns, XAddr: xaddr})
	}
	s.client = sessionClient(o.client, cfg.TLS, s.redirectAllowed)
	s.raw = s.client
	if cfg.Username != "" || cfg.Password != "" {
		s.auth = auth.New(cfg.Username, cfg.Password)
		if err := s.auth.SetMode(auth.Mode(o.auth)); err != nil {
			cancel()
			return nil, fmt.Errorf("onvif: %w", err)
		}
		s.auth.SetTimestamp(!o.noTimestamp)
		s.auth.SetMaxResponseBytes(o.maxResponse)
		if o.auth != AuthAuto {
			// The caller chose the mode. Use it from the first call.
			s.authOn = true
		}
	}
	s.transport = &soap.Transport{
		HTTP:             s.client,
		Resolve:          s.route,
		Send:             s.send,
		MaxResponseBytes: o.maxResponse,
		SkipElementCheck: o.noCheck,
	}
	return s, nil
}

// Close cancels calls in flight, releases idle connections, and makes
// later calls return ErrClosed. Close is safe to call more than once.
func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	already := s.closed
	s.closed = true
	s.mu.Unlock()
	if already {
		return nil
	}
	if s.cancel != nil {
		s.cancel()
	}
	if s.client != nil {
		s.client.CloseIdleConnections()
	}
	return nil
}

// Connect identifies the device and binds its services.
// It returns when those calls finish or ctx is cancelled.
func (s *Session) Connect(ctx context.Context) error {
	if s == nil || s.transport == nil || s.endpoint == "" {
		return errors.New("onvif: session is not open")
	}
	if ctx == nil {
		return errors.New("onvif: nil context")
	}
	if err := s.connect(ctx); err != nil {
		if s.isClosed() {
			return ErrClosed
		}
		return err
	}
	return nil
}

func (s *Session) connect(ctx context.Context) error {
	if err := s.syncClock(ctx); err != nil {
		return err
	}
	services, err := device.GetServices(ctx, s, device.GetServicesRequest{
		IncludeCapability: true,
	})
	if err != nil && !errors.Is(err, ErrActionNotSupported) {
		return err
	}
	caps, capErr := device.GetCapabilities(ctx, s, device.GetCapabilitiesRequest{})
	if capErr != nil && (!errors.Is(capErr, ErrActionNotSupported) || services == nil || len(services.Service) == 0) {
		return capErr
	}
	if services == nil {
		s.bind(nil, caps)
	} else {
		s.bind(services.Service, caps)
	}
	return nil
}

// syncClock reads the device clock. The first call is anonymous. HTTP
// 401 or NotAuthorized with credentials repeats it through the ladder.
// When the anonymous call answered and credentials are set, one more
// authenticated call replaces that time.
func (s *Session) syncClock(ctx context.Context) error {
	resp, sampled, err := s.dateAndTime(ctx)
	authenticated := s.authEnabled()
	if errors.Is(err, ErrNotAuthorized) && s.auth != nil && !authenticated {
		// The sender already walked the ladder on HTTP 401. A SOAP
		// NotAuthorized fault on HTTP 200 starts it here.
		s.enableAuth()
		resp, sampled, err = s.dateAndTime(ctx)
		authenticated = true
	}
	if err != nil {
		if errors.Is(err, ErrNotAuthorized) || errors.Is(err, auth.ErrNotAuthorized) {
			return fmt.Errorf("%w: %w", ErrNotAuthorized, err)
		}
		return err
	}
	utc, ok := systemUTC(resp)
	if ok && s.auth != nil {
		s.auth.SetDeviceTime(utc, sampled)
	}
	authenticated = authenticated || s.authEnabled()
	if s.auth == nil || authenticated {
		return nil
	}
	// The anonymous answer set the first offset. Ask again with the
	// credentials and keep that time.
	s.enableAuth()
	resp, sampled, err = s.dateAndTime(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		if errors.Is(err, ErrNotAuthorized) {
			return fmt.Errorf("%w: %w", ErrNotAuthorized, err)
		}
		// The camera answered without credentials and rejects the time
		// call with them for another reason. Keep the anonymous time.
		return nil
	}
	if utc, ok := systemUTC(resp); ok {
		s.auth.SetDeviceTime(utc, sampled)
	}
	return nil
}

// dateAndTime reads the device clock. An answer with another body
// element than GetSystemDateAndTimeResponse is read as a clock the camera
// did not report, as before the reply element check: the time stays
// unknown and Connect goes on.
func (s *Session) dateAndTime(ctx context.Context) (*device.GetSystemDateAndTimeResponse, time.Time, error) {
	resp, err := device.GetSystemDateAndTime(ctx, s, device.GetSystemDateAndTimeRequest{})
	if errors.Is(err, ErrUnexpectedResponse) {
		return nil, time.Now(), nil
	}
	return resp, time.Now(), err
}

// Session implements soap.Caller.
var _ soap.Caller = (*Session)(nil)

// Call sends one SOAP call through the session.
// It implements soap.Caller.
//
// A nil or closed session returns an error. Call does not dial and does
// not run Connect. HTTP 401 with stored credentials starts the ladder.
// After that, the remembered mode stays in force.
//
// An operation with no endpoint is routed by its service to the address
// the camera advertised; see Session. An operation with an endpoint is
// sent there unchanged. Either way, when the camera advertised the
// service with another spelling of its namespace, the call is encoded
// with that spelling.
func (s *Session) Call(ctx context.Context, op Operation, request, response any) error {
	if s == nil || s.transport == nil {
		return errors.New("onvif: session is not open")
	}
	if ctx == nil {
		return errors.New("onvif: nil context")
	}
	if s.isClosed() {
		return ErrClosed
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.timeout)
		defer cancel()
	}
	ctx, stop := s.link(ctx)
	defer stop()
	if op.Endpoint != "" {
		if svc, ok := s.lookup(op.Service); ok && svc.Namespace != op.Service {
			op.Alias = svc.Namespace
		}
	}
	err := s.transport.Call(ctx, op, request, response)
	if err != nil && s.isClosed() {
		return fmt.Errorf("%w: %w", ErrClosed, err)
	}
	return err
}

// link returns a context that is also cancelled by Close.
func (s *Session) link(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

func (s *Session) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// Services returns a copy of the services Connect bound, sorted by
// namespace, with the namespace as the camera spelled it. Addresses
// given with WithXAddr replace the advertised ones. A nil session
// returns nil. Before Connect, Services returns the WithXAddr addresses
// only. The endpoint stored by Open is not added.
func (s *Session) Services() []Service {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Service, 0, len(s.services)+len(s.explicit))
	out = append(out, s.explicit...)
	for _, svc := range s.services {
		if !containsNamespace(s.explicit, svc.Namespace) {
			out = append(out, svc)
		}
	}
	if len(out) == 0 {
		return nil
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Namespace < out[j].Namespace
	})
	return out
}

// XAddr returns the address bound for namespace. A spelling that differs
// from the advertised one only by case or a known alias matches.
func (s *Session) XAddr(namespace string) (string, bool) {
	svc, ok := s.lookup(namespace)
	if !ok || svc.XAddr == "" {
		return "", false
	}
	return svc.XAddr, true
}

// lookup finds the bound service for a WSDL namespace. An exact match
// wins over a match by case or alias.
func (s *Session) lookup(namespace string) (Service, bool) {
	if s == nil {
		return Service{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, list := range [][]Service{s.explicit, s.services} {
		for _, svc := range list {
			if svc.Namespace == namespace {
				return svc, true
			}
		}
		for _, svc := range list {
			if soap.SameNamespace(svc.Namespace, namespace) {
				return svc, true
			}
		}
	}
	return Service{}, false
}

func containsNamespace(list []Service, namespace string) bool {
	for _, svc := range list {
		if soap.SameNamespace(svc.Namespace, namespace) {
			return true
		}
	}
	return false
}

// route fills the endpoint of an operation from the bound services.
// The device service falls back to the endpoint stored by Open.
func (s *Session) route(op Operation) (Operation, error) {
	service := strings.TrimSpace(op.Service)
	if service == "" {
		return op, fmt.Errorf("%w: operation %s names no service", ErrNoService, op.Name)
	}
	if svc, ok := s.lookup(service); ok {
		if svc.XAddr == "" {
			return op, fmt.Errorf("%w: %s has no address", ErrNoService, service)
		}
		op.Endpoint = svc.XAddr
		if svc.Namespace != service {
			op.Alias = svc.Namespace
		}
		return op, nil
	}
	if soap.SameNamespace(service, NamespaceDevice) {
		op.Endpoint = s.endpoint
		return op, nil
	}
	return op, fmt.Errorf("%w: %s", ErrNoService, service)
}

// bind stores the advertised services. GetServices gives the namespace
// spelling and address; GetCapabilities adds what GetServices left out.
// An entry with an invalid address is skipped.
func (s *Session) bind(services []device.Service, caps *device.GetCapabilitiesResponse) {
	var out []Service
	add := func(ns, xaddr string) {
		ns = strings.TrimSpace(ns)
		xaddr = strings.TrimSpace(xaddr)
		if ns == "" || !validEndpoint(xaddr) || containsNamespace(out, ns) {
			return
		}
		out = append(out, Service{Namespace: ns, XAddr: xaddr})
	}
	for _, svc := range services {
		add(svc.Namespace, svc.XAddr)
	}
	if caps != nil {
		for _, c := range capabilityXAddrs(caps) {
			add(c.Namespace, c.XAddr)
		}
	}
	s.mu.Lock()
	s.services = out
	s.generation++
	s.profilesSet = false
	s.profiles = ProfileList{}
	s.mu.Unlock()
}

// capabilityXAddrs maps the GetCapabilities categories to the service
// namespaces they stand for.
func capabilityXAddrs(caps *device.GetCapabilitiesResponse) []Service {
	c := caps.Capabilities
	var out []Service
	add := func(ns, xaddr string) {
		if xaddr != "" {
			out = append(out, Service{Namespace: ns, XAddr: xaddr})
		}
	}
	if c.Device != nil {
		add(NamespaceDevice, c.Device.XAddr)
	}
	if c.Events != nil {
		add(NamespaceEvents, c.Events.XAddr)
	}
	if c.Media != nil {
		add(NamespaceMedia, c.Media.XAddr)
	}
	if c.PTZ != nil {
		add(NamespacePTZ, c.PTZ.XAddr)
	}
	if c.Imaging != nil {
		add(NamespaceImaging, c.Imaging.XAddr)
	}
	if c.Analytics != nil {
		add(NamespaceAnalytics, c.Analytics.XAddr)
	}
	if x := c.Extension; x != nil {
		if x.DeviceIO != nil {
			add(NamespaceDeviceIO, x.DeviceIO.XAddr)
		}
		if x.Recording != nil {
			add(NamespaceRecording, x.Recording.XAddr)
		}
		if x.Search != nil {
			add(NamespaceSearch, x.Search.XAddr)
		}
		if x.Replay != nil {
			add(NamespaceReplay, x.Replay.XAddr)
		}
		if x.Receiver != nil {
			add(NamespaceReceiver, x.Receiver.XAddr)
		}
		if x.Display != nil {
			add(NamespaceDisplay, x.Display.XAddr)
		}
	}
	return out
}

func systemUTC(resp *device.GetSystemDateAndTimeResponse) (time.Time, bool) {
	if resp == nil || resp.SystemDateAndTime.UTCDateTime == nil {
		return time.Time{}, false
	}
	d := resp.SystemDateAndTime.UTCDateTime.Date
	tm := resp.SystemDateAndTime.UTCDateTime.Time
	if d.Year < 1 || d.Month < 1 || d.Month > 12 || d.Day < 1 || d.Day > 31 {
		return time.Time{}, false
	}
	if tm.Hour < 0 || tm.Hour > 23 || tm.Minute < 0 || tm.Minute > 59 || tm.Second < 0 || tm.Second > 60 {
		return time.Time{}, false
	}
	return time.Date(d.Year, time.Month(d.Month), d.Day, tm.Hour, tm.Minute, tm.Second, 0, time.UTC), true
}

func (s *Session) enableAuth() {
	s.mu.Lock()
	s.authOn = true
	s.mu.Unlock()
}

func (s *Session) authEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.authOn
}

// trustKey is the scheme and host name that credentials may go to.
// The port is not part of it: services of one camera often listen on
// several ports of one host.
func trustKey(u *url.URL) string {
	if u == nil {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Hostname())
}

// trustedURL reports whether credentials may go to u.
func (s *Session) trustedURL(u *url.URL) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.trusted[trustKey(u)]
}

// redirectAllowed keeps a redirect on the scheme and host it came from.
func (s *Session) redirectAllowed(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("onvif: stopped after 10 redirects")
	}
	if !s.allowed(req.URL) {
		return ErrDestination
	}
	if trustKey(req.URL) != trustKey(via[0].URL) {
		return fmt.Errorf("onvif: redirect from %s to another scheme or host is not followed", via[0].URL.Host)
	}
	return nil
}

// send posts one request. Without credentials, or to a host the caller
// did not configure, it goes anonymous. Before the ladder is on, an
// anonymous answer of HTTP 401 turns it on and the call goes through it.
func (s *Session) send(ctx context.Context, req *soap.Request) (*http.Response, error) {
	if !s.allowed(req.URL) {
		return nil, ErrDestination
	}
	if s.auth == nil || !s.trustedURL(req.URL) {
		return s.plain(ctx, req)
	}
	if !s.authEnabled() {
		resp, err := s.plain(ctx, req)
		if err != nil || resp.StatusCode != http.StatusUnauthorized {
			return resp, err
		}
		resp.Body.Close()
		s.enableAuth()
	}
	secure := strings.EqualFold(req.URL.Scheme, "https")
	resp, err := s.auth.Do(ctx, s.raw, req, secure)
	if err == nil {
		return resp, nil
	}
	// The ladder rejected every mode and left the last response. SOAP
	// reads it, so a fault or HTTP 401 reaches the caller.
	if errors.Is(err, auth.ErrNotAuthorized) && resp != nil {
		return resp, nil
	}
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	return nil, err
}

func (s *Session) plain(ctx context.Context, req *soap.Request) (*http.Response, error) {
	hreq, err := req.HTTP(ctx, "")
	if err != nil {
		return nil, err
	}
	return s.raw.Do(hreq)
}

func validEndpoint(raw string) bool {
	if raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Hostname() == "" {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

// sessionClient returns the HTTP client of a session. A caller's client
// is copied, so its redirect rule is not changed for other users.
func sessionClient(given *http.Client, cfg TLSConfig, redirect func(*http.Request, []*http.Request) error) *http.Client {
	if given != nil {
		c := *given
		next := given.CheckRedirect
		c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if err := redirect(req, via); err != nil {
				return err
			}
			if next != nil {
				return next(req, via)
			}
			return nil
		}
		return &c
	}
	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = base.Clone()
	} else {
		transport = &http.Transport{}
	}
	if cfg.InsecureSkipVerify {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // the caller chose it
	}
	return &http.Client{Transport: transport, CheckRedirect: redirect}
}

// ErrDestination indicates that the application's destination policy rejected a URL.
var ErrDestination = errors.New("onvif: destination is not allowed")

// ErrServicesChanged indicates that Connect replaced services during a profile read.
var ErrServicesChanged = errors.New("onvif: services changed during profile read")

// WithDestinationPolicy filters SOAP, snapshot and redirect URLs before sending.
// The predicate may run concurrently. It does not grant credential trust.
func WithDestinationPolicy(allow func(*url.URL) bool) Option {
	return func(o *options) { o.allow = allow }
}
func (s *Session) allowed(u *url.URL) bool {
	if s.allow == nil {
		return true
	}
	v := *u
	return s.allow(&v)
}
