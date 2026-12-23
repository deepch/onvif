package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/deepch/onvif"
	"github.com/deepch/onvif/svc/device"
	"github.com/deepch/vdk/format/rtsp"
)

//go:embed page.html app.css workspace.html
var pageFS embed.FS

const (
	logLimit       = 50
	callTimeout    = 30 * time.Second
	maxRequestBody = 1 << 20
)

var (
	errNotConnected = errors.New("not connected")
	errBusy         = errors.New("a viewer is already playing")
	errNoStream     = errors.New("no stream URI")
	errEmptyURI     = errors.New("the camera returned an empty stream URI for this profile")
	errNoProfiles   = errors.New("the camera returned no profiles, so there is nothing to play")
)

type opener func(onvif.Config) (*onvif.Session, error)

// openSession opens a library session with its default options.
func openSession(cfg onvif.Config) (*onvif.Session, error) {
	base, err := url.Parse(cfg.Endpoint)
	if err != nil {
		return nil, errors.New("invalid endpoint")
	}
	return onvif.Open(cfg, onvif.WithHTTPClient(wire.client(cfg.TLS.InsecureSkipVerify)), onvif.WithDestinationPolicy(func(u *url.URL) bool {
		return u.User == nil && strings.EqualFold(base.Hostname(), u.Hostname()) && (base.Scheme != "https" || u.Scheme == "https")
	}))
}

type dialFunc func(url string, timeout time.Duration) (*rtsp.Client, error)

// app is one local developer session. A new connect replaces it and stops
// any stream that is playing.
type app struct {
	batch      cameraBatch
	connectMu  sync.Mutex
	generation uint64
	mu         sync.Mutex
	opMu       sync.Mutex
	session    *onvif.Session
	username   string
	password   string
	insecure   bool
	endpoint   string
	stream     string
	viewer     *viewer
	log        []logEntry
	// profiles is the last list Connect or a refresh returned. PTZ moves
	// read it, so a move never sends GetProfiles.
	profiles []onvif.Profile
	// details holds the configuration tokens of each profile, keyed by
	// service and token. Utilities fill it once with GetProfiles.
	details map[string]profileDetail
	// full is the progress of the full test and its last report.
	full fullState
	// reportPath overrides where the report is written. Tests set it.
	reportPath string
	// savedPath is the file that keeps the last search results and the
	// last accepted login between launches. Empty saves nothing; main sets
	// it, tests leave it empty or point it at a temp dir.
	savedPath string
	savedMu   sync.Mutex

	// events is the live event subscription of the connected camera.
	events *eventHub
	// quit is closed when the program exits, so event streams end.
	quit      chan struct{}
	closeOnce sync.Once

	open     opener
	dial     dialFunc
	listen   listenFunc
	prefixes prefixFunc
}

type logEntry struct {
	Time      string `json:"time"`
	Operation string `json:"operation"`
	Duration  string `json:"duration"`
	Error     string `json:"error,omitempty"`
	// Result is a short summary of what a read returned.
	Result string `json:"result,omitempty"`
	// Unauthorized is true when the camera refused the username or
	// password on this call, over ONVIF or RTSP.
	Unauthorized bool `json:"unauthorized,omitempty"`
}

type serviceView struct {
	Namespace string `json:"namespace"`
	XAddr     string `json:"xaddr"`
}

type profileView struct {
	Token   string `json:"token"`
	Name    string `json:"name"`
	Service string `json:"service"`
}

// streamView never carries userinfo. URI, Host, and Path come from
// displayStream. The raw device URI stays in app.stream for the dialer.
type streamView struct {
	URI                 string `json:"uri"`
	Host                string `json:"host,omitempty"`
	Path                string `json:"path,omitempty"`
	Service             string `json:"service,omitempty"`
	InvalidAfterConnect bool   `json:"invalidAfterConnect"`
	InvalidAfterReboot  bool   `json:"invalidAfterReboot"`
	Timeout             string `json:"timeout,omitempty"`
}

type cameraView struct {
	Name     string `json:"name"`
	Address  string `json:"address"`
	Endpoint string `json:"endpoint,omitempty"`
	XAddr    string `json:"xaddr,omitempty"`
	named    bool   `json:"-"`
}

type response struct {
	Endpoint          string          `json:"endpoint,omitempty"`
	Cameras           []cameraView    `json:"cameras,omitempty"`
	Model             string          `json:"model,omitempty"`
	Firmware          string          `json:"firmware,omitempty"`
	ProfileCount      *int            `json:"profileCount,omitempty"`
	Services          []serviceView   `json:"services,omitempty"`
	Profiles          []profileView   `json:"profiles,omitempty"`
	SystemDateAndTime json.RawMessage `json:"systemDateAndTime,omitempty"`
	DeviceInformation json.RawMessage `json:"deviceInformation,omitempty"`
	Capabilities      json.RawMessage `json:"capabilities,omitempty"`
	Stream            *streamView     `json:"stream,omitempty"`
	Autoplay          *autoplayView   `json:"autoplay,omitempty"`
	// Plan lists what the page shows for this camera, from Services().
	Plan *planView `json:"plan,omitempty"`
	Tool *toolView `json:"tool,omitempty"`
	// Debug is the raw SOAP log, newest first. Only /api/debug fills it.
	Debug []wireEntry `json:"debug,omitempty"`
	// Created is the token CreateProfile returned.
	Created string     `json:"created,omitempty"`
	Log     []logEntry `json:"log"`
	Error   string     `json:"error,omitempty"`
	// Step names the call that failed, so the page can say which step broke.
	Step string `json:"step,omitempty"`
	// Unauthorized is true when the camera refused the credentials.
	Unauthorized bool `json:"unauthorized,omitempty"`
}

// autoplayView says what Connect did about playback. Token and Service
// name the first profile. Empty is set when the list had no profiles.
// Error and Step are set when the first profile could not give a stream
// URI. No other profile is tried.
type autoplayView struct {
	Token   string `json:"token,omitempty"`
	Service string `json:"service,omitempty"`
	Name    string `json:"name,omitempty"`
	Empty   bool   `json:"empty,omitempty"`
	Error   string `json:"error,omitempty"`
	Step    string `json:"step,omitempty"`
	// Unauthorized is true when the camera refused the stream request.
	Unauthorized bool `json:"unauthorized,omitempty"`
}

type connectRequest struct {
	Address  string `json:"address"`
	Username string `json:"username"`
	Password string `json:"password"`
	Insecure bool   `json:"insecure"`
}

type streamRequest struct {
	Token   string `json:"token"`
	Service string `json:"service"`
}

func newApp() *app {

	return &app{
		events: newEventHub(),
		quit:   make(chan struct{}),
		open:   openSession,
		dial:   rtsp.DialTimeout,
	}
}

func (a *app) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", a.handleIndex)
	mux.HandleFunc("GET /app.css", a.handleCSS)
	mux.HandleFunc("POST /api/discover", a.handleDiscover)
	mux.HandleFunc("POST /api/connect", a.handleConnect)
	mux.HandleFunc("POST /api/profiles", a.handleProfiles)
	mux.HandleFunc("POST /api/stream", a.handleStream)
	mux.HandleFunc("GET /api/mse", a.handleMSE)
	mux.HandleFunc("GET /api/track", a.handleTrack)
	mux.HandleFunc("POST /api/stop", a.handleStop)
	mux.HandleFunc("GET /api/state", a.handleState)
	mux.HandleFunc("POST /api/inspect", a.handleInspect)
	mux.HandleFunc("POST /api/batch", a.handleBatch)
	mux.HandleFunc("GET /api/saved", a.handleSaved)
	mux.HandleFunc("POST /api/theme", a.handleTheme)
	mux.HandleFunc("GET /api/workspace", a.handleWorkspace)
	mux.HandleFunc("GET /api/poster", a.handlePoster)
	mux.HandleFunc("GET /api/events", a.handleEvents)
	mux.HandleFunc("POST /api/tool", a.handleTool)
	mux.HandleFunc("POST /api/ptz", a.handlePTZ)
	mux.HandleFunc("POST /api/ptz/presets", a.handlePresets)
	mux.HandleFunc("POST /api/ptz/goto", a.handleGotoPreset)
	mux.HandleFunc("POST /api/encoder", a.handleEncoder)
	mux.HandleFunc("POST /api/profile/create", a.handleCreateProfile)
	mux.HandleFunc("POST /api/profile/delete", a.handleDeleteProfile)
	mux.HandleFunc("POST /api/fulltest", a.handleFullTest)
	mux.HandleFunc("GET /api/fulltest", a.handleFullStatus)
	mux.HandleFunc("GET /api/report", a.handleReport)
	mux.HandleFunc("GET /api/debug", a.handleDebug)
	mux.HandleFunc("POST /api/debug/clear", a.handleDebugClear)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") && (!savedReadAllowed(r) || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+r.Host)) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (a *app) handleIndex(w http.ResponseWriter, r *http.Request) {
	page, err := pageFS.ReadFile("page.html")
	if err != nil {
		http.Error(w, "page is missing", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(withTheme(page, a.themeChoice()))
}

func (a *app) handleCSS(w http.ResponseWriter, r *http.Request) {
	css, err := pageFS.ReadFile("app.css")
	if err != nil {
		http.Error(w, "style is missing", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(css)
}

func (a *app) handleConnect(w http.ResponseWriter, r *http.Request) {
	var req connectRequest
	if err := decodeJSON(w, r, &req); err != nil {
		a.write(w, http.StatusBadRequest, &response{Error: "invalid JSON"}, "")
		return
	}
	endpoint, err := deviceEndpoint(req.Address)
	if err != nil {
		a.write(w, http.StatusBadRequest, &response{Error: err.Error(), Step: "Address"}, req.Password)
		return
	}

	a.connectMu.Lock()
	defer a.connectMu.Unlock()

	ctx, cancel := context.WithTimeout(r.Context(), callTimeout)
	defer cancel()

	cfg := onvif.Config{
		Endpoint: endpoint,
		Username: req.Username,
		Password: req.Password,
		TLS:      onvif.TLSConfig{InsecureSkipVerify: req.Insecure},
	}
	// The tap redacts this password from the Debug log, and uses the
	// TLS choice for https calls.
	wire.addSecret(req.Password)

	a.opMu.Lock()
	openStart := time.Now()
	session, err := a.opener()(cfg)
	if err != nil {
		a.opMu.Unlock()
		a.record("Open", openStart, err, req.Password)
		a.write(w, http.StatusBadRequest, &response{Error: err.Error(), Step: "Open"}, req.Password)
		return
	}
	connectStart := time.Now()
	err = session.Connect(ctx)
	a.record("Connect", connectStart, err, req.Password)
	a.opMu.Unlock()
	if err != nil {
		session.Close()
		a.write(w, http.StatusBadGateway, &response{
			Error:        err.Error(),
			Step:         "Connect",
			Unauthorized: errors.Is(err, onvif.ErrNotAuthorized),
		}, req.Password)
		return
	}

	a.stopEvents(false)
	a.mu.Lock()
	previous := a.session
	a.generation++
	a.session = session
	a.username = req.Username
	a.password = req.Password
	a.insecure = req.Insecure
	a.endpoint = endpoint
	a.stream = ""
	a.profiles = nil
	a.details = nil
	playing := a.viewer
	a.viewer = nil
	a.mu.Unlock()
	if previous != nil && previous != session {
		previous.Close()
	}
	if playing != nil {
		playing.Close()
	}

	body := &response{Endpoint: endpoint}
	services := session.Services()
	body.Services = serviceViews(services)
	plan := buildPlan(services)
	body.Plan = &plan
	// The subscription is created on its own goroutine, so Connect does
	// not wait for the camera's event service. Without the event
	// namespace no event function is called.
	a.startEvents(session, plan.eventsXAddr)
	// Without media or media2 there is no profile to list or play.
	if plan.Video {
		if profiles, profilesErr := a.loadProfiles(ctx, session, "Profiles", req.Password); profilesErr == nil {
			body.Profiles = profiles
			n := len(profiles)
			body.ProfileCount = &n
			// Autoplay asks for the first profile's stream URI. The page
			// starts the viewer when the response carries a stream.
			body.Autoplay, body.Stream = a.autoplay(ctx, session, req.Password)
		} else if errors.Is(profilesErr, onvif.ErrNotAuthorized) {
			// Connect can pass anonymously and Profiles can still refuse.
			body.Unauthorized = true
			body.Step = "Profiles"
		}
	}
	dev, _ := a.via(session, namespaceDevice)
	body.SystemDateAndTime = a.deviceJSON(ctx, session, "GetSystemDateAndTime", req.Password, func() (any, error) {
		return device.GetSystemDateAndTime(ctx, dev, device.GetSystemDateAndTimeRequest{})
	})
	if info := a.deviceInformation(ctx, dev, req.Password); info != nil {
		body.Model = info.Model
		body.Firmware = info.FirmwareVersion
		body.DeviceInformation = rawJSON(info)
	}
	body.Capabilities = a.deviceJSON(ctx, session, "GetCapabilities", req.Password, func() (any, error) {
		return device.GetCapabilities(ctx, dev, device.GetCapabilitiesRequest{})
	})
	if !body.Unauthorized && (body.ProfileCount != nil || !plan.Video) {
		// The camera accepted this login past Connect, so it is kept for
		// the next launch. A failed profile read saves nothing.
		if err := a.updateSaved(func(s *savedFile) {
			s.Username = req.Username
			s.Password = req.Password
			s.Endpoint = endpoint
		}); err != nil {
			a.record("Save login", time.Now(), err, req.Password)
		}
	}
	a.write(w, http.StatusOK, body, req.Password)
}

func (a *app) handleProfiles(w http.ResponseWriter, r *http.Request) {
	session := a.currentSession()
	if session == nil {
		a.write(w, http.StatusConflict, &response{Error: errNotConnected.Error()}, "")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), callTimeout)
	defer cancel()
	password := a.currentPassword()
	profiles, err := a.loadProfiles(ctx, session, "RefreshProfiles", password)
	if err != nil {
		a.write(w, http.StatusBadGateway, &response{
			Error:        err.Error(),
			Step:         "RefreshProfiles",
			Unauthorized: errors.Is(err, onvif.ErrNotAuthorized),
		}, password)
		return
	}
	a.write(w, http.StatusOK, &response{
		Endpoint: a.currentEndpoint(),
		Profiles: profiles,
	}, password)
}

func (a *app) handleStream(w http.ResponseWriter, r *http.Request) {
	var req streamRequest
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

	var chosen onvif.Profile
	var found bool
	err := a.call("Profiles", a.currentPassword(), func() error {
		list, listErr := session.Profiles(ctx)
		if listErr != nil {
			return listErr
		}
		chosen, found = findProfile(list.Profiles, req.Token, req.Service)
		return nil
	})
	if err != nil {
		a.write(w, http.StatusBadGateway, &response{
			Error:        err.Error(),
			Step:         "Profiles",
			Unauthorized: errors.Is(err, onvif.ErrNotAuthorized),
		}, a.currentPassword())
		return
	}
	if !found {
		a.write(w, http.StatusBadRequest, &response{Error: "profile was not found", Step: "Profiles"}, "")
		return
	}

	view, err := a.streamFor(ctx, session, chosen, a.currentPassword())
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, errEmptyURI) {
			status = http.StatusConflict
		}
		a.write(w, status, &response{
			Error:        err.Error(),
			Step:         "Stream",
			Unauthorized: errors.Is(err, onvif.ErrNotAuthorized),
		}, a.currentPassword())
		return
	}
	a.write(w, http.StatusOK, &response{
		Endpoint: a.currentEndpoint(),
		Stream:   view,
	}, a.currentPassword())
}

// streamFor asks for the stream URI of profile and keeps it for the
// viewer. An empty URI is an error and the kept URI is cleared, so the
// viewer cannot play the previous profile by mistake.
func (a *app) streamFor(ctx context.Context, session *onvif.Session, profile onvif.Profile, password string) (*streamView, error) {
	var stream onvif.Stream
	err := a.call("Stream", password, func() error {
		got, streamErr := session.Stream(ctx, profile)
		if streamErr != nil {
			return streamErr
		}
		if strings.TrimSpace(got.Uri) == "" {
			return errEmptyURI
		}
		stream = got
		return nil
	})
	// Keep the device URI. Credentials are added later, and only on the dialer URL.
	shown := strings.TrimSpace(stream.Uri)
	a.mu.Lock()
	if a.session == session {
		a.stream = shown
	}
	a.mu.Unlock()
	if err != nil {
		return nil, err
	}
	uri, host, path := displayStream(shown)
	return &streamView{
		URI:                 uri,
		Host:                host,
		Path:                path,
		Service:             stream.Service,
		InvalidAfterConnect: stream.InvalidAfterConnect,
		InvalidAfterReboot:  stream.InvalidAfterReboot,
		Timeout:             stream.Timeout,
	}, nil
}

// autoplay picks the first cached profile and asks for its stream URI.
// It never moves on to a later profile.
func (a *app) autoplay(ctx context.Context, session *onvif.Session, password string) (*autoplayView, *streamView) {
	a.mu.Lock()
	var first onvif.Profile
	n := len(a.profiles)
	if n > 0 {
		first = a.profiles[0]
	}
	a.mu.Unlock()
	if n == 0 {
		return &autoplayView{Empty: true, Error: errNoProfiles.Error(), Step: "Profiles"}, nil
	}
	view := &autoplayView{Token: first.Token, Service: first.Service, Name: first.Name}
	stream, err := a.streamFor(ctx, session, first, password)
	if err != nil {
		view.Error = scrub(err.Error(), password, a.currentPassword())
		view.Step = "Stream"
		view.Unauthorized = unauthorized(err)
		return view, nil
	}
	return view, stream
}

func (a *app) handleStop(w http.ResponseWriter, r *http.Request) {
	a.stopViewer()
	a.write(w, http.StatusOK, &response{Endpoint: a.currentEndpoint()}, "")
}

// handleDebug returns the raw SOAP exchanges, newest first. Passwords
// and RTSP userinfo were removed before the entries were stored.
func (a *app) handleDebug(w http.ResponseWriter, r *http.Request) {
	entries := wire.newest()
	if entries == nil {
		entries = []wireEntry{}
	}
	a.write(w, http.StatusOK, &response{Debug: entries}, "")
}

func (a *app) handleDebugClear(w http.ResponseWriter, r *http.Request) {
	wire.clear()
	a.write(w, http.StatusOK, &response{}, "")
}

func (a *app) handleState(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	body := &response{Endpoint: a.endpoint}
	if a.stream != "" {
		uri, host, path := displayStream(a.stream)
		body.Stream = &streamView{URI: uri, Host: host, Path: path}
	}
	a.mu.Unlock()
	a.write(w, http.StatusOK, body, a.currentPassword())
}

func (a *app) loadProfiles(ctx context.Context, session *onvif.Session, operation, password string) ([]profileView, error) {
	var list onvif.ProfileList
	err := a.call(operation, password, func() error {
		var callErr error
		if operation == "RefreshProfiles" {
			list, callErr = session.RefreshProfiles(ctx)
		} else {
			list, callErr = session.Profiles(ctx)
		}
		return callErr
	})
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	if a.session == session {
		a.profiles = append([]onvif.Profile(nil), list.Profiles...)
		a.details = nil
	}
	a.mu.Unlock()
	return profileList(list.Profiles), nil
}

func (a *app) deviceInformation(ctx context.Context, dev soapCaller, password string) *device.GetDeviceInformationResponse {
	var info *device.GetDeviceInformationResponse
	err := a.call("GetDeviceInformation", password, func() error {
		got, callErr := device.GetDeviceInformation(ctx, dev, device.GetDeviceInformationRequest{})
		if callErr != nil {
			return callErr
		}
		info = got
		return nil
	})
	if err != nil {
		return nil
	}
	return info
}

func (a *app) deviceJSON(ctx context.Context, session *onvif.Session, operation, password string, fn func() (any, error)) json.RawMessage {
	var value any
	err := a.call(operation, password, func() error {
		got, callErr := fn()
		if callErr != nil {
			return callErr
		}
		value = got
		return nil
	})
	if err != nil {
		return nil
	}
	return rawJSON(value)
}

func (a *app) call(operation, password string, fn func() error) error {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	start := time.Now()
	err := fn()
	a.record(operation, start, err, password)
	return err
}

// callResult is call for a read that has a short result for the log.
func (a *app) callResult(operation, password string, fn func() (string, error)) error {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	start := time.Now()
	result, err := fn()
	a.recordResult(operation, start, err, password, result)
	return err
}

// directResult is callResult without opMu, for a call that must not wait
// for a slower one, such as a PTZ move.
func (a *app) directResult(operation, password string, fn func() (string, error)) error {
	start := time.Now()
	result, err := fn()
	a.recordResult(operation, start, err, password, result)
	return err
}

func (a *app) record(operation string, start time.Time, err error, password string) {
	a.recordResult(operation, start, err, password, "")
}

func (a *app) recordResult(operation string, start time.Time, err error, password, result string) {
	entry := logEntry{
		Time:         start.UTC().Format(time.RFC3339Nano),
		Operation:    operation,
		Duration:     shortDuration(time.Since(start)),
		Error:        scrub(errText(err), password, a.currentPassword()),
		Unauthorized: unauthorized(err),
	}
	if err == nil {
		entry.Result = scrub(result, password, a.currentPassword())
	}
	a.mu.Lock()
	a.log = append(a.log, entry)
	if len(a.log) > logLimit {
		a.log = append([]logEntry(nil), a.log[len(a.log)-logLimit:]...)
	}
	a.mu.Unlock()
}

func (a *app) write(w http.ResponseWriter, status int, body *response, password string) {
	if body == nil {
		body = &response{}
	}
	body.Error = scrub(body.Error, password, a.currentPassword())
	body.Log = a.logCopy()
	writeJSON(w, status, body)
}

func (a *app) logCopy() []logEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.log) == 0 {
		return []logEntry{}
	}
	out := make([]logEntry, len(a.log))
	copy(out, a.log)
	return out
}

func (a *app) opener() opener {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.open == nil {
		return openSession
	}
	return a.open
}

func (a *app) dialer() dialFunc {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.dial == nil {
		return rtsp.DialTimeout
	}
	return a.dial
}

func (a *app) currentSession() *onvif.Session {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.session
}

func (a *app) currentEndpoint() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.endpoint
}

func (a *app) currentPassword() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.password
}

// close is called when the program exits. It stops the viewer, ends the
// event streams, and unsubscribes the pull point.
func (a *app) close() {
	a.closeOnce.Do(func() { close(a.quit) })
	a.connectMu.Lock()
	defer a.connectMu.Unlock()
	defer a.currentSession().Close()
	a.clearBatch()
	a.stopViewer()
	a.stopEvents(false)
}

func (a *app) stopViewer() {
	a.mu.Lock()
	v := a.viewer
	a.viewer = nil
	a.mu.Unlock()
	if v != nil {
		v.Close()
	}
}

func serviceViews(services []onvif.Service) []serviceView {
	out := make([]serviceView, 0, len(services))
	for _, svc := range services {
		out = append(out, serviceView{Namespace: svc.Namespace, XAddr: svc.XAddr})
	}
	return out
}

func profileList(profiles []onvif.Profile) []profileView {
	out := make([]profileView, 0, len(profiles))
	for _, profile := range profiles {
		out = append(out, profileView{
			Token:   profile.Token,
			Name:    profile.Name,
			Service: profile.Service,
		})
	}
	return out
}

func findProfile(profiles []onvif.Profile, token, service string) (onvif.Profile, bool) {
	token = strings.TrimSpace(token)
	service = strings.TrimSpace(service)
	var found onvif.Profile
	matches := 0
	for _, profile := range profiles {
		if profile.Token != token {
			continue
		}
		if service != "" && profile.Service != service {
			continue
		}
		found = profile
		matches++
	}
	if service == "" && matches != 1 {
		return onvif.Profile{}, false
	}
	if matches == 0 {
		return onvif.Profile{}, false
	}
	return found, true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dest any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dest); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("extra JSON")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, body *response) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(body)
}

func rawJSON(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		b, _ = json.Marshal(map[string]string{"error": err.Error()})
	}
	return b
}

// shortDuration keeps the call log readable: 1.234s, 87ms, 640µs.
func shortDuration(d time.Duration) string {
	if d >= time.Millisecond {
		return d.Round(time.Millisecond).String()
	}
	return d.Round(time.Microsecond).String()
}

// unauthorized reports an ONVIF NotAuthorized or HTTP 401, or an RTSP
// server that refused or asked for credentials.
func unauthorized(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, onvif.ErrNotAuthorized) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "StatusCode=401") ||
		strings.Contains(msg, "status 401") ||
		strings.Contains(msg, "rtsp: no username")
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func scrub(msg, extra, stored string) string {
	msg = uriPattern.ReplaceAllStringFunc(msg, safeURI)
	msg = redact(msg, extra)
	return redact(msg, stored)
}

func redact(msg, password string) string {
	if msg == "" || password == "" {
		return msg
	}
	return strings.ReplaceAll(msg, password, "REDACTED")
}
