package auth

import (
	"errors"
	"strings"
)

var (
	errNoEnvelope = errors.New("auth: SOAP envelope is missing")
	errNoSOAPBody = errors.New("auth: SOAP body is missing")
)

// tag is one XML tag. end is the index after the closing '>'.
type tag struct {
	prefix string
	local  string
	start  int
	end    int
	close  bool
	empty  bool
}

func findEnvelope(s string) (tag, string, error) {
	i := 0
	for {
		t, ok := nextTag(s, i)
		if !ok {
			return tag{}, "", errNoEnvelope
		}
		if !t.close && t.local == "Envelope" {
			return t, namespaceOf(s[t.start:t.end], t.prefix), nil
		}
		if !t.close {
			return tag{}, "", errNoEnvelope
		}
		i = t.end
	}
}

func namespaceOf(tagText, prefix string) string {
	attrs := tagAttrs(tagText)
	if prefix == "" {
		return attrs["xmlns"]
	}
	return attrs["xmlns:"+prefix]
}

func tagAttrs(tagText string) map[string]string {
	out := make(map[string]string)
	i := 0
	for i < len(tagText) && tagText[i] != ' ' && tagText[i] != '\t' && tagText[i] != '\n' && tagText[i] != '\r' && tagText[i] != '>' {
		i++
	}
	for i < len(tagText) {
		for i < len(tagText) && (tagText[i] == ' ' || tagText[i] == '\t' || tagText[i] == '\n' || tagText[i] == '\r' || tagText[i] == '/') {
			i++
		}
		if i >= len(tagText) || tagText[i] == '>' {
			break
		}
		start := i
		for i < len(tagText) && (isNameByte(tagText[i]) || tagText[i] == ':') {
			i++
		}
		name := tagText[start:i]
		for i < len(tagText) && (tagText[i] == ' ' || tagText[i] == '\t') {
			i++
		}
		if i >= len(tagText) || tagText[i] != '=' || name == "" {
			break
		}
		i++
		for i < len(tagText) && (tagText[i] == ' ' || tagText[i] == '\t') {
			i++
		}
		if i >= len(tagText) {
			break
		}
		if tagText[i] == '"' || tagText[i] == '\'' {
			q := tagText[i]
			i++
			vstart := i
			for i < len(tagText) && tagText[i] != q {
				i++
			}
			out[name] = tagText[vstart:i]
			if i < len(tagText) {
				i++
			}
			continue
		}
		vstart := i
		for i < len(tagText) && tagText[i] != ' ' && tagText[i] != '\t' && tagText[i] != '>' && tagText[i] != '/' {
			i++
		}
		out[name] = tagText[vstart:i]
	}
	return out
}

func insertSecurity(s string, env tag, block string) ([]byte, error) {
	if header, ok := directChild(s, env, "Header"); ok {
		if header.empty {
			open, closeTag := expandEmpty(s, header)
			repl := open + block + closeTag
			return []byte(s[:header.start] + repl + s[header.end:]), nil
		}
		return []byte(s[:header.end] + block + s[header.end:]), nil
	}
	body, ok := directChild(s, env, "Body")
	if !ok {
		return nil, errNoSOAPBody
	}
	open := "<Header>"
	closeTag := "</Header>"
	if env.prefix != "" {
		name := env.prefix + ":Header"
		open = "<" + name + ">"
		closeTag = "</" + name + ">"
	}
	repl := open + block + closeTag
	return []byte(s[:body.start] + repl + s[body.start:]), nil
}

func expandEmpty(s string, t tag) (string, string) {
	raw := strings.TrimRight(s[t.start+1:t.end-1], " \t\r\n/")
	raw = strings.TrimSpace(raw)
	open := "<" + raw + ">"
	closeTag := "</" + t.local + ">"
	if t.prefix != "" {
		closeTag = "</" + t.prefix + ":" + t.local + ">"
	}
	return open, closeTag
}

func directChild(s string, env tag, local string) (tag, bool) {
	if env.empty {
		return tag{}, false
	}
	depth := 1
	i := env.end
	for {
		t, ok := nextTag(s, i)
		if !ok {
			return tag{}, false
		}
		if t.close {
			depth--
			if depth == 0 {
				return tag{}, false
			}
			i = t.end
			continue
		}
		if depth == 1 && t.local == local && t.prefix == env.prefix {
			return t, true
		}
		if !t.empty {
			depth++
		}
		i = t.end
	}
}

func nextTag(s string, i int) (tag, bool) {
	for i < len(s) {
		rel := strings.IndexByte(s[i:], '<')
		if rel < 0 {
			return tag{}, false
		}
		i += rel
		if i+1 >= len(s) {
			return tag{}, false
		}
		switch s[i+1] {
		case '!':
			if strings.HasPrefix(s[i:], "<!--") {
				end := strings.Index(s[i+4:], "-->")
				if end < 0 {
					return tag{}, false
				}
				i = i + 4 + end + 3
				continue
			}
			if strings.HasPrefix(s[i:], "<![CDATA[") {
				end := strings.Index(s[i+9:], "]]>")
				if end < 0 {
					return tag{}, false
				}
				i = i + 9 + end + 3
				continue
			}
			end := strings.IndexByte(s[i:], '>')
			if end < 0 {
				return tag{}, false
			}
			i += end + 1
			continue
		case '?':
			end := strings.Index(s[i:], "?>")
			if end < 0 {
				return tag{}, false
			}
			i += end + 2
			continue
		case '/':
			return scanTag(s, i, true)
		default:
			return scanTag(s, i, false)
		}
	}
	return tag{}, false
}

func scanTag(s string, start int, closing bool) (tag, bool) {
	i := start + 1
	if closing {
		if i >= len(s) || s[i] != '/' {
			return tag{}, false
		}
		i++
	}
	prefix, local, next, ok := readName(s, i)
	if !ok {
		return tag{}, false
	}
	inQuote := byte(0)
	empty := false
	for k := next; k < len(s); k++ {
		c := s[k]
		if inQuote != 0 {
			if c == inQuote {
				inQuote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			inQuote = c
			continue
		}
		if c != '>' {
			continue
		}
		prev := k - 1
		for prev > start && (s[prev] == ' ' || s[prev] == '\t' || s[prev] == '\n' || s[prev] == '\r') {
			prev--
		}
		if s[prev] == '/' {
			empty = true
		}
		return tag{
			prefix: prefix,
			local:  local,
			start:  start,
			end:    k + 1,
			close:  closing,
			empty:  empty && !closing,
		}, true
	}
	return tag{}, false
}

func readName(s string, i int) (string, string, int, bool) {
	start := i
	for i < len(s) && isNameByte(s[i]) {
		i++
	}
	if i == start {
		return "", "", start, false
	}
	if i < len(s) && s[i] == ':' {
		prefix := s[start:i]
		i++
		localStart := i
		for i < len(s) && isNameByte(s[i]) {
			i++
		}
		if i == localStart {
			return "", "", start, false
		}
		return prefix, s[localStart:i], i, true
	}
	return "", s[start:i], i, true
}

func isNameByte(c byte) bool {
	if c >= 0x80 {
		return true
	}
	return c == '_' || c == '-' || c == '.' ||
		(c >= 'A' && c <= 'Z') ||
		(c >= 'a' && c <= 'z') ||
		(c >= '0' && c <= '9')
}

func isNotAuthorizedFault(body []byte) bool {
	s := string(body)
	i := 0
	for {
		t, ok := nextTag(s, i)
		if !ok {
			return false
		}
		if !t.close && t.local == "Fault" {
			end := t.end
			if !t.empty {
				if closed := elementEnd(s, t); closed >= 0 {
					end = closed
				} else {
					end = len(s)
				}
			}
			if hasLocalName(s[t.start:end], "NotAuthorized") {
				return true
			}
		}
		i = t.end
	}
}

func isSOAPFault(body []byte) bool {
	s := string(body)
	i := 0
	for {
		t, ok := nextTag(s, i)
		if !ok {
			return false
		}
		if !t.close && t.local == "Fault" {
			return true
		}
		i = t.end
	}
}

func elementEnd(s string, start tag) int {
	if start.empty {
		return start.end
	}
	depth := 1
	i := start.end
	for depth > 0 {
		t, ok := nextTag(s, i)
		if !ok {
			return -1
		}
		if t.local == start.local {
			if t.close {
				depth--
				if depth == 0 {
					return t.end
				}
			} else if !t.empty {
				depth++
			}
		}
		i = t.end
	}
	return -1
}

func hasLocalName(s, name string) bool {
	for i := 0; i+len(name) <= len(s); {
		if s[i:i+len(name)] != name {
			i++
			continue
		}
		if i > 0 && isNameByte(s[i-1]) {
			i++
			continue
		}
		after := i + len(name)
		if after < len(s) && isNameByte(s[after]) {
			i++
			continue
		}
		return true
	}
	return false
}
