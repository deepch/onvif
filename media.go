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

	errNilCaller = errors.New("onvif: nil caller")
)

// Service is one service bound from the device.
// Namespace is the service WSDL namespace. XAddr is its address.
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
// Service is the namespace that answered.
type ProfileList struct {
	Service  string
	Profiles []Profile
}

// Stream is a stream URI returned by one service.
// Service is the namespace that answered.
// InvalidAfterConnect, InvalidAfterReboot, and Timeout are copied from
// the Media MediaUri. A Media2 answer sets Uri and leaves them zero.
type Stream struct {
	Uri                 string
	InvalidAfterConnect bool
	InvalidAfterReboot  bool
	Timeout             string
	Service             string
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
	caller soap.Caller
	xaddr  map[string]string
}

// NewMedia builds a facade for the services bound on a device.
// services may include namespaces other than Media2 and Media; those
// are ignored. The first address for a media namespace is kept.
// caller receives each SOAP call. Generated clients pass an empty
// endpoint, and Media fills the bound address of the service it selected.
func NewMedia(caller soap.Caller, services []Service) (*Media, error) {
	if caller == nil {
		return nil, errNilCaller
	}
	xaddr := make(map[string]string)
	for _, svc := range services {
		if svc.Namespace != NamespaceMedia2 && svc.Namespace != NamespaceMedia {
			continue
		}
		if _, ok := xaddr[svc.Namespace]; ok {
			continue
		}
		xaddr[svc.Namespace] = svc.XAddr
	}
	return &Media{caller: caller, xaddr: xaddr}, nil
}

func (m *Media) route() (soap.Caller, error) {
	if m == nil || m.caller == nil {
		return nil, errNilCaller
	}
	return serviceCaller{next: m.caller, xaddr: m.xaddr}, nil
}

// GetProfiles returns the profiles from the first service that answers.
func (m *Media) GetProfiles(ctx context.Context) (ProfileList, error) {
	caller, err := m.route()
	if err != nil {
		return ProfileList{}, err
	}
	if m.bound(NamespaceMedia2) {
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
	resp, err := media.GetProfiles(ctx, caller, media.GetProfilesRequest{})
	if err != nil {
		return ProfileList{}, err
	}
	return profilesFromMedia(resp), nil
}

// GetStreamUri asks the service that issued profile for a stream URI.
// The token is sent only to profile.Service. Media2 is asked with
// protocol RTSP. Media is asked for RTP-Unicast over RTSP.
func (m *Media) GetStreamUri(ctx context.Context, profile Profile) (Stream, error) {
	caller, err := m.route()
	if err != nil {
		return Stream{}, err
	}
	if !m.bound(profile.Service) {
		return Stream{}, ErrProfileService
	}
	switch profile.Service {
	case NamespaceMedia2:
		resp, err := media2.GetStreamUri(ctx, caller, media2.GetStreamUriRequest{
			Protocol:     media2ProtocolRTSP,
			ProfileToken: schema.ReferenceToken(profile.Token),
		})
		if err != nil {
			return Stream{}, err
		}
		out := Stream{Service: NamespaceMedia2}
		if resp != nil {
			out.Uri = resp.Uri
		}
		return out, nil
	case NamespaceMedia:
		resp, err := media.GetStreamUri(ctx, caller, media.GetStreamUriRequest{
			StreamSetup: schema.StreamSetup{
				Stream: schema.StreamType(mediaStreamUnicast),
				Transport: schema.Transport{
					Protocol: schema.TransportProtocol(mediaTransportRTSP),
				},
			},
			ProfileToken: schema.ReferenceToken(profile.Token),
		})
		if err != nil {
			return Stream{}, err
		}
		out := Stream{Service: NamespaceMedia}
		if resp != nil {
			out.Uri = resp.MediaUri.Uri
			out.InvalidAfterConnect = resp.MediaUri.InvalidAfterConnect
			out.InvalidAfterReboot = resp.MediaUri.InvalidAfterReboot
			out.Timeout = resp.MediaUri.Timeout
		}
		return out, nil
	default:
		return Stream{}, ErrProfileService
	}
}

func (m *Media) bound(namespace string) bool {
	if m == nil || m.xaddr == nil {
		return false
	}
	_, ok := m.xaddr[namespace]
	return ok
}

func profilesFromMedia2(resp *media2.GetProfilesResponse) ProfileList {
	out := ProfileList{Service: NamespaceMedia2}
	if resp == nil {
		return out
	}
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

// serviceCaller fills the bound service address when a generated
// client passes an empty endpoint. The action namespace selects the address.
type serviceCaller struct {
	next  soap.Caller
	xaddr map[string]string
}

func (c serviceCaller) Call(ctx context.Context, endpoint, action string, request, response any) error {
	if endpoint == "" {
		if ns := namespaceOfAction(action); ns != "" {
			if addr := c.xaddr[ns]; addr != "" {
				endpoint = addr
			}
		}
	}
	return c.next.Call(ctx, endpoint, action, request, response)
}

func namespaceOfAction(action string) string {
	for _, ns := range []string{NamespaceMedia2, NamespaceMedia} {
		if strings.HasPrefix(action, ns+"/") {
			return ns
		}
	}
	return ""
}
