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

// deviceNamespace is the ONVIF device service namespace.
// Until GetServices returns a valid device XAddr, calls for this
// namespace use the endpoint stored by Open.
const deviceNamespace = "http://www.onvif.org/ver10/device/wsdl"

// eventsNamespace is the ONVIF events service namespace bound from
// GetServices. EventPortType and PullPointSubscription actions use it.
const eventsNamespace = "http://www.onvif.org/ver10/events/wsdl"

// TLSConfig controls transport security for one session.
// Certificate verification stays on unless InsecureSkipVerify is set.
// A zero TLSConfig verifies certificates.
type TLSConfig struct {
	InsecureSkipVerify bool
}

// Config selects one device service endpoint.
//
// Username and Password are optional. When both are empty, Connect
// stays anonymous and does not run the authentication ladder.
type Config struct {
	Endpoint string
	TLS      TLSConfig
	Username string
	Password string
}

// Session is one camera.
//
// Open does not touch the network. Connect does. Connect calls
// GetSystemDateAndTime with no authentication. On HTTP 401 or a
// NotAuthorized fault, and when Config carries credentials, Connect
// runs the internal/auth ladder and repeats GetSystemDateAndTime.
// The mode that worked is remembered and used on later calls.
// When the time call succeeds anonymously and a later call returns
// HTTP 401, credentials still start the ladder for that call.
// Empty credentials stay anonymous. That path returns ErrNotAuthorized
// when the time call demands authentication.
// Connect then calls GetServices with IncludeCapability true and
// without retry, then GetCapabilities, and binds each namespace
// from GetServices to its XAddr. A bad optional XAddr does not
// fail the camera. Service URLs come from the device.
//
// The clock offset comes from the successful GetSystemDateAndTime.
// Created on later calls follows that offset.
//
// Call implements soap.Caller. Generated operations, NewMedia, and
// NewSubscription can take a connected session. An empty endpoint
// uses the route above. A non-empty endpoint is sent as given.
// Call does not guess an /onvif/media_service path, does not dial,
// and does not run Connect. HTTP 401 on a call with stored
// credentials starts the ladder inside the transport.
// Connect does not subscribe to events. TLS verification stays on
// unless the caller passes a config that disables it.
//
// A Session must not be copied.
type Session struct {
	endpoint  string
	tls       TLSConfig
	transport *soap.Transport
	auth      *auth.Client
	wire      *authTransport

	mu          sync.Mutex
	addrs       map[string]string
	profiles    ProfileList
	profilesSet bool
}

// Open prepares a session from cfg. It stores the device endpoint and
// TLS config and does not touch the network.
func Open(cfg Config) (*Session, error) {
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if !validEndpoint(endpoint) {
		return nil, fmt.Errorf("onvif: device endpoint %q is not an absolute http or https URL", cfg.Endpoint)
	}
	s := &Session{
		endpoint: endpoint,
		tls:      cfg.TLS,
	}
	client := httpClient(cfg.TLS)
	if cfg.Username != "" || cfg.Password != "" {
		s.auth = auth.New(cfg.Username, cfg.Password)
		base := client.Transport
		if base == nil {
			base = http.DefaultTransport
		}
		s.wire = &authTransport{
			base:   base,
			raw:    &http.Client{Transport: base},
			client: s.auth,
		}
		client.Transport = s.wire
	}
	s.transport = &soap.Transport{
		HTTP:    client,
		Resolve: s.route,
	}
	return s, nil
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
	when, err := s.systemTime(ctx)
	if err != nil {
		return err
	}
	if when != nil && s.auth != nil {
		s.auth.SetDeviceTime(when.utc, when.sampled)
	}
	if err := s.pinAuth(); err != nil {
		return err
	}
	services, err := device.GetServices(ctx, s.transport, device.GetServicesRequest{
		IncludeCapability: true,
	})
	if err != nil {
		return err
	}
	if _, err := device.GetCapabilities(ctx, s.transport, device.GetCapabilitiesRequest{}); err != nil {
		return err
	}
	s.bind(services.Service)
	return nil
}

// Session implements soap.Caller.
var _ soap.Caller = (*Session)(nil)

// Call sends one SOAP call through the session transport.
// It implements soap.Caller.
//
// A nil session returns an error. Call does not dial and does not run
// Connect. HTTP 401 with stored credentials starts the ladder in the
// transport. After that, the remembered mode stays in force.
//
// An empty endpoint keeps the existing route. A bound namespace uses
// its XAddr. The device namespace falls back to the endpoint stored
// by Open. Any other unbound namespace returns the no-service-URL
// error and sends no HTTP.
//
// A non-empty endpoint is passed through unchanged. Call does not
// rewrite the host and does not guess an /onvif/media_service path.
func (s *Session) Call(ctx context.Context, endpoint, action string, request, response any) error {
	if s == nil || s.transport == nil {
		return errors.New("onvif: session is not open")
	}
	return s.transport.Call(ctx, endpoint, action, request, response)
}

// Services returns a copy of the addresses Connect bound, sorted by
// namespace. A nil session returns nil. Before Connect, Services
// returns nil. The endpoint stored by Open is not added.
func (s *Session) Services() []Service {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.addrs) == 0 {
		return nil
	}
	out := make([]Service, 0, len(s.addrs))
	for ns, xaddr := range s.addrs {
		out = append(out, Service{Namespace: ns, XAddr: xaddr})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Namespace < out[j].Namespace
	})
	return out
}

// Profiles returns the media profiles for this session.
//
// A cached successful list is returned as a copy and no SOAP is sent.
// Otherwise Profiles fetches once through the media facade. That facade
// prefers Media2 when it is bound. A failed fetch is not cached.
// The caller cannot change the cache through the returned slice.
// Connect does not call GetProfiles. Before Connect, Services is empty
// and Profiles returns the media facade error.
func (s *Session) Profiles(ctx context.Context) (ProfileList, error) {
	if s == nil || s.transport == nil {
		return ProfileList{}, errors.New("onvif: session is not open")
	}
	if list, ok := s.loadProfiles(); ok {
		return list, nil
	}
	list, err := s.fetchProfiles(ctx)
	if err != nil {
		return ProfileList{}, err
	}
	return s.rememberProfiles(list, false), nil
}

// RefreshProfiles fetches the media profiles once and replaces the cache.
// A failed refresh leaves the previous cache in place.
// The returned list is a copy.
func (s *Session) RefreshProfiles(ctx context.Context) (ProfileList, error) {
	if s == nil || s.transport == nil {
		return ProfileList{}, errors.New("onvif: session is not open")
	}
	list, err := s.fetchProfiles(ctx)
	if err != nil {
		return ProfileList{}, err
	}
	return s.rememberProfiles(list, true), nil
}

// Stream asks GetStreamUri for profile. It does not call GetProfiles.
// The token is sent only to profile.Service.
func (s *Session) Stream(ctx context.Context, profile Profile) (Stream, error) {
	if s == nil || s.transport == nil {
		return Stream{}, errors.New("onvif: session is not open")
	}
	m, err := NewMedia(s, s.Services())
	if err != nil {
		return Stream{}, err
	}
	return m.GetStreamUri(ctx, profile)
}

func (s *Session) fetchProfiles(ctx context.Context) (ProfileList, error) {
	m, err := NewMedia(s, s.Services())
	if err != nil {
		return ProfileList{}, err
	}
	return m.GetProfiles(ctx)
}

func (s *Session) loadProfiles() (ProfileList, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.profilesSet {
		return ProfileList{}, false
	}
	return cloneProfileList(s.profiles), true
}

// rememberProfiles stores list when replace is set or the cache is empty.
// It returns a copy of the list the cache holds after the call.
func (s *Session) rememberProfiles(list ProfileList, replace bool) ProfileList {
	s.mu.Lock()
	defer s.mu.Unlock()
	if replace || !s.profilesSet {
		s.profiles = cloneProfileList(list)
		s.profilesSet = true
	}
	return cloneProfileList(s.profiles)
}

func cloneProfileList(in ProfileList) ProfileList {
	out := ProfileList{Service: in.Service}
	if len(in.Profiles) == 0 {
		return out
	}
	out.Profiles = make([]Profile, len(in.Profiles))
	copy(out.Profiles, in.Profiles)
	return out
}

func (s *Session) bind(services []device.Service) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.addrs == nil {
		s.addrs = make(map[string]string, len(services))
	}
	for _, svc := range services {
		ns := strings.TrimSpace(svc.Namespace)
		if ns == "" {
			continue
		}
		if _, exists := s.addrs[ns]; exists {
			continue
		}
		xaddr := strings.TrimSpace(svc.XAddr)
		if !validEndpoint(xaddr) {
			continue
		}
		s.addrs[ns] = xaddr
	}
}

// route maps a SOAP action to the bound service URL.
// The device namespace falls back to the endpoint stored by Open.
// An action that contains EventPortType or PullPointSubscription uses
// the events namespace, which is the namespace GetServices binds.
func (s *Session) route(action string) (string, error) {
	ns, _, err := soap.SplitAction(action)
	if err != nil {
		return "", err
	}
	if strings.Contains(action, "EventPortType") || strings.Contains(action, "PullPointSubscription") {
		ns = eventsNamespace
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if u := s.addrs[ns]; u != "" {
		return u, nil
	}
	if ns == deviceNamespace {
		return s.endpoint, nil
	}
	return "", fmt.Errorf("onvif: no service URL for %s", ns)
}

type deviceTime struct {
	utc     time.Time
	sampled time.Time
}

// systemTime reads the device clock. The first call is anonymous.
// HTTP 401 or NotAuthorized with credentials repeats the call through
// the authentication ladder. The repeat is the only retry.
func (s *Session) systemTime(ctx context.Context) (*deviceTime, error) {
	resp, sampled, err := s.dateAndTime(ctx)
	// RoundTrip already walked the ladder when the first response was HTTP 401.
	// A SOAP NotAuthorized on HTTP 200 still starts it here.
	if demandsAuthentication(err) && s.auth != nil && !s.wire.on() {
		s.wire.useLadder()
		resp, sampled, err = s.dateAndTime(ctx)
	}
	if err != nil {
		if demandsAuthentication(err) || errors.Is(err, auth.ErrNotAuthorized) {
			return nil, fmt.Errorf("%w: %w", ErrNotAuthorized, err)
		}
		return nil, err
	}
	utc, ok := systemUTC(resp)
	if !ok {
		return nil, nil
	}
	return &deviceTime{utc: utc, sampled: sampled}, nil
}

func (s *Session) dateAndTime(ctx context.Context) (*device.GetSystemDateAndTimeResponse, time.Time, error) {
	resp, err := device.GetSystemDateAndTime(ctx, s.transport, device.GetSystemDateAndTimeRequest{})
	return resp, time.Now(), err
}

// pinAuth keeps the mode that succeeded so GetServices and later calls
// use that mode once. They do not walk the rest of the ladder.
func (s *Session) pinAuth() error {
	if s.auth == nil || s.wire == nil || !s.wire.on() {
		return nil
	}
	mode := s.auth.Remembered()
	if mode == "" {
		return nil
	}
	return s.auth.SetMode(mode)
}

func systemUTC(resp *device.GetSystemDateAndTimeResponse) (time.Time, bool) {
	if resp == nil {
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

// authTransport sends anonymous calls on the plain transport.
// After useLadder, calls go through internal/auth.
type authTransport struct {
	base   http.RoundTripper
	raw    *http.Client
	client *auth.Client

	mu      sync.Mutex
	enabled bool
}

func (a *authTransport) useLadder() {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.enabled = true
	a.mu.Unlock()
}

func (a *authTransport) on() bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.enabled
}

func (a *authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if a == nil || a.base == nil {
		return nil, errors.New("onvif: nil transport")
	}
	if a.on() && a.client != nil {
		return a.roundTripAuth(req)
	}
	resp, err := a.base.RoundTrip(req)
	if err != nil || resp == nil || a.client == nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}
	// The device accepted anonymous time and services, then rejected this
	// call. Credentials from Open still have to be tried.
	if req.GetBody == nil {
		return resp, nil
	}
	resp.Body.Close()
	body, err := req.GetBody()
	if err != nil {
		return nil, err
	}
	req.Body = body
	a.useLadder()
	return a.roundTripAuth(req)
}

func (a *authTransport) roundTripAuth(req *http.Request) (*http.Response, error) {
	resp, err := a.client.Do(req.Context(), a.raw, req)
	if err == nil {
		return resp, nil
	}
	// The ladder rejected every mode and left the last response.
	// SOAP reads that response. Returning it with an error would drop the body.
	if errors.Is(err, auth.ErrNotAuthorized) && resp != nil {
		return resp, nil
	}
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	return nil, err
}

func demandsAuthentication(err error) bool {
	var status *soap.StatusError
	if errors.As(err, &status) && status.StatusCode == http.StatusUnauthorized {
		return true
	}
	var fault *soap.FaultError
	if errors.As(err, &fault) && (fault.Status == http.StatusUnauthorized || fault.NotAuthorized()) {
		return true
	}
	return false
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

func httpClient(cfg TLSConfig) *http.Client {
	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = base.Clone()
	} else {
		transport = &http.Transport{}
	}
	if cfg.InsecureSkipVerify {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	return &http.Client{Transport: transport}
}
