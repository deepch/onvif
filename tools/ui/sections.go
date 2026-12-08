package main

import (
	"bytes"
	"html/template"
	"net/http"
	"strconv"
	"strings"

	"github.com/deepch/onvif"
)

// namespaceAnalytics is the analytics service namespace.
const namespaceAnalytics = "http://www.onvif.org/ver20/analytics/wsdl"

// Section kinds. The kind picks what a section shows. A service the
// page has no special view for is a "service" section: it lists the
// read-only Gets of that service.
const (
	kindDevice    = "device"
	kindMedia     = "media"
	kindEvents    = "events"
	kindPTZ       = "ptz"
	kindImaging   = "imaging"
	kindAnalytics = "analytics"
	kindDeviceIO  = "deviceio"
	kindService   = "service"
)

// sectionView is one entry in the section list. Every section is one
// service the camera returned in GetServices.
type sectionView struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	XAddr     string `json:"xaddr"`
}

// planView is what the page shows for the connected camera. It is built
// only from the namespaces the camera returned in GetServices. A section
// whose service is absent is not in the plan and is not rendered.
type planView struct {
	// Video is true when media or media2 is bound. The stage then plays
	// the first profile.
	Video bool `json:"video"`
	// Events is true when the event service is bound. The pane beside
	// the stage then shows the live subscription.
	Events    bool          `json:"events"`
	Profiles  bool          `json:"profiles"`
	PTZ       bool          `json:"ptz"`
	Imaging   bool          `json:"imaging"`
	DeviceIO  bool          `json:"deviceIO"`
	Analytics bool          `json:"analytics"`
	Sections  []sectionView `json:"sections"`

	eventsXAddr string
}

// knownSection is a service with its own view, in the order the list
// shows it.
type knownSection struct {
	namespace string
	id        string
	label     string
	kind      string
}

var knownSections = []knownSection{
	{namespaceDevice, "device", "Device", kindDevice},
	{onvif.NamespaceMedia2, "media2", "Media2", kindMedia},
	{onvif.NamespaceMedia, "media", "Media", kindMedia},
	{namespaceEvents, "events", "Events", kindEvents},
	{namespacePTZ, "ptz", "PTZ", kindPTZ},
	{namespaceImaging, "imaging", "Imaging", kindImaging},
	{namespaceAnalytics, "analytics", "Analytics", kindAnalytics},
	{namespaceDeviceIO, "deviceio", "Device I/O", kindDeviceIO},
}

// buildPlan matches the namespaces the camera sent, in any spelling
// onvif.SameNamespace accepts. Each returned service is one section. Media is left out when Media2 is
// present, because the page uses Media2 for the same profiles. The
// device section is always present: Connect reached the device service.
func buildPlan(services []onvif.Service) planView {
	has := func(ns string) bool { return xaddrOf(services, ns) != "" }
	p := planView{
		Video:       has(onvif.NamespaceMedia) || has(onvif.NamespaceMedia2),
		PTZ:         has(namespacePTZ),
		Imaging:     has(namespaceImaging),
		DeviceIO:    has(namespaceDeviceIO),
		Analytics:   has(namespaceAnalytics),
		eventsXAddr: xaddrOf(services, namespaceEvents),
	}
	p.Events = p.eventsXAddr != ""
	p.Profiles = p.Video
	media2 := has(onvif.NamespaceMedia2)

	used := map[string]bool{}
	for _, k := range knownSections {
		xaddr := xaddrOf(services, k.namespace)
		if k.namespace == namespaceDevice && xaddr == "" {
			xaddr = "(the address used to connect)"
		} else if xaddr == "" {
			continue
		}
		if k.namespace == onvif.NamespaceMedia && media2 {
			used[k.namespace] = true
			continue
		}
		used[k.namespace] = true
		p.Sections = append(p.Sections, sectionView{ID: k.id, Label: k.label, Kind: k.kind, Namespace: k.namespace, XAddr: xaddr})
	}
	ids := map[string]bool{}
	for _, s := range p.Sections {
		ids[s.ID] = true
	}
	isUsed := func(ns string) bool {
		for u := range used {
			if onvif.SameNamespace(u, ns) {
				return true
			}
		}
		return false
	}
	for _, svc := range services {
		if isUsed(svc.Namespace) || svc.XAddr == "" {
			continue
		}
		used[svc.Namespace] = true
		word := serviceWord(svc.Namespace)
		id := strings.ToLower(word)
		for n := 2; ids[id]; n++ {
			id = strings.ToLower(word) + "-" + strconv.Itoa(n)
		}
		ids[id] = true
		p.Sections = append(p.Sections, sectionView{ID: id, Label: word, Kind: kindService, Namespace: svc.Namespace, XAddr: svc.XAddr})
	}
	return p
}

// serviceWord is a short title for a namespace the page has no name for:
// http://www.onvif.org/ver10/recording/wsdl reads Recording.
func serviceWord(ns string) string {
	if !strings.Contains(ns, "/") {
		return "Service"
	}
	parts := strings.Split(strings.Trim(ns, "/"), "/")
	for i := len(parts) - 1; i >= 0; i-- {
		w := parts[i]
		if w == "" || strings.EqualFold(w, "wsdl") || strings.HasPrefix(w, "ver") || strings.Contains(w, ".") || strings.HasSuffix(w, ":") {
			continue
		}
		clean := strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, w)
		if clean == "" {
			continue
		}
		return strings.ToUpper(clean[:1]) + clean[1:]
	}
	return "Service"
}

var workspaceTemplate = template.Must(template.ParseFS(pageFS, "workspace.html"))

func renderWorkspace(p planView) ([]byte, error) {
	var b bytes.Buffer
	if err := workspaceTemplate.ExecuteTemplate(&b, "workspace", p); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// handleWorkspace renders the section list, the sections, and the event
// pane for the connected camera. Without a camera it renders nothing.
func (a *app) handleWorkspace(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	session := a.currentSession()
	if session == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	body, err := renderWorkspace(buildPlan(session.Services()))
	if err != nil {
		http.Error(w, "workspace failed", http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(body)
}
