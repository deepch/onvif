package soap

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

var (
	// ErrActionNotSupported matches a fault whose code or subcode is
	// ActionNotSupported, such as ter:ActionNotSupported, in SOAP 1.2 or
	// SOAP 1.1 form. Use errors.Is.
	ErrActionNotSupported = errors.New("onvif: action not supported")

	// ErrNotAuthorized matches a fault whose code or subcode is
	// NotAuthorized, a fault sent with HTTP 401, and a StatusError of 401.
	// Use errors.Is.
	ErrNotAuthorized = errors.New("onvif: not authorized")
)

// StatusError is an HTTP response whose status is 400 or higher
// and whose body is not a SOAP fault.
type StatusError struct {
	StatusCode int
}

func (e *StatusError) Error() string {
	if e == nil {
		return "soap: HTTP error"
	}
	return fmt.Sprintf("soap: HTTP %d", e.StatusCode)
}

// Is matches ErrNotAuthorized for HTTP 401.
func (e *StatusError) Is(target error) bool {
	return e != nil && target == ErrNotAuthorized && e.StatusCode == http.StatusUnauthorized
}

// FaultError is a SOAP fault, SOAP 1.2 or SOAP 1.1. Status is the HTTP
// status, which may be 200.
//
// Code is the SOAP 1.2 Code Value or the SOAP 1.1 faultcode, as written.
// Subcodes are the SOAP 1.2 Subcode values, outermost first. Reason is the
// first Reason Text or the faultstring. Detail is the inner XML of the
// Detail or detail element, or empty when the fault has none.
// PullMessagesFault puts MaxTimeout and MaxMessageLimit there.
//
// errors.Is matches ErrActionNotSupported and ErrNotAuthorized by the code
// and subcodes.
type FaultError struct {
	Status   int
	Code     string
	Subcodes []string
	Reason   string
	Detail   string
}

func (e *FaultError) Error() string {
	if e == nil {
		return "soap: fault"
	}
	var b strings.Builder
	b.WriteString("soap: fault")
	if e.Status != 0 {
		fmt.Fprintf(&b, " HTTP %d", e.Status)
	}
	if e.Code != "" {
		b.WriteByte(' ')
		b.WriteString(e.Code)
	}
	for _, sub := range e.Subcodes {
		b.WriteByte(' ')
		b.WriteString(sub)
	}
	if e.Reason != "" {
		b.WriteString(": ")
		b.WriteString(e.Reason)
	}
	return b.String()
}

// Is matches ErrActionNotSupported and ErrNotAuthorized.
func (e *FaultError) Is(target error) bool {
	if e == nil {
		return false
	}
	switch target {
	case ErrActionNotSupported:
		return e.Has("ActionNotSupported")
	case ErrNotAuthorized:
		return e.NotAuthorized()
	}
	return false
}

// Has reports whether the code or a subcode has the local name local.
// A SOAP 1.1 code such as Client.NotAuthorized matches on its last part.
func (e *FaultError) Has(local string) bool {
	if e == nil {
		return false
	}
	if codeMatches(e.Code, local) {
		return true
	}
	for _, sub := range e.Subcodes {
		if codeMatches(sub, local) {
			return true
		}
	}
	return false
}

// NotAuthorized reports the ONVIF NotAuthorized fault code, or a fault
// sent with HTTP 401.
func (e *FaultError) NotAuthorized() bool {
	if e == nil {
		return false
	}
	return e.Status == http.StatusUnauthorized || e.Has("NotAuthorized")
}

func codeMatches(qname, local string) bool {
	name := xmlLocal(qname)
	if name == local {
		return true
	}
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[i+1:] == local
	}
	return false
}

func xmlLocal(qname string) string {
	qname = strings.TrimSpace(qname)
	if i := strings.LastIndex(qname, ":"); i >= 0 {
		return qname[i+1:]
	}
	return qname
}

type faultSub struct {
	Value   string    `xml:"Value"`
	Subcode *faultSub `xml:"Subcode"`
}

// parseFault reads a SOAP 1.2 or SOAP 1.1 Fault element.
func parseFault(data []byte) (*FaultError, error) {
	var raw struct {
		Code struct {
			Value   string    `xml:"Value"`
			Subcode *faultSub `xml:"Subcode"`
		} `xml:"Code"`
		Reason struct {
			Text []string `xml:"Text"`
		} `xml:"Reason"`
		Detail struct {
			Inner []byte `xml:",innerxml"`
		} `xml:"Detail"`

		// SOAP 1.1.
		FaultCode   string `xml:"faultcode"`
		FaultString string `xml:"faultstring"`
		DetailLower struct {
			Inner []byte `xml:",innerxml"`
		} `xml:"detail"`
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.CharsetReader = identityCharset
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("soap: fault: %w", err)
	}
	out := &FaultError{
		Code:     strings.TrimSpace(raw.Code.Value),
		Subcodes: faultSubcodes(raw.Code.Subcode),
		Detail:   strings.TrimSpace(string(raw.Detail.Inner)),
	}
	for _, text := range raw.Reason.Text {
		if text = strings.TrimSpace(text); text != "" {
			out.Reason = text
			break
		}
	}
	if out.Code == "" {
		out.Code = strings.TrimSpace(raw.FaultCode)
	}
	if out.Reason == "" {
		out.Reason = strings.TrimSpace(raw.FaultString)
	}
	if out.Detail == "" {
		out.Detail = strings.TrimSpace(string(raw.DetailLower.Inner))
	}
	return out, nil
}

func faultSubcodes(s *faultSub) []string {
	var out []string
	for s != nil {
		if text := strings.TrimSpace(s.Value); text != "" {
			out = append(out, text)
		}
		s = s.Subcode
	}
	return out
}
