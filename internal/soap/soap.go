// Package soap decodes ONVIF SOAP XML and posts SOAP 1.2 requests.
//
// Fields are lenient. One malformed field is recorded on the decoded value
// and does not fail the call. The caller still receives every field that
// parsed. DecodeIssues is empty when every field parsed, so a success does
// not say which boolean spelling arrived.
//
// The document is strict. A payload past the byte, depth, or element cap,
// and XML that is not well-formed, fails the whole call. Decode leaves the
// destination unchanged.
//
// xs:boolean, after XML whitespace collapse, is only "1", "true", "0", and
// "false". TRUE, yes, t, and an empty element are malformed fields.
// strconv.ParseBool is not used: it accepts spellings xs:boolean rejects.
//
// xs:float and xs:double are trimmed, then parsed into the float32 or
// float64 field. A value that fits is stored. Infinity, NaN, an empty
// value, a malformed number, and a number outside the destination range
// are malformed fields. xs:decimal is not accepted.
//
// xs:dateTime, xs:date, and xs:time are trimmed, then stored in a string
// field when the text is a time. RFC3339Nano and a time with no zone are
// accepted. Infinity is not a time. An empty or malformed value is a
// field issue and leaves the field empty.
//
// xs:anySimpleType, xs:anyType, xs:duration, xs:hexBinary, and
// xs:base64Binary, and the xsd: aliases of each, are stored like xs:string.
// A string field keeps the raw lexical value. Duration is not parsed, and
// hex and base64 are not decoded. It is not a field issue, and the value
// is not skipped. A non-string field is an error that names the schema
// type. xs:decimal stays unsupported.
//
// A scalar field tagged Value is the character data of its parent element.
// wsa:Address and wsnt:Topic are written that way. Attributes on the same
// element still decode. A child element named Value is not required.
//
// Issues sit on the value passed to Decode, which must embed Issues. They
// are not stored in a package global and they are not stored on a session.
// A zero bool and no issue is a real false. A zero bool plus an issue is a
// field the camera mangled.
package soap

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// MaxDocumentBytes is the largest accepted XML input. 4 MiB.
	MaxDocumentBytes = 4 << 20

	// MaxDepth is the deepest accepted element nesting. The root is depth 1.
	MaxDepth = 64

	// MaxElements is the most elements accepted in one document.
	MaxElements = 65536

	// maxIssueRaw is the longest raw field copy stored on an Issue.
	maxIssueRaw = 64
)

var (
	// ErrDocumentTooLarge is returned when the XML input exceeds 4 MiB.
	// The destination is left unchanged.
	ErrDocumentTooLarge = errors.New("soap: document exceeds 4 MiB")

	// ErrTooDeep is returned when element nesting exceeds 64.
	// The destination is left unchanged.
	ErrTooDeep = errors.New("soap: element nesting exceeds 64")

	// ErrTooManyElements is returned when the document contains more than
	// 65536 elements. The destination is left unchanged.
	ErrTooManyElements = errors.New("soap: element count exceeds 65536")
)

// Issue is one malformed field on the value Decode wrote.
// A nil error from Decode can still carry issues.
//
// Path is the field path. Element names are local names joined by "/".
// An attribute path ends in "@" and the attribute local name.
//
// SchemaType is the XSD type from the field tag, such as "xs:int".
//
// Raw is a short copy of that field's original text. It is truncated to
// at most 64 bytes and never includes a security header.
type Issue struct {
	Path       string
	SchemaType string
	Raw        string
}

// Issues collects decode problems for one value.
// Embed it in the struct passed to Decode.
type Issues struct {
	list []Issue
}

// DecodeIssues returns the issues recorded for this value.
// The result is empty when every field parsed. The caller owns the slice.
func (s Issues) DecodeIssues() []Issue {
	if len(s.list) == 0 {
		return nil
	}
	out := make([]Issue, len(s.list))
	copy(out, s.list)
	return out
}

func (s *Issues) add(path, schema, raw string) {
	if s == nil {
		return
	}
	s.list = append(s.list, Issue{
		Path:       path,
		SchemaType: schema,
		Raw:        clipRaw(path, raw),
	})
}

// collapseSpace applies XML Schema whitespace collapse: tab, newline, and
// carriage return become spaces, runs of spaces become one space, and
// leading and trailing spaces are removed.
func collapseSpace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	pending := false
	started := false
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			if started {
				pending = true
			}
			continue
		}
		if pending {
			b.WriteByte(' ')
			pending = false
		}
		b.WriteRune(r)
		started = true
	}
	return b.String()
}

// parseXSBool accepts only the four xs:boolean literals.
// strconv.ParseBool also accepts TRUE, t, T, and other spellings.
func parseXSBool(raw string) (bool, bool) {
	switch collapseSpace(raw) {
	case "1", "true":
		return true, true
	case "0", "false":
		return false, true
	default:
		return false, false
	}
}

func parseSigned(raw string, bitSize int) (int64, bool) {
	n, err := strconv.ParseInt(collapseSpace(raw), 10, bitSize)
	if err != nil {
		return 0, false
	}
	return n, true
}

func parseUnsigned(raw string, bitSize int) (uint64, bool) {
	n, err := strconv.ParseUint(collapseSpace(raw), 10, bitSize)
	if err != nil {
		return 0, false
	}
	return n, true
}

// parseFloat trims space and parses an xs:float or xs:double literal into
// the destination width. Infinity, NaN, an empty value, a malformed number,
// and a value outside the destination range are rejected.
func parseFloat(raw string, bitSize int) (float64, bool) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return 0, false
	}
	n, err := strconv.ParseFloat(text, bitSize)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, false
	}
	return n, true
}

// clipRaw copies field text for an Issue. The copy is at most 64 bytes,
// ends on a UTF-8 boundary, and never includes a security header.
func clipRaw(path, raw string) string {
	if pathHasSecurity(path) {
		return ""
	}
	raw = stripSecurityMarkup(raw)
	if len(raw) <= maxIssueRaw {
		return raw
	}
	end := maxIssueRaw
	for end > 0 && !utf8.RuneStart(raw[end]) {
		end--
	}
	if end == 0 {
		return ""
	}
	return raw[:end]
}

func pathHasSecurity(path string) bool {
	for _, seg := range strings.Split(path, "/") {
		if i := strings.IndexByte(seg, '@'); i >= 0 {
			seg = seg[:i]
		}
		if seg == "Security" {
			return true
		}
	}
	return false
}

type tagInfo struct {
	local   string
	closing bool
	self    bool
	end     int
	ok      bool
}

func inspectTag(s string, lt int) tagInfo {
	if lt < 0 || lt >= len(s) || s[lt] != '<' {
		return tagInfo{}
	}
	i := lt + 1
	if i >= len(s) || s[i] == '!' || s[i] == '?' {
		return tagInfo{}
	}
	closing := false
	if s[i] == '/' {
		closing = true
		i++
	}
	nameStart := i
	for i < len(s) {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '/' || c == '>' || c == '"' || c == '\'' || c == '<' {
			break
		}
		i++
	}
	if i == nameStart || (i < len(s) && s[i] == '<') {
		return tagInfo{}
	}
	name := s[nameStart:i]
	if colon := strings.LastIndexByte(name, ':'); colon >= 0 {
		name = name[colon+1:]
	}
	end, self := findTagEnd(s, i)
	if end < 0 {
		return tagInfo{}
	}
	if closing {
		self = false
	}
	return tagInfo{local: name, closing: closing, self: self, end: end, ok: true}
}

func findTagEnd(s string, from int) (int, bool) {
	quote := byte(0)
	for i := from; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '>':
			return i + 1, slashBefore(s, from, i)
		}
	}
	return -1, false
}

func slashBefore(s string, from, gt int) bool {
	i := gt - 1
	for i >= from && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
		i--
	}
	return i >= from && s[i] == '/'
}

// stripSecurityMarkup removes elements whose local name is Security.
// An unclosed security header drops the remainder of the string, so a
// secret after that start tag is not kept.
func stripSecurityMarkup(s string) string {
	var b strings.Builder
	i := 0
	for i < len(s) {
		rel := strings.IndexByte(s[i:], '<')
		if rel < 0 {
			b.WriteString(s[i:])
			break
		}
		lt := i + rel
		b.WriteString(s[i:lt])
		info := inspectTag(s, lt)
		if !info.ok || info.local != "Security" || info.closing {
			b.WriteByte('<')
			i = lt + 1
			continue
		}
		if info.self {
			i = info.end
			continue
		}
		closeEnd := matchingSecurityClose(s, info.end)
		if closeEnd < 0 {
			break
		}
		i = closeEnd
	}
	return b.String()
}

func matchingSecurityClose(s string, from int) int {
	depth := 1
	i := from
	for i < len(s) {
		rel := strings.IndexByte(s[i:], '<')
		if rel < 0 {
			return -1
		}
		lt := i + rel
		info := inspectTag(s, lt)
		if !info.ok {
			i = lt + 1
			continue
		}
		if info.local == "Security" {
			if info.closing {
				depth--
				if depth == 0 {
					return info.end
				}
			} else if !info.self {
				depth++
			}
		}
		if info.end > lt {
			i = info.end
			continue
		}
		i = lt + 1
	}
	return -1
}
