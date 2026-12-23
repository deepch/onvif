package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/deepch/onvif"
	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/device"
	"github.com/deepch/onvif/svc/deviceio"
	"github.com/deepch/onvif/svc/imaging"
	"github.com/deepch/onvif/svc/media"
	"github.com/deepch/onvif/svc/media2"
	"github.com/deepch/onvif/svc/ptz"
)

// Service namespaces the utilities check before they call.
const (
	namespaceImaging = "http://www.onvif.org/ver20/imaging/wsdl"
	namespacePTZ     = "http://www.onvif.org/ver20/ptz/wsdl"
)

// toolLineLimit keeps one utility result readable on the page.
const toolLineLimit = 400

// ptzSpeed is the velocity a move button sends, as a fraction of full speed.
const ptzSpeed = 0.5

// ptzTimeout bounds one move or stop. A pad press should answer quickly
// or say why it did not.
const ptzTimeout = 10 * time.Second

var (
	errNoProfile      = errors.New("pick a profile first")
	errNoPTZ          = errors.New("this profile has no PTZ configuration")
	errNoEncoder      = errors.New("this profile has no video encoder configuration")
	errNoVideoSource  = errors.New("this profile has no video source configuration")
	errNotConfirmed   = errors.New("delete was not confirmed")
	errEmptyName      = errors.New("profile name is empty")
	errUnknownGroup   = errors.New("unknown utility")
	errUnknownCommand = errors.New("unknown PTZ command")
	errNoPreset       = errors.New("pick a preset first")
	errPTZNotBound    = errors.New("the PTZ service is not bound on this camera")
)

// profileDetail is what the utilities need from a full GetProfiles answer.
type profileDetail struct {
	VideoSource  string
	VideoEncoder string
	PTZConfig    string
	PTZNode      string
}

type toolItem struct {
	Operation    string   `json:"operation"`
	Error        string   `json:"error,omitempty"`
	Unauthorized bool     `json:"unauthorized,omitempty"`
	Lines        []string `json:"lines,omitempty"`
}

// toolView is one utility answer. Error is set when the whole utility
// could not run, for example when its service is not bound.
type toolView struct {
	Group   string       `json:"group"`
	Service string       `json:"service,omitempty"`
	Profile string       `json:"profile,omitempty"`
	Error   string       `json:"error,omitempty"`
	Items   []toolItem   `json:"items"`
	Encoder *encoderView `json:"encoder,omitempty"`
	PTZ     bool         `json:"ptz,omitempty"`
	// NoPTZ is true when the profile has no PTZ configuration.
	NoPTZ   bool         `json:"noPTZ,omitempty"`
	Presets []presetView `json:"presets,omitempty"`
}

// encoderView holds the editable encoder fields and the choices the
// camera offered for them. Zero values were not in the response.
type encoderView struct {
	Token        string   `json:"token"`
	Encoding     string   `json:"encoding,omitempty"`
	Width        int      `json:"width,omitempty"`
	Height       int      `json:"height,omitempty"`
	FrameRate    float64  `json:"frameRate,omitempty"`
	Bitrate      int      `json:"bitrate,omitempty"`
	GovLength    int      `json:"govLength,omitempty"`
	Encodings    []string `json:"encodings,omitempty"`
	Resolutions  []string `json:"resolutions,omitempty"`
	FrameRateMin float64  `json:"frameRateMin,omitempty"`
	FrameRateMax float64  `json:"frameRateMax,omitempty"`
	BitrateMin   int      `json:"bitrateMin,omitempty"`
	BitrateMax   int      `json:"bitrateMax,omitempty"`
	GovLengthMin int      `json:"govLengthMin,omitempty"`
	GovLengthMax int      `json:"govLengthMax,omitempty"`
}

type toolRequest struct {
	Group   string `json:"group"`
	Token   string `json:"token"`
	Service string `json:"service"`
	// Namespace names the service a "service" read lists.
	Namespace string `json:"namespace,omitempty"`
}

type ptzRequest struct {
	Token   string `json:"token"`
	Service string `json:"service"`
	Command string `json:"command,omitempty"`
	// Preset is the preset token GotoPreset goes to.
	Preset string `json:"preset,omitempty"`
}

// presetView is one PTZ preset of the playing profile.
type presetView struct {
	Token string `json:"token"`
	Name  string `json:"name,omitempty"`
}

type encoderRequest struct {
	Token     string  `json:"token"`
	Service   string  `json:"service"`
	Encoding  string  `json:"encoding"`
	Width     int     `json:"width"`
	Height    int     `json:"height"`
	FrameRate float64 `json:"frameRate"`
	Bitrate   int     `json:"bitrate"`
	GovLength int     `json:"govLength"`
}

type createRequest struct {
	Name    string `json:"name"`
	Service string `json:"service"`
}

type deleteRequest struct {
	Token   string `json:"token"`
	Service string `json:"service"`
	Confirm bool   `json:"confirm"`
}

// toolRun collects the items of one utility and records each call in
// the call log with a short result.
type toolRun struct {
	a        *app
	password string
	view     *toolView
	// direct skips opMu. PTZ moves use it, so a pad press is sent at
	// once and never waits for a utility read that is still running.
	direct bool
}

func (a *app) newRun(group string) *toolRun {
	return &toolRun{a: a, password: a.currentPassword(), view: &toolView{Group: group, Items: []toolItem{}}}
}

// do runs one call. A fault is shown on the item and the run goes on
// with the next call.
func (r *toolRun) do(operation string, fn func() ([]string, error)) bool {
	var lines []string
	call := r.a.callResult
	if r.direct {
		call = r.a.directResult
	}
	err := call(operation, r.password, func() (string, error) {
		got, err := fn()
		if err != nil {
			return "", err
		}
		lines = limitLines(got)
		return summary(lines), nil
	})
	item := toolItem{Operation: operation, Lines: lines}
	if err != nil {
		item.Error = scrub(err.Error(), r.password, r.a.currentPassword())
		item.Unauthorized = unauthorized(err)
		item.Lines = nil
	}
	r.view.Items = append(r.view.Items, item)
	return err == nil
}

func (r *toolRun) unauthorized() bool {
	for _, item := range r.view.Items {
		if item.Unauthorized {
			return true
		}
	}
	return false
}

func (a *app) handleTool(w http.ResponseWriter, r *http.Request) {
	var req toolRequest
	if err := decodeJSON(w, r, &req); err != nil {
		a.write(w, http.StatusBadRequest, &response{Error: "invalid JSON"}, "")
		return
	}
	session := a.currentSession()
	if session == nil {
		a.write(w, http.StatusConflict, &response{Error: errNotConnected.Error()}, "")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), callTimeout)
	defer cancel()

	run := a.newRun(req.Group)
	switch req.Group {
	case "device":
		a.readDevice(ctx, session, run)
	case "network":
		a.readNetwork(ctx, session, run)
	case "media":
		a.readMedia(ctx, session, run, req.Token, req.Service)
	case "imaging":
		a.readImaging(ctx, session, run, req.Token, req.Service)
	case "ptz":
		a.readPTZ(ctx, session, run, req.Token, req.Service)
	case "deviceio":
		a.readDeviceIO(ctx, session, run)
	case "analytics":
		a.readAnalytics(ctx, session, run)
	case "service":
		a.readService(ctx, session, run, req.Namespace)
	default:
		a.write(w, http.StatusBadRequest, &response{Error: errUnknownGroup.Error()}, "")
		return
	}
	run.view.Error = scrub(run.view.Error, run.password, "")
	a.write(w, http.StatusOK, &response{
		Endpoint:     a.currentEndpoint(),
		Tool:         run.view,
		Unauthorized: run.unauthorized(),
	}, run.password)
}

func (a *app) readDevice(ctx context.Context, session *onvif.Session, run *toolRun) {
	c, ok := a.runVia(session, run, namespaceDevice)
	if !ok {
		return
	}
	run.do("GetDeviceInformation", func() ([]string, error) {
		return flat(device.GetDeviceInformation(ctx, c, device.GetDeviceInformationRequest{}))
	})
	run.do("GetSystemDateAndTime", func() ([]string, error) {
		return flat(device.GetSystemDateAndTime(ctx, c, device.GetSystemDateAndTimeRequest{}))
	})
	run.do("GetCapabilities", func() ([]string, error) {
		return flat(device.GetCapabilities(ctx, c, device.GetCapabilitiesRequest{Category: []schema.CapabilityCategory{"All"}}))
	})
	run.do("GetScopes", func() ([]string, error) {
		resp, err := device.GetScopes(ctx, c, device.GetScopesRequest{})
		if err != nil {
			return nil, err
		}
		lines := make([]string, 0, len(resp.Scopes))
		for _, scope := range resp.Scopes {
			lines = append(lines, scope.ScopeItem+" ("+string(scope.ScopeDef)+")")
		}
		return orNone(lines, "no scopes"), nil
	})
	run.do("GetUsers", func() ([]string, error) {
		resp, err := device.GetUsers(ctx, c, device.GetUsersRequest{})
		if err != nil {
			return nil, err
		}
		return userLines(resp.User), nil
	})
}

// readNetwork only reads. This program sends no network, DNS, NTP,
// gateway, or discovery Set, because those can take the camera off the LAN.
func (a *app) readNetwork(ctx context.Context, session *onvif.Session, run *toolRun) {
	c, ok := a.runVia(session, run, namespaceDevice)
	if !ok {
		return
	}
	run.do("GetNetworkInterfaces", func() ([]string, error) {
		return flat(device.GetNetworkInterfaces(ctx, c, device.GetNetworkInterfacesRequest{}))
	})
	run.do("GetNetworkProtocols", func() ([]string, error) {
		return flat(device.GetNetworkProtocols(ctx, c, device.GetNetworkProtocolsRequest{}))
	})
	run.do("GetNetworkDefaultGateway", func() ([]string, error) {
		return flat(device.GetNetworkDefaultGateway(ctx, c, device.GetNetworkDefaultGatewayRequest{}))
	})
	run.do("GetDNS", func() ([]string, error) {
		return flat(device.GetDNS(ctx, c, device.GetDNSRequest{}))
	})
	run.do("GetNTP", func() ([]string, error) {
		return flat(device.GetNTP(ctx, c, device.GetNTPRequest{}))
	})
	run.do("GetHostname", func() ([]string, error) {
		return flat(device.GetHostname(ctx, c, device.GetHostnameRequest{}))
	})
	run.do("GetDiscoveryMode", func() ([]string, error) {
		return flat(device.GetDiscoveryMode(ctx, c, device.GetDiscoveryModeRequest{}))
	})
}

// readDeviceIO reads the inputs and outputs the device I/O service lists.
// It sends no Set and no serial command.
func (a *app) readDeviceIO(ctx context.Context, session *onvif.Session, run *toolRun) {
	c, ok := a.runVia(session, run, namespaceDeviceIO)
	if !ok {
		return
	}
	run.do("GetVideoSources", func() ([]string, error) {
		return flat(deviceio.GetVideoSources(ctx, c, deviceio.Get{}))
	})
	run.do("GetAudioSources", func() ([]string, error) {
		return flat(deviceio.GetAudioSources(ctx, c, deviceio.Get{}))
	})
	run.do("GetAudioOutputs", func() ([]string, error) {
		return flat(deviceio.GetAudioOutputs(ctx, c, deviceio.Get{}))
	})
	run.do("GetRelayOutputs", func() ([]string, error) {
		return flat(deviceio.GetRelayOutputs(ctx, c, device.GetRelayOutputsRequest{}))
	})
	run.do("GetDigitalInputs", func() ([]string, error) {
		return flat(deviceio.GetDigitalInputs(ctx, c, deviceio.GetDigitalInputsRequest{}))
	})
	run.do("GetSerialPorts", func() ([]string, error) {
		return flat(deviceio.GetSerialPorts(ctx, c, deviceio.GetSerialPortsRequest{}))
	})
}

// runVia is via for a utility run. An absent service is the run error.
func (a *app) runVia(session *onvif.Session, run *toolRun, namespace string) (soapCaller, bool) {
	c, err := a.via(session, namespace)
	if err != nil {
		run.view.Error = err.Error()
		return nil, false
	}
	return c, true
}

// userLines lists names and levels only. A password in the response is
// never copied.
func userLines(users []schema.User) []string {
	lines := make([]string, 0, len(users))
	for _, user := range users {
		lines = append(lines, user.Username+": "+string(user.UserLevel))
	}
	return orNone(lines, "no users")
}

// mediaProfile finds the selected profile in the cached list and its
// configuration tokens. It may send one GetProfiles for the details.
func (a *app) mediaProfile(ctx context.Context, session *onvif.Session, run *toolRun, token, service string) (onvif.Profile, profileDetail, bool) {
	profile, ok := a.cachedProfile(token, service)
	if !ok {
		run.view.Error = errNoProfile.Error()
		return onvif.Profile{}, profileDetail{}, false
	}
	run.view.Profile = profile.Token
	run.view.Service = profile.Service
	if !a.bound(profile.Service) {
		run.view.Error = "the " + serviceName(profile.Service) + " service is not bound on this camera"
		return profile, profileDetail{}, false
	}
	detail, err := a.profileDetail(ctx, session, run, profile)
	if err != nil {
		run.view.Error = scrub(err.Error(), run.password, "")
		return profile, profileDetail{}, false
	}
	return profile, detail, true
}

func (a *app) readMedia(ctx context.Context, session *onvif.Session, run *toolRun, token, service string) {
	profile, detail, ok := a.mediaProfile(ctx, session, run, token, service)
	if !ok {
		return
	}
	c, ok := a.runVia(session, run, profile.Service)
	if !ok {
		return
	}
	a.readProfileData(ctx, run, c, profile)
	var enc *encoderView
	if profile.Service == onvif.NamespaceMedia2 {
		run.do("GetVideoSourceConfigurations", func() ([]string, error) {
			resp, err := media2.GetVideoSourceConfigurations(ctx, c, media2.GetConfiguration{})
			if err != nil {
				return nil, err
			}
			lines := []string{}
			for _, c := range resp.Configurations {
				lines = append(lines, fmt.Sprintf("%s (%s): source %s, %dx%d", c.Name, c.Token, c.SourceToken, c.Bounds.Width, c.Bounds.Height))
			}
			return orNone(lines, "no video sources"), nil
		})
		run.do("GetVideoEncoderConfigurations", func() ([]string, error) {
			resp, err := media2.GetVideoEncoderConfigurations(ctx, c, media2.GetConfiguration{})
			if err != nil {
				return nil, err
			}
			lines := []string{}
			for _, c := range resp.Configurations {
				lines = append(lines, encoder2Line(c))
				if string(c.Token) == detail.VideoEncoder {
					enc = encoder2View(c)
				}
			}
			return orNone(lines, "no video encoder configurations"), nil
		})
		run.do("GetAudioEncoderConfigurations", func() ([]string, error) {
			resp, err := media2.GetAudioEncoderConfigurations(ctx, c, media2.GetConfiguration{})
			if err != nil {
				return nil, err
			}
			lines := []string{}
			for _, c := range resp.Configurations {
				lines = append(lines, fmt.Sprintf("%s (%s): %s, %d kbps, %d Hz", c.Name, c.Token, c.Encoding, c.Bitrate, c.SampleRate))
			}
			return orNone(lines, "no audio encoder configurations"), nil
		})
		run.do("GetVideoEncoderConfigurationOptions", func() ([]string, error) {
			resp, err := media2.GetVideoEncoderConfigurationOptions(ctx, c, media2.GetConfiguration{
				ConfigurationToken: ptr(schema.ReferenceToken(detail.VideoEncoder)),
				ProfileToken:       ptr(schema.ReferenceToken(profile.Token)),
			})
			if err != nil {
				return nil, err
			}
			if enc == nil {
				enc = &encoderView{Token: detail.VideoEncoder}
			}
			return options2Lines(resp.Options, enc), nil
		})
	} else {
		run.do("GetAudioSources", func() ([]string, error) {
			resp, err := media.GetAudioSources(ctx, c, media.GetAudioSourcesRequest{})
			if err != nil {
				return nil, err
			}
			lines := []string{}
			for _, s := range resp.AudioSources {
				lines = append(lines, fmt.Sprintf("%s: %d channels", s.Token, s.Channels))
			}
			return orNone(lines, "no audio sources"), nil
		})
		run.do("GetVideoEncoderConfigurations", func() ([]string, error) {
			resp, err := media.GetVideoEncoderConfigurations(ctx, c, media.GetVideoEncoderConfigurationsRequest{})
			if err != nil {
				return nil, err
			}
			lines := []string{}
			for _, c := range resp.Configurations {
				lines = append(lines, encoderLine(c))
				if string(c.Token) == detail.VideoEncoder {
					enc = encoderViewOf(c)
				}
			}
			return orNone(lines, "no video encoder configurations"), nil
		})
		run.do("GetAudioEncoderConfigurations", func() ([]string, error) {
			resp, err := media.GetAudioEncoderConfigurations(ctx, c, media.GetAudioEncoderConfigurationsRequest{})
			if err != nil {
				return nil, err
			}
			lines := []string{}
			for _, c := range resp.Configurations {
				lines = append(lines, fmt.Sprintf("%s (%s): %s, %d kbps, %d Hz", c.Name, c.Token, c.Encoding, c.Bitrate, c.SampleRate))
			}
			return orNone(lines, "no audio encoder configurations"), nil
		})
		run.do("GetVideoEncoderConfigurationOptions", func() ([]string, error) {
			resp, err := media.GetVideoEncoderConfigurationOptions(ctx, c, media.GetVideoEncoderConfigurationOptionsRequest{
				ConfigurationToken: ptr(schema.ReferenceToken(detail.VideoEncoder)),
				ProfileToken:       ptr(schema.ReferenceToken(profile.Token)),
			})
			if err != nil {
				return nil, err
			}
			if enc == nil {
				enc = &encoderView{Token: detail.VideoEncoder}
			}
			return optionsLines(resp.Options, enc), nil
		})
	}
	if detail.VideoEncoder != "" && enc != nil && enc.Token != "" {
		run.view.Encoder = enc
	}
}

func (a *app) readImaging(ctx context.Context, session *onvif.Session, run *toolRun, token, service string) {
	if !a.bound(namespaceImaging) {
		run.view.Error = "the imaging service is not bound on this camera"
		return
	}
	_, detail, ok := a.mediaProfile(ctx, session, run, token, service)
	if !ok {
		return
	}
	if detail.VideoSource == "" {
		run.view.Error = errNoVideoSource.Error()
		return
	}
	c, ok := a.runVia(session, run, namespaceImaging)
	if !ok {
		return
	}
	source := schema.ReferenceToken(detail.VideoSource)
	run.do("GetImagingSettings", func() ([]string, error) {
		return flat(imaging.GetImagingSettings(ctx, c, imaging.GetImagingSettingsRequest{VideoSourceToken: source}))
	})
	run.do("GetOptions", func() ([]string, error) {
		return flat(imaging.GetOptions(ctx, c, imaging.GetOptionsRequest{VideoSourceToken: source}))
	})
}

func (a *app) readPTZ(ctx context.Context, session *onvif.Session, run *toolRun, token, service string) {
	if !a.bound(namespacePTZ) {
		run.view.Error = "the PTZ service is not bound on this camera"
		return
	}
	profile, detail, ok := a.mediaProfile(ctx, session, run, token, service)
	if !ok {
		return
	}
	if detail.PTZConfig == "" && detail.PTZNode == "" {
		run.view.Error = errNoPTZ.Error()
		return
	}
	c, ok := a.runVia(session, run, namespacePTZ)
	if !ok {
		return
	}
	run.view.PTZ = true
	pt := schema.ReferenceToken(profile.Token)
	run.do("GetStatus", func() ([]string, error) {
		return flat(ptz.GetStatus(ctx, c, ptz.GetStatusRequest{ProfileToken: pt}))
	})
	run.do("GetPresets", func() ([]string, error) {
		resp, err := ptz.GetPresets(ctx, c, ptz.GetPresetsRequest{ProfileToken: pt})
		if err != nil {
			return nil, err
		}
		lines := []string{}
		for _, p := range resp.Preset {
			lines = append(lines, string(val(p.Name))+" ("+string(val(p.Token))+")")
		}
		return orNone(lines, "no presets"), nil
	})
	run.do("GetNodes", func() ([]string, error) {
		return flat(ptz.GetNodes(ctx, c, ptz.GetNodesRequest{}))
	})
	run.do("GetConfigurations", func() ([]string, error) {
		return flat(ptz.GetConfigurations(ctx, c, ptz.GetConfigurationsRequest{}))
	})
}

// ptzTarget is the profile and PTZ caller a stage control acts on.
type ptzTarget struct {
	run     *toolRun
	caller  soapCaller
	profile schema.ReferenceToken
	ctx     context.Context
}

// ptzStart checks the session, the PTZ binding, and the profile's PTZ
// configuration before a stage control calls the camera. The profile
// comes from the cached list. When its configuration tokens are not
// cached yet, one GetProfiles reads them first. A refusal is written to
// the response and the call log, so it is never silent. cancel is nil
// when ok is false.
func (a *app) ptzStart(w http.ResponseWriter, r *http.Request, group, operation, token, service string) (ptzTarget, context.CancelFunc, bool) {
	session := a.currentSession()
	if session == nil {
		a.write(w, http.StatusConflict, &response{Error: errNotConnected.Error()}, "")
		return ptzTarget{}, nil, false
	}
	run := a.newRun(group)
	run.direct = true
	start := time.Now()
	fail := func(err error) {
		a.record(operation, start, err, run.password)
		run.view.Error = scrub(err.Error(), run.password, "")
		if errors.Is(err, errNoPTZ) {
			run.view.NoPTZ = true
		}
		a.write(w, http.StatusConflict, &response{Tool: run.view, Error: run.view.Error, Step: operation, Unauthorized: unauthorized(err)}, run.password)
	}
	if !a.bound(namespacePTZ) {
		fail(errPTZNotBound)
		return ptzTarget{}, nil, false
	}
	profile, found := a.cachedProfile(token, service)
	if !found {
		fail(errNoProfile)
		return ptzTarget{}, nil, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), ptzTimeout)
	detail, err := a.profileDetail(ctx, session, run, profile)
	if err != nil {
		cancel()
		fail(err)
		return ptzTarget{}, nil, false
	}
	if detail.PTZConfig == "" && detail.PTZNode == "" {
		cancel()
		fail(errNoPTZ)
		return ptzTarget{}, nil, false
	}
	c, err := a.via(session, namespacePTZ)
	if err != nil {
		cancel()
		fail(err)
		return ptzTarget{}, nil, false
	}
	run.view.Profile = profile.Token
	run.view.PTZ = true
	return ptzTarget{run: run, caller: c, profile: schema.ReferenceToken(profile.Token), ctx: ctx}, cancel, true
}

// handlePTZ sends ContinuousMove or Stop for a pad press.
func (a *app) handlePTZ(w http.ResponseWriter, r *http.Request) {
	var req ptzRequest
	if err := decodeJSON(w, r, &req); err != nil {
		a.write(w, http.StatusBadRequest, &response{Error: "invalid JSON"}, "")
		return
	}
	if a.currentSession() == nil {
		a.write(w, http.StatusConflict, &response{Error: errNotConnected.Error()}, "")
		return
	}
	speed, stop, ok := ptzVelocity(req.Command)
	if !ok {
		a.write(w, http.StatusBadRequest, &response{Error: errUnknownCommand.Error()}, "")
		return
	}
	operation := "ContinuousMove"
	if stop {
		operation = "Stop"
	}
	t, cancel, ok := a.ptzStart(w, r, "ptz", operation, req.Token, req.Service)
	if !ok {
		return
	}
	defer cancel()
	if stop {
		t.run.do("Stop", func() ([]string, error) {
			_, err := ptz.Stop(t.ctx, t.caller, ptz.StopRequest{ProfileToken: t.profile, PanTilt: ptr(true), Zoom: ptr(true)})
			return []string{"stopped"}, err
		})
	} else {
		t.run.do("ContinuousMove", func() ([]string, error) {
			_, err := ptz.ContinuousMove(t.ctx, t.caller, ptz.ContinuousMoveRequest{ProfileToken: t.profile, Velocity: speed, Timeout: ptr("PT1S")})
			return []string{req.Command}, err
		})
	}
	a.write(w, http.StatusOK, &response{Tool: t.run.view, Unauthorized: t.run.unauthorized()}, t.run.password)
}

// handlePresets reads the presets of one profile for the stage list.
// Each preset keeps its name and token. NoPTZ is set when the profile
// has no PTZ configuration, so the page can hide the controls.
func (a *app) handlePresets(w http.ResponseWriter, r *http.Request) {
	var req ptzRequest
	if err := decodeJSON(w, r, &req); err != nil {
		a.write(w, http.StatusBadRequest, &response{Error: "invalid JSON"}, "")
		return
	}
	t, cancel, ok := a.ptzStart(w, r, "presets", "GetPresets", req.Token, req.Service)
	if !ok {
		return
	}
	defer cancel()
	t.run.view.Presets = []presetView{}
	t.run.do("GetPresets", func() ([]string, error) {
		resp, err := ptz.GetPresets(t.ctx, t.caller, ptz.GetPresetsRequest{ProfileToken: t.profile})
		if err != nil {
			return nil, err
		}
		lines := []string{}
		for _, p := range resp.Preset {
			t.run.view.Presets = append(t.run.view.Presets, presetView{Token: string(val(p.Token)), Name: string(val(p.Name))})
			lines = append(lines, string(val(p.Name))+" ("+string(val(p.Token))+")")
		}
		return orNone(lines, "no presets"), nil
	})
	a.write(w, http.StatusOK, &response{Tool: t.run.view, Unauthorized: t.run.unauthorized()}, t.run.password)
}

// handleGotoPreset sends GotoPreset with the camera's default speed.
func (a *app) handleGotoPreset(w http.ResponseWriter, r *http.Request) {
	var req ptzRequest
	if err := decodeJSON(w, r, &req); err != nil {
		a.write(w, http.StatusBadRequest, &response{Error: "invalid JSON"}, "")
		return
	}
	if strings.TrimSpace(req.Preset) == "" {
		a.write(w, http.StatusBadRequest, &response{Error: errNoPreset.Error()}, "")
		return
	}
	t, cancel, ok := a.ptzStart(w, r, "ptz", "GotoPreset", req.Token, req.Service)
	if !ok {
		return
	}
	defer cancel()
	t.run.do("GotoPreset", func() ([]string, error) {
		_, err := ptz.GotoPreset(t.ctx, t.caller, ptz.GotoPresetRequest{ProfileToken: t.profile, PresetToken: schema.ReferenceToken(req.Preset)})
		return []string{req.Preset}, err
	})
	a.write(w, http.StatusOK, &response{Tool: t.run.view, Unauthorized: t.run.unauthorized()}, t.run.password)
}

// ptzVelocity is the speed of one pad button. Unset fields are not
// sent, so a pan-only move carries x and no y, and a zoom-only move
// carries no PanTilt. Each button sets only the axis it moves.
func ptzVelocity(command string) (schema.PTZSpeed, bool, bool) {
	var v schema.PTZSpeed
	pan := func(x, y *float64) { v.PanTilt = &schema.Vector2D{X: x, Y: y} }
	switch command {
	case "left":
		pan(ptr(-ptzSpeed), nil)
	case "right":
		pan(ptr(float64(ptzSpeed)), nil)
	case "up":
		pan(nil, ptr(float64(ptzSpeed)))
	case "down":
		pan(nil, ptr(-ptzSpeed))
	case "zoomin":
		v.Zoom = &schema.Vector1D{X: ptzSpeed}
	case "zoomout":
		v.Zoom = &schema.Vector1D{X: -ptzSpeed}
	case "stop":
		return v, true, true
	default:
		return v, false, false
	}
	return v, false, true
}

// handleEncoder changes the selected profile's video encoder with the
// same configuration token. Fields left at zero keep the camera value.
func (a *app) handleEncoder(w http.ResponseWriter, r *http.Request) {
	var req encoderRequest
	if err := decodeJSON(w, r, &req); err != nil {
		a.write(w, http.StatusBadRequest, &response{Error: "invalid JSON"}, "")
		return
	}
	session := a.currentSession()
	if session == nil {
		a.write(w, http.StatusConflict, &response{Error: errNotConnected.Error()}, "")
		return
	}
	if req.Width < 0 || req.Height < 0 || req.FrameRate < 0 || req.Bitrate < 0 || req.GovLength < 0 {
		a.write(w, http.StatusBadRequest, &response{Error: "encoder values must not be negative"}, "")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), callTimeout)
	defer cancel()
	run := a.newRun("encoder")
	profile, detail, ok := a.mediaProfile(ctx, session, run, req.Token, req.Service)
	if !ok {
		a.write(w, http.StatusConflict, &response{Tool: run.view, Error: run.view.Error, Step: "SetVideoEncoderConfiguration", Unauthorized: run.unauthorized()}, run.password)
		return
	}
	if detail.VideoEncoder == "" {
		a.write(w, http.StatusConflict, &response{Tool: run.view, Error: errNoEncoder.Error(), Step: "SetVideoEncoderConfiguration"}, run.password)
		return
	}
	c, err := a.via(session, profile.Service)
	if err != nil {
		a.write(w, http.StatusConflict, &response{Tool: run.view, Error: err.Error(), Step: "SetVideoEncoderConfiguration"}, run.password)
		return
	}
	encToken := schema.ReferenceToken(detail.VideoEncoder)
	set := false
	if profile.Service == onvif.NamespaceMedia2 {
		var current schema.VideoEncoder2Configuration
		found := false
		if run.do("GetVideoEncoderConfigurations", func() ([]string, error) {
			resp, err := media2.GetVideoEncoderConfigurations(ctx, c, media2.GetConfiguration{ConfigurationToken: &encToken})
			if err != nil {
				return nil, err
			}
			for _, c := range resp.Configurations {
				if c.Token == encToken {
					current, found = c, true
				}
			}
			if !found {
				return nil, errNoEncoder
			}
			return []string{encoder2Line(current)}, nil
		}) {
			applyEncoder2(&current, req)
			set = run.do("SetVideoEncoderConfiguration", func() ([]string, error) {
				_, err := media2.SetVideoEncoderConfiguration(ctx, c, media2.SetVideoEncoderConfigurationRequest{Configuration: current})
				return []string{encoder2Line(current)}, err
			})
		}
	} else {
		var current schema.VideoEncoderConfiguration
		if run.do("GetVideoEncoderConfiguration", func() ([]string, error) {
			resp, err := media.GetVideoEncoderConfiguration(ctx, c, media.GetVideoEncoderConfigurationRequest{ConfigurationToken: encToken})
			if err != nil {
				return nil, err
			}
			current = resp.Configuration
			return []string{encoderLine(current)}, nil
		}) {
			current.Token = encToken
			applyEncoder(&current, req)
			set = run.do("SetVideoEncoderConfiguration", func() ([]string, error) {
				_, err := media.SetVideoEncoderConfiguration(ctx, c, media.SetVideoEncoderConfigurationRequest{Configuration: current, ForcePersistence: true})
				return []string{encoderLine(current)}, err
			})
		}
	}
	if !set {
		last := run.view.Items[len(run.view.Items)-1]
		a.write(w, http.StatusBadGateway, &response{Tool: run.view, Error: last.Error, Step: last.Operation, Unauthorized: run.unauthorized()}, run.password)
		return
	}
	profiles, err := a.loadProfiles(ctx, session, "RefreshProfiles", run.password)
	if err != nil {
		a.write(w, http.StatusBadGateway, &response{Tool: run.view, Error: err.Error(), Step: "RefreshProfiles", Unauthorized: unauthorized(err)}, run.password)
		return
	}
	a.write(w, http.StatusOK, &response{Endpoint: a.currentEndpoint(), Tool: run.view, Profiles: profiles}, run.password)
}

func applyEncoder(c *schema.VideoEncoderConfiguration, req encoderRequest) {
	if e := strings.TrimSpace(req.Encoding); e != "" {
		c.Encoding = schema.VideoEncoding(e)
	}
	if req.Width > 0 && req.Height > 0 {
		c.Resolution = schema.VideoResolution{Width: req.Width, Height: req.Height}
	}
	if (req.FrameRate > 0 || req.Bitrate > 0) && c.RateControl == nil {
		c.RateControl = &schema.VideoRateControl{}
	}
	if req.FrameRate > 0 {
		c.RateControl.FrameRateLimit = int(req.FrameRate + 0.5)
	}
	if req.Bitrate > 0 {
		c.RateControl.BitrateLimit = req.Bitrate
	}
	if req.GovLength > 0 {
		switch c.Encoding {
		case "MPEG4":
			if c.MPEG4 == nil {
				c.MPEG4 = &schema.Mpeg4Configuration{}
			}
			c.MPEG4.GovLength = req.GovLength
		default:
			if c.H264 == nil {
				c.H264 = &schema.H264Configuration{}
			}
			c.H264.GovLength = req.GovLength
		}
	}
}

func applyEncoder2(c *schema.VideoEncoder2Configuration, req encoderRequest) {
	if e := strings.TrimSpace(req.Encoding); e != "" {
		c.Encoding = e
	}
	if req.Width > 0 && req.Height > 0 {
		c.Resolution = schema.VideoResolution2{Width: req.Width, Height: req.Height}
	}
	if (req.FrameRate > 0 || req.Bitrate > 0) && c.RateControl == nil {
		c.RateControl = &schema.VideoRateControl2{}
	}
	if req.FrameRate > 0 {
		c.RateControl.FrameRateLimit = req.FrameRate
	}
	if req.Bitrate > 0 {
		c.RateControl.BitrateLimit = req.Bitrate
	}
	if req.GovLength > 0 {
		c.GovLength = ptr(req.GovLength)
	}
}

// handleCreateProfile creates a profile on the service the profile list
// came from, refreshes the list, and names the new token.
func (a *app) handleCreateProfile(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	if err := decodeJSON(w, r, &req); err != nil {
		a.write(w, http.StatusBadRequest, &response{Error: "invalid JSON"}, "")
		return
	}
	session := a.currentSession()
	if session == nil {
		a.write(w, http.StatusConflict, &response{Error: errNotConnected.Error()}, "")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		a.write(w, http.StatusBadRequest, &response{Error: errEmptyName.Error(), Step: "CreateProfile"}, "")
		return
	}
	service := a.profileService(req.Service)
	run := a.newRun("profiles")
	run.view.Service = service
	c, err := a.via(session, service)
	if err != nil {
		a.write(w, http.StatusConflict, &response{Tool: run.view, Error: err.Error(), Step: "CreateProfile"}, run.password)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), callTimeout)
	defer cancel()
	var created string
	ok := run.do("CreateProfile", func() ([]string, error) {
		if service == onvif.NamespaceMedia2 {
			resp, err := media2.CreateProfile(ctx, c, media2.CreateProfileRequest{Name: schema.Name(name)})
			if err != nil {
				return nil, err
			}
			created = string(resp.Token)
		} else {
			resp, err := media.CreateProfile(ctx, c, media.CreateProfileRequest{Name: schema.Name(name)})
			if err != nil {
				return nil, err
			}
			created = string(resp.Profile.Token)
		}
		return []string{name + " (" + created + ")"}, nil
	})
	if !ok {
		last := run.view.Items[len(run.view.Items)-1]
		a.write(w, http.StatusBadGateway, &response{Tool: run.view, Error: last.Error, Step: "CreateProfile", Unauthorized: last.Unauthorized}, run.password)
		return
	}
	profiles, err := a.loadProfiles(ctx, session, "RefreshProfiles", run.password)
	if err != nil {
		a.write(w, http.StatusBadGateway, &response{Tool: run.view, Error: err.Error(), Step: "RefreshProfiles", Unauthorized: unauthorized(err)}, run.password)
		return
	}
	a.write(w, http.StatusOK, &response{Endpoint: a.currentEndpoint(), Tool: run.view, Profiles: profiles, Created: created}, run.password)
}

// handleDeleteProfile deletes one profile after the page confirmed it.
func (a *app) handleDeleteProfile(w http.ResponseWriter, r *http.Request) {
	var req deleteRequest
	if err := decodeJSON(w, r, &req); err != nil {
		a.write(w, http.StatusBadRequest, &response{Error: "invalid JSON"}, "")
		return
	}
	if !req.Confirm {
		a.write(w, http.StatusBadRequest, &response{Error: errNotConfirmed.Error(), Step: "DeleteProfile"}, "")
		return
	}
	session := a.currentSession()
	if session == nil {
		a.write(w, http.StatusConflict, &response{Error: errNotConnected.Error()}, "")
		return
	}
	profile, found := a.cachedProfile(req.Token, req.Service)
	if !found {
		a.write(w, http.StatusBadRequest, &response{Error: errNoProfile.Error(), Step: "DeleteProfile"}, "")
		return
	}
	run := a.newRun("profiles")
	run.view.Service = profile.Service
	run.view.Profile = profile.Token
	c, err := a.via(session, profile.Service)
	if err != nil {
		a.write(w, http.StatusConflict, &response{Tool: run.view, Error: err.Error(), Step: "DeleteProfile"}, run.password)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), callTimeout)
	defer cancel()
	ok := run.do("DeleteProfile", func() ([]string, error) {
		var err error
		if profile.Service == onvif.NamespaceMedia2 {
			_, err = media2.DeleteProfile(ctx, c, media2.DeleteProfileRequest{Token: schema.ReferenceToken(profile.Token)})
		} else {
			_, err = media.DeleteProfile(ctx, c, media.DeleteProfileRequest{ProfileToken: schema.ReferenceToken(profile.Token)})
		}
		return []string{"deleted " + profile.Token}, err
	})
	if !ok {
		last := run.view.Items[len(run.view.Items)-1]
		a.write(w, http.StatusBadGateway, &response{Tool: run.view, Error: last.Error, Step: "DeleteProfile", Unauthorized: last.Unauthorized}, run.password)
		return
	}
	profiles, err := a.loadProfiles(ctx, session, "RefreshProfiles", run.password)
	if err != nil {
		a.write(w, http.StatusBadGateway, &response{Tool: run.view, Error: err.Error(), Step: "RefreshProfiles", Unauthorized: unauthorized(err)}, run.password)
		return
	}
	a.write(w, http.StatusOK, &response{Endpoint: a.currentEndpoint(), Tool: run.view, Profiles: profiles}, run.password)
}

// profileService picks the media service for CreateProfile: the one the
// page names, else the one the profile list came from, else Media2 when
// bound, else Media.
func (a *app) profileService(want string) string {
	if want == onvif.NamespaceMedia2 || want == onvif.NamespaceMedia {
		return want
	}
	a.mu.Lock()
	if len(a.profiles) > 0 {
		s := a.profiles[0].Service
		a.mu.Unlock()
		return s
	}
	a.mu.Unlock()
	if a.bound(onvif.NamespaceMedia2) {
		return onvif.NamespaceMedia2
	}
	return onvif.NamespaceMedia
}

func (a *app) bound(namespace string) bool {
	session := a.currentSession()
	if session == nil {
		return false
	}
	for _, svc := range session.Services() {
		if svc.Namespace == namespace {
			return true
		}
	}
	return false
}

func (a *app) cachedProfile(token, service string) (onvif.Profile, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return findProfile(a.profiles, token, service)
}

func detailKey(p onvif.Profile) string {
	return p.Service + "\x00" + p.Token
}

func (a *app) cachedDetail(p onvif.Profile) (profileDetail, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.details == nil {
		return profileDetail{}, false
	}
	d, ok := a.details[detailKey(p)]
	return d, ok
}

// profileDetail returns the configuration tokens of p. The first use
// after a refresh sends one GetProfiles to p's service and caches all.
func (a *app) profileDetail(ctx context.Context, session *onvif.Session, run *toolRun, p onvif.Profile) (profileDetail, error) {
	if d, ok := a.cachedDetail(p); ok {
		return d, nil
	}
	c, err := a.via(session, p.Service)
	if err != nil {
		return profileDetail{}, err
	}
	found := map[string]profileDetail{}
	ok := run.do("GetProfiles", func() ([]string, error) {
		if p.Service == onvif.NamespaceMedia2 {
			resp, err := media2.GetProfiles(ctx, c, media2.GetProfilesRequest{Type: []string{"All"}})
			if err != nil {
				return nil, err
			}
			for _, mp := range resp.Profiles {
				c := mp.Configurations
				found[onvif.NamespaceMedia2+"\x00"+string(mp.Token)] = profileDetail{
					VideoSource:  string(val(c.VideoSource).SourceToken),
					VideoEncoder: string(val(c.VideoEncoder).Token),
					PTZConfig:    string(val(c.PTZ).Token),
					PTZNode:      string(val(c.PTZ).NodeToken),
				}
			}
		} else {
			resp, err := media.GetProfiles(ctx, c, media.GetProfilesRequest{})
			if err != nil {
				return nil, err
			}
			for _, mp := range resp.Profiles {
				found[onvif.NamespaceMedia+"\x00"+string(mp.Token)] = profileDetail{
					VideoSource:  string(val(mp.VideoSourceConfiguration).SourceToken),
					VideoEncoder: string(val(mp.VideoEncoderConfiguration).Token),
					PTZConfig:    string(val(mp.PTZConfiguration).Token),
					PTZNode:      string(val(mp.PTZConfiguration).NodeToken),
				}
			}
		}
		return []string{fmt.Sprintf("%d profiles with configurations", len(found))}, nil
	})
	if !ok {
		last := run.view.Items[len(run.view.Items)-1]
		return profileDetail{}, errors.New("GetProfiles failed: " + last.Error)
	}
	a.mu.Lock()
	if a.session == session {
		if a.details == nil {
			a.details = map[string]profileDetail{}
		}
		for k, v := range found {
			a.details[k] = v
		}
	}
	a.mu.Unlock()
	d, ok := found[detailKey(p)]
	if !ok {
		return profileDetail{}, errors.New("profile " + p.Token + " was not in GetProfiles")
	}
	return d, nil
}

func serviceName(namespace string) string {
	switch namespace {
	case onvif.NamespaceMedia2:
		return "Media2"
	case onvif.NamespaceMedia:
		return "Media"
	case namespaceImaging:
		return "imaging"
	case namespacePTZ:
		return "PTZ"
	case namespaceDevice:
		return "device"
	case namespaceDeviceIO:
		return "device I/O"
	case namespaceEvents:
		return "event"
	}
	return namespace
}

func encoderLine(c schema.VideoEncoderConfiguration) string {
	gov := val(c.H264).GovLength
	if c.Encoding == "MPEG4" {
		gov = val(c.MPEG4).GovLength
	}
	return encoderText(string(c.Name), string(c.Token), string(c.Encoding), c.Resolution.Width, c.Resolution.Height, float64(val(c.RateControl).FrameRateLimit), val(c.RateControl).BitrateLimit, gov)
}

func encoder2Line(c schema.VideoEncoder2Configuration) string {
	return encoderText(string(c.Name), string(c.Token), c.Encoding, c.Resolution.Width, c.Resolution.Height, val(c.RateControl).FrameRateLimit, val(c.RateControl).BitrateLimit, val(c.GovLength))
}

func encoderText(name, token, encoding string, width, height int, fps float64, bitrate, gov int) string {
	parts := []string{}
	if encoding != "" {
		parts = append(parts, encoding)
	}
	if width > 0 && height > 0 {
		parts = append(parts, fmt.Sprintf("%dx%d", width, height))
	}
	if fps > 0 {
		parts = append(parts, number(fps)+" fps")
	}
	if bitrate > 0 {
		parts = append(parts, fmt.Sprintf("%d kbps", bitrate))
	}
	if gov > 0 {
		parts = append(parts, fmt.Sprintf("GovLength %d", gov))
	}
	return name + " (" + token + "): " + strings.Join(parts, ", ")
}

func encoderViewOf(c schema.VideoEncoderConfiguration) *encoderView {
	gov := val(c.H264).GovLength
	if c.Encoding == "MPEG4" {
		gov = val(c.MPEG4).GovLength
	}
	return &encoderView{
		Token:     string(c.Token),
		Encoding:  string(c.Encoding),
		Width:     c.Resolution.Width,
		Height:    c.Resolution.Height,
		FrameRate: float64(val(c.RateControl).FrameRateLimit),
		Bitrate:   val(c.RateControl).BitrateLimit,
		GovLength: gov,
	}
}

func encoder2View(c schema.VideoEncoder2Configuration) *encoderView {
	return &encoderView{
		Token:     string(c.Token),
		Encoding:  c.Encoding,
		Width:     c.Resolution.Width,
		Height:    c.Resolution.Height,
		FrameRate: val(c.RateControl).FrameRateLimit,
		Bitrate:   val(c.RateControl).BitrateLimit,
		GovLength: val(c.GovLength),
	}
}

// optionsLines summarises Media options and fills the editor choices.
func optionsLines(o schema.VideoEncoderConfigurationOptions, enc *encoderView) []string {
	lines := []string{}
	if o.QualityRange.Max > 0 {
		lines = append(lines, fmt.Sprintf("Quality %d–%d", o.QualityRange.Min, o.QualityRange.Max))
	}
	add := func(name string, res []schema.VideoResolution, fps, gov schema.IntRange) {
		if len(res) == 0 && fps.Max == 0 {
			return
		}
		enc.Encodings = appendUnique(enc.Encodings, name)
		sizes := resolutions(res)
		lines = append(lines, name+" resolutions: "+strings.Join(sizes, ", "))
		if fps.Max > 0 {
			lines = append(lines, fmt.Sprintf("%s frame rate %d–%d", name, fps.Min, fps.Max))
		}
		if gov.Max > 0 {
			lines = append(lines, fmt.Sprintf("%s GovLength %d–%d", name, gov.Min, gov.Max))
		}
		if name == enc.Encoding || enc.Encoding == "" {
			enc.Resolutions = sizes
			enc.FrameRateMin, enc.FrameRateMax = float64(fps.Min), float64(fps.Max)
			enc.GovLengthMin, enc.GovLengthMax = gov.Min, gov.Max
		}
	}
	h264, mpeg4, jpeg := val(o.H264), val(o.MPEG4), val(o.JPEG)
	add("H264", h264.ResolutionsAvailable, h264.FrameRateRange, h264.GovLengthRange)
	add("MPEG4", mpeg4.ResolutionsAvailable, mpeg4.FrameRateRange, mpeg4.GovLengthRange)
	add("JPEG", jpeg.ResolutionsAvailable, jpeg.FrameRateRange, schema.IntRange{})
	if b := val(val(o.Extension).H264).BitrateRange; b.Max > 0 {
		lines = append(lines, fmt.Sprintf("H264 bitrate %d–%d kbps", b.Min, b.Max))
		if enc.Encoding == "H264" || enc.Encoding == "" {
			enc.BitrateMin, enc.BitrateMax = b.Min, b.Max
		}
	}
	return orNone(lines, "no options")
}

// options2Lines summarises Media2 options and fills the editor choices.
func options2Lines(list []schema.VideoEncoder2ConfigurationOptions, enc *encoderView) []string {
	lines := []string{}
	for _, o := range list {
		enc.Encodings = appendUnique(enc.Encodings, o.Encoding)
		sizes := resolutions2(o.ResolutionsAvailable)
		line := o.Encoding + ": " + strings.Join(sizes, ", ")
		if val(o.FrameRatesSupported) != "" {
			line += "; frame rates " + string(val(o.FrameRatesSupported))
		}
		if o.BitrateRange.Max > 0 {
			line += fmt.Sprintf("; bitrate %d–%d kbps", o.BitrateRange.Min, o.BitrateRange.Max)
		}
		if val(o.GovLengthRange) != "" {
			line += "; GovLength " + string(val(o.GovLengthRange))
		}
		lines = append(lines, line)
		if o.Encoding == enc.Encoding || (enc.Encoding == "" && len(enc.Resolutions) == 0) {
			enc.Resolutions = sizes
			enc.BitrateMin, enc.BitrateMax = o.BitrateRange.Min, o.BitrateRange.Max
			if rates := floats(string(val(o.FrameRatesSupported))); len(rates) > 0 {
				enc.FrameRateMin, enc.FrameRateMax = rates[0], rates[len(rates)-1]
			}
			if gov := floats(string(val(o.GovLengthRange))); len(gov) > 0 {
				enc.GovLengthMin, enc.GovLengthMax = int(gov[0]), int(gov[len(gov)-1])
			}
		}
	}
	return orNone(lines, "no options")
}

func resolutions(in []schema.VideoResolution) []string {
	out := make([]string, 0, len(in))
	for _, r := range in {
		out = appendUnique(out, fmt.Sprintf("%dx%d", r.Width, r.Height))
	}
	return out
}

func resolutions2(in []schema.VideoResolution2) []string {
	out := make([]string, 0, len(in))
	for _, r := range in {
		out = appendUnique(out, fmt.Sprintf("%dx%d", r.Width, r.Height))
	}
	return out
}

func floats(list string) []float64 {
	out := []float64{}
	for _, f := range strings.Fields(list) {
		if v, err := strconv.ParseFloat(f, 64); err == nil {
			out = append(out, v)
		}
	}
	sort.Float64s(out)
	return out
}

func appendUnique(list []string, v string) []string {
	if v == "" {
		return list
	}
	for _, have := range list {
		if have == v {
			return list
		}
	}
	return append(list, v)
}

func number(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func orNone(lines []string, none string) []string {
	if len(lines) == 0 {
		return []string{none}
	}
	return lines
}

func limitLines(lines []string) []string {
	if len(lines) <= toolLineLimit {
		return lines
	}
	more := len(lines) - toolLineLimit
	return append(lines[:toolLineLimit:toolLineLimit], fmt.Sprintf("… %d more", more))
}

// summary is the call log text for one read: the first three lines,
// and a count when there are more.
func summary(lines []string) string {
	const shown = 3
	if len(lines) <= shown {
		return strings.Join(lines, "; ")
	}
	return fmt.Sprintf("%s (+%d more)", strings.Join(lines[:shown], "; "), len(lines)-shown)
}

// flat turns a response into "Path: value" lines. Fields named Password
// are skipped at every depth.
func flat[T any](resp *T, err error) ([]string, error) {
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return []string{"empty response"}, nil
	}
	lines := []string{}
	flatten(reflect.ValueOf(resp).Elem(), "", &lines)
	return orNone(lines, "empty response"), nil
}

func flatten(v reflect.Value, path string, lines *[]string) {
	if len(*lines) > toolLineLimit {
		return
	}
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return
		}
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.Struct:
		if !hasValue(v) {
			return
		}
		t := v.Type()
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() || f.Anonymous {
				continue
			}
			if strings.Contains(strings.ToLower(f.Name), "password") {
				continue
			}
			child := f.Name
			if path != "" {
				child = path + "." + f.Name
			}
			flatten(v.Field(i), child, lines)
		}
	case reflect.Slice, reflect.Array:
		n := v.Len()
		for i := 0; i < n; i++ {
			child := path
			if n > 1 {
				child = fmt.Sprintf("%s[%d]", path, i+1)
			}
			flatten(v.Index(i), child, lines)
		}
	case reflect.Bool:
		*lines = append(*lines, path+": "+strconv.FormatBool(v.Bool()))
	case reflect.String:
		if v.String() != "" {
			*lines = append(*lines, path+": "+v.String())
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if v.Int() != 0 {
			*lines = append(*lines, path+": "+strconv.FormatInt(v.Int(), 10))
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if v.Uint() != 0 {
			*lines = append(*lines, path+": "+strconv.FormatUint(v.Uint(), 10))
		}
	case reflect.Float32, reflect.Float64:
		if v.Float() != 0 {
			*lines = append(*lines, path+": "+number(v.Float()))
		}
	}
}

// hasValue reports a non-empty string, a non-zero number, or a non-empty
// slice anywhere in v. A struct of false booleans is an absent optional
// element, so it is not shown.
func hasValue(v reflect.Value) bool {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return false
		}
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.Struct:
		t := v.Type()
		for i := 0; i < t.NumField(); i++ {
			if t.Field(i).IsExported() && !t.Field(i).Anonymous && hasValue(v.Field(i)) {
				return true
			}
		}
		return false
	case reflect.Slice, reflect.Array:
		return v.Len() > 0
	case reflect.String:
		return v.String() != ""
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int() != 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return v.Uint() != 0
	case reflect.Float32, reflect.Float64:
		return v.Float() != 0
	case reflect.Bool:
		return v.Bool()
	}
	return false
}
