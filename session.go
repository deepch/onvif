package onvif

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/deepch/onvif/internal/soap"
	"github.com/deepch/onvif/svc/device"
)

// deviceNamespace is the ONVIF device service namespace.
// Until GetServices returns a valid device XAddr, calls for this
// namespace use the endpoint stored by Open.
const deviceNamespace = "http://www.onvif.org/ver10/device/wsdl"

// TLSConfig controls transport security for one session.
// Certificate verification stays on unless InsecureSkipVerify is set.
// A zero TLSConfig verifies certificates.
type TLSConfig struct {
	InsecureSkipVerify bool
}

// Config selects one device service endpoint.
type Config struct {
	Endpoint string
	TLS      TLSConfig
}

// Session is one camera.
//
// Open does not touch the network. Connect does. Connect calls
// GetSystemDateAndTime with no authentication. HTTP 401 or a
// NotAuthorized fault from that call returns ErrNotAuthorized.
// Connect then calls GetServices with IncludeCapability true and
// without retry, then GetCapabilities, and binds each namespace
// from GetServices to its XAddr. A bad optional XAddr does not
// fail the camera. Service URLs come from the device.
//
// Session has no CallMethod. It does not guess an /onvif/media_service
// path. Connect does not subscribe to events. TLS verification stays on
// unless the caller passes a config that disables it.
//
// A Session must not be copied.
type Session struct {
	endpoint  string
	tls       TLSConfig
	transport *soap.Transport

	mu    sync.Mutex
	addrs map[string]string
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
	s.transport = &soap.Transport{
		HTTP:    httpClient(cfg.TLS),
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
	if _, err := device.GetSystemDateAndTime(ctx, s.transport, device.GetSystemDateAndTimeRequest{}); err != nil {
		if demandsAuthentication(err) {
			return fmt.Errorf("%w: %w", ErrNotAuthorized, err)
		}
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
func (s *Session) route(action string) (string, error) {
	ns, _, err := soap.SplitAction(action)
	if err != nil {
		return "", err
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
