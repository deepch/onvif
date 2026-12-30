package onvif

import (
	"context"
	"errors"
	"strings"

	"github.com/deepch/onvif/internal/soap"
	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/media"
	"github.com/deepch/onvif/svc/media2"
)

const (
	// NamespaceMedia2 is the ONVIF Media2 service.
	NamespaceMedia2 = "http://www.onvif.org/ver20/media/wsdl"

	// NamespaceMedia is the ONVIF Media service.
	NamespaceMedia = "http://www.onvif.org/ver10/media/wsdl"
)

const (
	// media2ProtocolRTSP is RTP over RTSP over TCP.
	media2ProtocolRTSP = "RTSP"
	// mediaStreamUnicast with mediaTransportRTSP is RTP over RTSP over TCP.
	mediaStreamUnicast = "RTP-Unicast"
	mediaTransportRTSP = "RTSP"
)

var (
	// ErrNoMediaService is returned when the bound services include
	// neither Media2 nor Media.
	ErrNoMediaService = errors.New("onvif: no media service is bound")

	// ErrProfileService is returned when a profile names a service that
	// is not bound. GetStreamUri sends the token only to that service.
	ErrProfileService = errors.New("onvif: profile service is not bound")

	// ErrEmptyStreamURI is returned when GetStreamUri answers with no URI.
	ErrEmptyStreamURI = errors.New("onvif: camera returned an empty stream URI")

	errNilCaller = errors.New("onvif: nil caller")
)

// Service is one service bound from the device.
// Namespace is the service namespace as the camera spelled it. XAddr is
// its address.
type Service struct {
	Namespace string
	XAddr     string
}

// Profile is a media profile token issued by one service.
// Service is the namespace that issued Token.
type Profile struct {
	Token   string
	Name    string
	Service string
}

// ProfileList is the GetProfiles answer from one service.
// Service is the namespace that answered. Issues lists fields of the
// answer that did not parse; the call still succeeded.
type ProfileList struct {
	Service  string
	Profiles []Profile
	Issues   []DecodeIssue
}

// Stream is a stream URI returned by one service.
// Service is the namespace that answered.
// InvalidAfterConnect, InvalidAfterReboot, and Timeout are copied from
// the Media MediaUri. A Media2 answer sets Uri and leaves them zero.
// Issues lists fields of the answer that did not parse.
type Stream struct {
	Uri                 string
	InvalidAfterConnect bool
	InvalidAfterReboot  bool
	Timeout             string
	Service             string
	Issues              []DecodeIssue
}

// Media is the facade over Media2 and Media.
//
// When the bound services include NamespaceMedia2, calls try Media2
// first. Otherwise they use NamespaceMedia. A profile token keeps the
// service that issued it, and GetStreamUri sends that token only to
// that service. Results record the service that answered.
// ErrActionNotSupported from Media2 falls through to Media when Media
// is bound. Any other error stops the ladder.
type Media struct {
	caller   soap.Caller
	services map[string]Service
}

// NewMedia builds a facade for the services bound on a device.
// services may include namespaces other than Media2 and Media; those
// are ignored. A namespace the camera spelled with another case still
// counts. The first address for a media namespace is kept. caller
// receives each SOAP call, addressed to the bound service and encoded
// with the camera's spelling of its namespace.
func NewMedia(caller soap.Caller, services []Service) (*Media, error) {
	if caller == nil {
		return nil, errNilCaller
	}
	bound := make(map[string]Service)
	for _, svc := range services {
		for _, ns := range []string{NamespaceMedia2, NamespaceMedia} {
			if !soap.SameNamespace(svc.Namespace, ns) {
				continue
			}
			if _, ok := bound[ns]; !ok {
				bound[ns] = svc
			}
		}
	}
	return &Media{caller: caller, services: bound}, nil
}

// via returns a caller for the bound service of namespace.
func (m *Media) via(namespace string) (soap.Caller, error) {
	if m == nil || m.caller == nil {
		return nil, errNilCaller
	}
	svc, ok := m.services[namespace]
	if !ok {
		return nil, ErrNoMediaService
	}
	return serviceCaller(m.caller, svc), nil
}

// serviceCaller sends each call to svc.XAddr and encodes it with the
// namespace spelling svc carries. An empty XAddr leaves routing to next.
func serviceCaller(next soap.Caller, svc Service) soap.Caller {
	return soap.With(next, func(op *Operation) {
		if op.Endpoint == "" {
			op.Endpoint = svc.XAddr
		}
		if svc.Namespace != op.Service && soap.SameNamespace(svc.Namespace, op.Service) {
			op.Alias = svc.Namespace
		}
	})
}

// GetProfiles returns the profiles from the first service that answers.
func (m *Media) GetProfiles(ctx context.Context) (ProfileList, error) {
	if m == nil || m.caller == nil {
		return ProfileList{}, errNilCaller
	}
	if m.bound(NamespaceMedia2) {
		caller, _ := m.via(NamespaceMedia2)
		resp, callErr := media2.GetProfiles(ctx, caller, media2.GetProfilesRequest{})
		if callErr == nil {
			return profilesFromMedia2(resp), nil
		}
		if !errors.Is(callErr, ErrActionNotSupported) || !m.bound(NamespaceMedia) {
			return ProfileList{}, callErr
		}
	}
	if !m.bound(NamespaceMedia) {
		return ProfileList{}, ErrNoMediaService
	}
	caller, _ := m.via(NamespaceMedia)
	resp, err := media.GetProfiles(ctx, caller, media.GetProfilesRequest{})
	if err != nil {
		return ProfileList{}, err
	}
	return profilesFromMedia(resp), nil
}

// GetStreamUri asks the service that issued profile for a stream URI.
// The token is sent only to profile.Service. Media2 is asked with
// protocol RTSP. Media is asked for RTP-Unicast over RTSP. An answer
// with an empty URI is ErrEmptyStreamURI.
func (m *Media) GetStreamUri(ctx context.Context, profile Profile) (Stream, error) {
	return m.StreamWithTransport(ctx, profile, TransportTCP)
}

// StreamTransport selects the unicast RTP transport. The zero value uses TCP.
type StreamTransport string

const (
	TransportTCP  StreamTransport = ""
	TransportUDP  StreamTransport = "udp"
	TransportHTTP StreamTransport = "http"
)

func (t StreamTransport) protocols() (schema.TransportProtocol, string, error) {
	switch t {
	case TransportTCP:
		return mediaTransportRTSP, media2ProtocolRTSP, nil
	case TransportUDP:
		return "UDP", "RtspUnicast", nil
	case TransportHTTP:
		return "HTTP", "RtspOverHttp", nil
	}
	return "", "", errors.New("onvif: unknown stream transport")
}

// StreamWithTransport requests the URI only. Configure the RTP reader separately.
func (m *Media) StreamWithTransport(ctx context.Context, profile Profile, t StreamTransport) (Stream, error) {
	one, two, err := t.protocols()
	if err != nil {
		return Stream{}, err
	}
	if m == nil || m.caller == nil {
		return Stream{}, errNilCaller
	}
	if !m.bound(profile.Service) {
		return Stream{}, ErrProfileService
	}
	caller, err := m.via(profile.Service)
	if err != nil {
		return Stream{}, err
	}
	var out Stream
	switch profile.Service {
	case NamespaceMedia2:
		resp, err := media2.GetStreamUri(ctx, caller, media2.GetStreamUriRequest{
			Protocol:     two,
			ProfileToken: schema.ReferenceToken(profile.Token),
		})
		if err != nil {
			return Stream{}, err
		}
		out = Stream{Service: NamespaceMedia2, Uri: resp.Uri, Issues: resp.DecodeIssues()}
	case NamespaceMedia:
		resp, err := media.GetStreamUri(ctx, caller, media.GetStreamUriRequest{
			StreamSetup: schema.StreamSetup{
				Stream: schema.StreamType(mediaStreamUnicast),
				Transport: schema.Transport{
					Protocol: one,
				},
			},
			ProfileToken: schema.ReferenceToken(profile.Token),
		})
		if err != nil {
			return Stream{}, err
		}
		out = Stream{
			Service:             NamespaceMedia,
			Uri:                 resp.MediaUri.Uri,
			InvalidAfterConnect: resp.MediaUri.InvalidAfterConnect,
			InvalidAfterReboot:  resp.MediaUri.InvalidAfterReboot,
			Timeout:             resp.MediaUri.Timeout,
			Issues:              resp.DecodeIssues(),
		}
	default:
		return Stream{}, ErrProfileService
	}
	out.Uri = strings.TrimSpace(out.Uri)
	if out.Uri == "" {
		return Stream{}, ErrEmptyStreamURI
	}
	return out, nil
}

func (m *Media) bound(namespace string) bool {
	if m == nil || m.services == nil {
		return false
	}
	_, ok := m.services[namespace]
	return ok
}

func profilesFromMedia2(resp *media2.GetProfilesResponse) ProfileList {
	out := ProfileList{Service: NamespaceMedia2}
	if resp == nil {
		return out
	}
	out.Issues = resp.DecodeIssues()
	out.Profiles = make([]Profile, 0, len(resp.Profiles))
	for _, p := range resp.Profiles {
		out.Profiles = append(out.Profiles, Profile{
			Token:   string(p.Token),
			Name:    string(p.Name),
			Service: NamespaceMedia2,
		})
	}
	return out
}

func profilesFromMedia(resp *media.GetProfilesResponse) ProfileList {
	out := ProfileList{Service: NamespaceMedia}
	if resp == nil {
		return out
	}
	out.Issues = resp.DecodeIssues()
	out.Profiles = make([]Profile, 0, len(resp.Profiles))
	for _, p := range resp.Profiles {
		out.Profiles = append(out.Profiles, Profile{
			Token:   string(p.Token),
			Name:    string(p.Name),
			Service: NamespaceMedia,
		})
	}
	return out
}
