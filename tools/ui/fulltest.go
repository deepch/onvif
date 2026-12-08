package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/deepch/onvif"
	"github.com/deepch/onvif/svc/deviceio"
	"github.com/deepch/onvif/svc/media"
	"github.com/deepch/onvif/svc/media2"
	"github.com/deepch/onvif/svc/ptz"
)

// namespaceDevice is reachable through the Open endpoint even when
// GetServices did not list it.
const namespaceDevice = "http://www.onvif.org/ver10/device/wsdl"

// reportName is the file the last full test report is written to. It is
// replaced on every run.
const reportName = "onvif-camera-report.txt"

// Token kinds a Get request can need. The walk fills them only from
// answers it already received in the same run.
const (
	needProfile     = "profile token"
	needVideoSource = "video source token"
	needPTZNode     = "PTZ node token"
)

// fullOp is one read-only operation of the full test. fullops.go is
// generated from the svc packages.
type fullOp struct {
	service   string
	namespace string
	name      string
	need      string
	skip      string
	call      func(ctx context.Context, s *onvif.Session, tok string) (any, error)
}

// writePrefixes are operation name prefixes the full test never calls.
var writePrefixes = []string{
	"Set", "Create", "Delete", "Remove", "Add", "Start", "Stop", "Send",
	"Pull", "Seek", "Goto", "Move", "Upgrade", "Restore", "Unsubscribe",
}

// stateChanging names operations that change the device even though
// their name does not say so. GetMessages takes messages off a pull point.
var stateChanging = map[string]bool{
	"SystemReboot":            true,
	"SetSystemFactoryDefault": true,
	"GetMessages":             true,
}

// readOnly reports whether the full test may call the operation.
func readOnly(name string) bool {
	if stateChanging[name] {
		return false
	}
	for _, p := range writePrefixes {
		if strings.HasPrefix(name, p) {
			return false
		}
	}
	return strings.HasPrefix(name, "Get")
}

var errFullBusy = errors.New("a full test is already running")

// fullState is the progress of the running full test and the last report.
type fullState struct {
	mu      sync.Mutex
	running bool
	done    int
	planned int
	report  string
	ok      int
	faults  int
	skipped int
	// faultLines are the fault lines of the last report, in report order.
	faultLines []string
}

type fullView struct {
	Running    bool     `json:"running"`
	Done       int      `json:"done"`
	Planned    int      `json:"planned"`
	OK         int      `json:"ok"`
	Faults     int      `json:"faults"`
	Skipped    int      `json:"skipped"`
	FaultLines []string `json:"faultLines"`
	Report     string   `json:"report"`
	Path       string   `json:"path,omitempty"`
	Error      string   `json:"error,omitempty"`
}

func (f *fullState) view() fullView {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fullView{
		Running:    f.running,
		Done:       f.done,
		Planned:    f.planned,
		OK:         f.ok,
		Faults:     f.faults,
		Skipped:    f.skipped,
		FaultLines: append([]string{}, f.faultLines...),
		Report:     f.report,
	}
}

// defaultReportPath is /tmp/onvif-camera-report.txt. Windows has no /tmp,
// so the cross-build uses its temp directory.
func defaultReportPath() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(os.TempDir(), reportName)
	}
	return "/tmp/" + reportName
}

func (a *app) fullReportPath() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.reportPath == "" {
		return defaultReportPath()
	}
	return a.reportPath
}

// fullResult is one line of the report.
type fullResult struct {
	op       fullOp
	duration time.Duration
	status   string // "OK", "FAULT", or "SKIP"
	text     string
}

// handleFullTest walks every read-only Get of every bound service. One
// failed call does not stop the walk. Cancelling the request stops it.
func (a *app) handleFullTest(w http.ResponseWriter, r *http.Request) {
	// The server notices a closed request only after the body is read,
	// so read it before the walk.
	_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, maxRequestBody))
	_ = r.Body.Close()
	session := a.currentSession()
	if session == nil {
		a.write(w, http.StatusConflict, &response{Error: errNotConnected.Error()}, "")
		return
	}
	endpoint := a.currentEndpoint()
	password := a.currentPassword()

	bound := map[string]bool{}
	for _, s := range session.Services() {
		bound[strings.ToLower(s.Namespace)] = true
	}
	plan := planFull(fullOps, bound)

	a.full.mu.Lock()
	if a.full.running {
		a.full.mu.Unlock()
		a.write(w, http.StatusConflict, &response{Error: errFullBusy.Error()}, "")
		return
	}
	a.full.running = true
	a.full.done = 0
	a.full.planned = len(plan)
	a.full.mu.Unlock()

	started := time.Now()
	results := a.walkFull(r.Context(), session, plan, password)
	cancelled := r.Context().Err() != nil
	text, counts, faultLines := buildReport(reportHost(endpoint), started, len(plan), results, cancelled, password)

	path := a.fullReportPath()
	writeErr := writeReport(path, text)

	a.full.mu.Lock()
	a.full.running = false
	a.full.report = text
	a.full.ok, a.full.faults, a.full.skipped = counts[0], counts[1], counts[2]
	a.full.faultLines = faultLines
	a.full.mu.Unlock()

	view := a.full.view()
	view.Path = path
	if writeErr != nil {
		view.Error = "report was not written: " + scrub(writeErr.Error(), password, "")
	}
	writeFullJSON(w, view)
}

func (a *app) handleFullStatus(w http.ResponseWriter, r *http.Request) {
	view := a.full.view()
	view.Report = ""
	view.Path = a.fullReportPath()
	writeFullJSON(w, view)
}

// handleReport returns the last report as plain text.
func (a *app) handleReport(w http.ResponseWriter, r *http.Request) {
	view := a.full.view()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if view.Report == "" {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("No full test has run yet.\n"))
		return
	}
	_, _ = w.Write([]byte(view.Report))
}

func writeFullJSON(w http.ResponseWriter, v fullView) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// planFull keeps the read-only operations of bound services. Calls that
// need no token come first, so the token calls can use their answers.
// The device service is always reachable through the Open endpoint.
// bound holds lower-case namespaces: GetServices says deviceIO where the
// deviceio actions say deviceio.
func planFull(ops []fullOp, bound map[string]bool) []fullOp {
	var first, later []fullOp
	for _, op := range ops {
		if !readOnly(op.name) {
			continue
		}
		if !bound[strings.ToLower(op.namespace)] && op.namespace != namespaceDevice {
			continue
		}
		if op.need == "" {
			first = append(first, op)
		} else {
			later = append(later, op)
		}
	}
	return append(first, later...)
}

// fullTokens are the tokens seen so far in one walk, first seen first.
type fullTokens struct {
	profile     map[string][]string // by namespace
	videoSource []string
	ptzNode     []string
}

func (t *fullTokens) addProfile(ns, tok string) {
	if tok == "" {
		return
	}
	if t.profile == nil {
		t.profile = map[string][]string{}
	}
	t.profile[ns] = append(t.profile[ns], tok)
}

func addToken(list *[]string, tok string) {
	if tok != "" {
		*list = append(*list, tok)
	}
}

// harvest keeps the tokens an answer carries.
func (t *fullTokens) harvest(resp any) {
	switch v := resp.(type) {
	case *media.GetProfilesResponse:
		for _, p := range v.Profiles {
			t.addProfile(onvif.NamespaceMedia, string(p.Token))
			addToken(&t.videoSource, string(val(p.VideoSourceConfiguration).SourceToken))
			addToken(&t.ptzNode, string(val(p.PTZConfiguration).NodeToken))
		}
	case *media2.GetProfilesResponse:
		for _, p := range v.Profiles {
			t.addProfile(onvif.NamespaceMedia2, string(p.Token))
			addToken(&t.videoSource, string(val(val(p.Configurations).VideoSource).SourceToken))
			addToken(&t.ptzNode, string(val(val(p.Configurations).PTZ).NodeToken))
		}
	case *media.GetVideoSourcesResponse:
		for _, s := range v.VideoSources {
			addToken(&t.videoSource, string(s.Token))
		}
	case *deviceio.GetVideoSourcesResponse:
		for _, s := range v.Token {
			addToken(&t.videoSource, string(s))
		}
	case *ptz.GetNodesResponse:
		for _, n := range v.PTZNode {
			addToken(&t.ptzNode, string(n.Token))
		}
	}
}

// token returns the first token of kind seen in this walk. A profile
// token prefers the profiles of the operation's own media service.
func (t *fullTokens) token(kind, namespace string) string {
	switch kind {
	case needProfile:
		if list := t.profile[namespace]; len(list) > 0 {
			return list[0]
		}
		for _, ns := range []string{onvif.NamespaceMedia2, onvif.NamespaceMedia} {
			if list := t.profile[ns]; len(list) > 0 {
				return list[0]
			}
		}
	case needVideoSource:
		if len(t.videoSource) > 0 {
			return t.videoSource[0]
		}
	case needPTZNode:
		if len(t.ptzNode) > 0 {
			return t.ptzNode[0]
		}
	}
	return ""
}

func (a *app) walkFull(ctx context.Context, session *onvif.Session, plan []fullOp, password string) []fullResult {
	var tokens fullTokens
	results := make([]fullResult, 0, len(plan))
	for _, op := range plan {
		if ctx.Err() != nil {
			break
		}
		res := fullResult{op: op}
		tok := ""
		switch {
		case op.skip != "":
			res.status, res.text = "SKIP", op.skip
		case op.need != "":
			tok = tokens.token(op.need, op.namespace)
			if tok == "" {
				res.status, res.text = "SKIP", "no "+op.need+" was returned earlier in this run"
			}
		}
		if res.status == "" {
			resp, d, err := a.fullCall(ctx, session, op, tok)
			res.duration = d
			if err != nil {
				if ctx.Err() != nil {
					break
				}
				res.status, res.text = "FAULT", errText(err)
			} else {
				res.status, res.text = "OK", "OK"
				tokens.harvest(resp)
			}
		}
		res.text = reportText(res.text, password, a.currentPassword())
		results = append(results, res)
		a.full.mu.Lock()
		a.full.done++
		a.full.mu.Unlock()
	}
	return results
}

// fullCall sends one Get through the session with endpoint "". A panic
// in a decoder is a recorded fault, not a crash.
func (a *app) fullCall(ctx context.Context, session *onvif.Session, op fullOp, tok string) (resp any, d time.Duration, err error) {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	start := time.Now()
	defer func() {
		d = time.Since(start)
		if p := recover(); p != nil {
			resp, err = nil, fmt.Errorf("panic: %v", p)
		}
	}()
	resp, err = op.call(cctx, session, tok)
	return resp, 0, err
}

// reportText keeps one report line on one line and removes passwords,
// PasswordText values, and RTSP userinfo.
func reportText(s string, secrets ...string) string {
	var keep []string
	for _, secret := range secrets {
		if secret != "" {
			keep = append(keep, secret)
		}
	}
	s = redactXML(s, keep)
	return strings.Join(strings.Fields(s), " ")
}

func reportHost(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return "unknown"
	}
	return u.Host
}

// buildReport returns the report text, the OK, fault, and skip counts,
// and the fault lines. Faults come first, then skips, then OKs.
func buildReport(host string, started time.Time, planned int, results []fullResult, cancelled bool, password string) (string, [3]int, []string) {
	var faults, skips, oks []string
	for _, r := range results {
		dur := "-"
		if r.status != "SKIP" {
			dur = shortDuration(r.duration)
		}
		var line string
		switch r.status {
		case "OK":
			line = fmt.Sprintf("%s  %s  %s  OK", r.op.name, r.op.service, dur)
			oks = append(oks, line)
		case "FAULT":
			line = fmt.Sprintf("%s  %s  %s  FAULT: %s", r.op.name, r.op.service, dur, r.text)
			faults = append(faults, line)
		default:
			line = fmt.Sprintf("%s  %s  %s  SKIPPED: %s", r.op.name, r.op.service, dur, r.text)
			skips = append(skips, line)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "ONVIF full test report\n")
	fmt.Fprintf(&b, "Camera: %s\n", host)
	fmt.Fprintf(&b, "Time: %s\n", started.UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "OK: %d  Fault: %d  Skipped: %d  Planned: %d\n", len(oks), len(faults), len(skips), planned)
	if cancelled {
		fmt.Fprintf(&b, "Cancelled after %d of %d operations.\n", len(results), planned)
	}
	b.WriteString("Read-only Get operations only. Nothing was set, created, deleted, moved, or rebooted. RTSP was not dialed.\n")
	section := func(title string, lines []string) {
		fmt.Fprintf(&b, "\n%s (%d)\n", title, len(lines))
		for _, l := range lines {
			b.WriteString(l)
			b.WriteByte('\n')
		}
	}
	section("Faults", faults)
	section("Skipped", skips)
	section("OK", oks)
	text := redactLines(b.String(), password)
	return text, [3]int{len(oks), len(faults), len(skips)}, faults
}

func redactLines(s, password string) string {
	var keep []string
	if password != "" {
		keep = []string{password}
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = redactXML(l, keep)
	}
	return strings.Join(lines, "\n")
}

// writeReport replaces path with text. It writes a temporary file in the
// same directory and renames it, so a reader never sees half a report.
func writeReport(path, text string) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".onvif-report-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.WriteString(text); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}
