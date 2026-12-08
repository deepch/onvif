package main

import (
	"bytes"
	"html/template"
	"net/http"

	"github.com/deepch/onvif"
)

// sectionView is one button in the camera tools row.
type sectionView struct {
	ID    string `json:"id"`
	Label string `json:"label"`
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
	Events   bool          `json:"events"`
	Profiles bool          `json:"profiles"`
	PTZ      bool          `json:"ptz"`
	Imaging  bool          `json:"imaging"`
	DeviceIO bool          `json:"deviceIO"`
	Sections []sectionView `json:"sections"`

	eventsXAddr string
}

// buildPlan matches the namespaces exactly as the camera sent them.
// Device and Debug are always present: Connect reached the device
// service, and Debug only reads this program's own log.
func buildPlan(services []onvif.Service) planView {
	has := func(ns string) bool { return xaddrOf(services, ns) != "" }
	p := planView{
		Video:       has(onvif.NamespaceMedia) || has(onvif.NamespaceMedia2),
		PTZ:         has(namespacePTZ),
		Imaging:     has(namespaceImaging),
		DeviceIO:    has(namespaceDeviceIO),
		eventsXAddr: xaddrOf(services, namespaceEvents),
	}
	p.Events = p.eventsXAddr != ""
	p.Profiles = p.Video
	if p.Profiles {
		p.Sections = append(p.Sections, sectionView{"profiles", "Profiles"})
	}
	if p.PTZ {
		p.Sections = append(p.Sections, sectionView{"ptz", "PTZ"})
	}
	if p.Imaging {
		p.Sections = append(p.Sections, sectionView{"imaging", "Imaging"})
	}
	if p.DeviceIO {
		p.Sections = append(p.Sections, sectionView{"deviceio", "Device I/O"})
	}
	p.Sections = append(p.Sections, sectionView{"device", "Device"}, sectionView{"debug", "Debug"})
	return p
}

var workspaceTemplate = template.Must(template.ParseFS(pageFS, "workspace.html"))

func renderWorkspace(p planView) ([]byte, error) {
	var b bytes.Buffer
	if err := workspaceTemplate.ExecuteTemplate(&b, "workspace", p); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// handleWorkspace renders the event pane and the camera tools for the
// connected camera. Without a camera it renders nothing.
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
