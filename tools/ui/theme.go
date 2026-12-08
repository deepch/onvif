package main

import (
	"bytes"
	"net/http"
)

// The page theme is one of three choices. System follows the OS (and
// browser) appearance; Light and Dark are fixed. The choice is kept in the
// saved file on this machine; a missing choice is System.
const (
	themeSystem = "system"
	themeLight  = "light"
	themeDark   = "dark"
)

// themePlaceholder is the attribute page.html ships with. The index handler
// replaces it with the saved choice so the page is drawn in the right theme
// from the first paint.
var themePlaceholder = []byte(`data-theme-choice="system"`)

// normTheme maps a stored or requested value to a known choice.
func normTheme(v string) (string, bool) {
	switch v {
	case themeSystem, "":
		return themeSystem, true
	case themeLight, themeDark:
		return v, true
	}
	return themeSystem, false
}

// themeChoice returns the saved theme choice.
func (a *app) themeChoice() string {
	a.savedMu.Lock()
	s := a.loadSaved()
	a.savedMu.Unlock()
	t, _ := normTheme(s.Theme)
	return t
}

// withTheme writes the choice into the page's <html> element.
func withTheme(page []byte, choice string) []byte {
	if choice == themeSystem {
		return page
	}
	return bytes.Replace(page, themePlaceholder, []byte(`data-theme-choice="`+choice+`"`), 1)
}

type themeRequest struct {
	Theme string `json:"theme"`
}

// handleTheme saves the theme choice. Only the page itself may change it.
func (a *app) handleTheme(w http.ResponseWriter, r *http.Request) {
	if !savedReadAllowed(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var req themeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, &response{Error: "invalid JSON"})
		return
	}
	choice, ok := normTheme(req.Theme)
	if !ok {
		writeJSON(w, http.StatusBadRequest, &response{Error: "theme must be system, light or dark"})
		return
	}
	stored := choice
	if stored == themeSystem {
		stored = ""
	}
	if err := a.updateSaved(func(s *savedFile) { s.Theme = stored }); err != nil {
		writeJSON(w, http.StatusInternalServerError, &response{Error: "could not save the theme"})
		return
	}
	writeJSON(w, http.StatusOK, &response{})
}
