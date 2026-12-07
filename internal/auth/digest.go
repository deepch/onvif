package auth

import (
	"crypto/md5"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"hash"
	"net/http"
	"strings"
)

// HTTPDigestResponse is the RFC 7616 response hash for qop auth, or the
// RFC 2617 hash when qop is empty.
//
// algorithm is MD5, SHA-256, or SHA-512-256. An empty algorithm is MD5.
// MD5 is the algorithm ONVIF devices are offered first.
func HTTPDigestResponse(algorithm, username, realm, password, nonce, nc, cnonce, qop, method, uri string) (string, error) {
	ha1, err := hashParts(algorithm, username, realm, password)
	if err != nil {
		return "", err
	}
	ha2, err := hashParts(algorithm, method, uri)
	if err != nil {
		return "", err
	}
	if qop == "" {
		return hashParts(algorithm, ha1, nonce, ha2)
	}
	if !strings.EqualFold(qop, "auth") {
		return "", fmt.Errorf("auth: unsupported digest qop %q", qop)
	}
	return hashParts(algorithm, ha1, nonce, nc, cnonce, "auth", ha2)
}

func hashParts(algorithm string, parts ...string) (string, error) {
	h, err := newDigester(algorithm)
	if err != nil {
		return "", err
	}
	for i, part := range parts {
		if i > 0 {
			h.Write([]byte{':'})
		}
		h.Write([]byte(part))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func newDigester(algorithm string) (hash.Hash, error) {
	switch strings.ToUpper(strings.TrimSpace(algorithm)) {
	case "", "MD5":
		return md5.New(), nil
	case "SHA-256":
		return sha256.New(), nil
	case "SHA-512-256":
		return sha512.New512_256(), nil
	default:
		return nil, fmt.Errorf("auth: unsupported digest algorithm %q", algorithm)
	}
}

// digestChallenge is the challenge the client will answer.
// algorithm is the one algorithm that was selected. MD5 wins over later names.
type digestChallenge struct {
	realm     string
	nonce     string
	opaque    string
	algorithm string
	qopAuth   bool
	stale     bool
}

type rawChallenge struct {
	scheme     string
	realm      string
	nonce      string
	opaque     string
	algorithms []string
	qop        []string
	stale      bool
}

func (c *Client) digestHeader(req *http.Request) (string, error) {
	ch := c.digest
	if ch == nil {
		return "", fmt.Errorf("auth: digest challenge is missing")
	}
	if req.URL == nil {
		return "", fmt.Errorf("auth: request URL is missing")
	}
	c.nc++
	nc := fmt.Sprintf("%08x", c.nc)
	raw, err := c.readRandom(cnonceSize)
	if err != nil {
		return "", err
	}
	cnonce := hex.EncodeToString(raw)
	method := req.Method
	if method == "" {
		method = http.MethodGet
	}
	qop := ""
	if ch.qopAuth {
		qop = "auth"
	}
	sum, err := HTTPDigestResponse(ch.algorithm, c.username, ch.realm, c.password, ch.nonce, nc, cnonce, qop, method, req.URL.RequestURI())
	if err != nil {
		return "", err
	}

	var b strings.Builder
	b.WriteString("Digest ")
	first := true
	writeParam(&b, &first, "username", c.username, true)
	writeParam(&b, &first, "realm", ch.realm, true)
	writeParam(&b, &first, "nonce", ch.nonce, true)
	writeParam(&b, &first, "uri", req.URL.RequestURI(), true)
	writeParam(&b, &first, "algorithm", ch.algorithm, false)
	writeParam(&b, &first, "response", sum, true)
	if ch.opaque != "" {
		writeParam(&b, &first, "opaque", ch.opaque, true)
	}
	if ch.qopAuth {
		writeParam(&b, &first, "qop", "auth", false)
		writeParam(&b, &first, "nc", nc, false)
		writeParam(&b, &first, "cnonce", cnonce, true)
	}
	return b.String(), nil
}

func writeParam(b *strings.Builder, first *bool, name, value string, quoted bool) {
	if !*first {
		b.WriteString(", ")
	}
	*first = false
	b.WriteString(name)
	b.WriteByte('=')
	if quoted {
		b.WriteString(quoteParam(value))
		return
	}
	b.WriteString(value)
}

func quoteParam(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' || s[i] == '"' {
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	b.WriteByte('"')
	return b.String()
}

func chooseChallenge(h http.Header) *digestChallenge {
	if h == nil {
		return nil
	}
	var fallback *digestChallenge
	for _, value := range h.Values("WWW-Authenticate") {
		for _, raw := range parseChallenges(value) {
			ch, ok := raw.toDigest()
			if !ok {
				continue
			}
			if strings.EqualFold(ch.algorithm, "MD5") {
				return ch
			}
			if fallback == nil {
				fallback = ch
			}
		}
	}
	return fallback
}

func (raw rawChallenge) toDigest() (*digestChallenge, bool) {
	if !strings.EqualFold(raw.scheme, "Digest") || raw.nonce == "" {
		return nil, false
	}
	alg, ok := preferAlgorithm(raw.algorithms)
	if !ok {
		return nil, false
	}
	qopAuth := false
	if len(raw.qop) > 0 {
		found := false
		for _, qop := range raw.qop {
			if strings.EqualFold(qop, "auth") {
				found = true
				break
			}
		}
		if !found {
			return nil, false
		}
		qopAuth = true
	}
	return &digestChallenge{
		realm:     raw.realm,
		nonce:     raw.nonce,
		opaque:    raw.opaque,
		algorithm: alg,
		qopAuth:   qopAuth,
		stale:     raw.stale,
	}, true
}

// preferAlgorithm reports MD5 before SHA-256 and SHA-512-256.
// An empty offer means MD5, which is the historical Digest default.
func preferAlgorithm(offered []string) (string, bool) {
	if len(offered) == 0 {
		return "MD5", true
	}
	for _, want := range []string{"MD5", "SHA-256", "SHA-512-256"} {
		for _, got := range offered {
			if strings.EqualFold(strings.TrimSpace(got), want) {
				return want, true
			}
		}
	}
	return "", false
}

func parseChallenges(header string) []rawChallenge {
	var out []rawChallenge
	var cur *rawChallenge
	for _, seg := range splitComma(header) {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		name, val, isParam := cutParam(seg)
		if !isParam {
			if cur != nil {
				out = append(out, *cur)
			}
			scheme, rest := cutScheme(seg)
			cur = &rawChallenge{scheme: scheme}
			rest = strings.TrimSpace(rest)
			if rest == "" {
				continue
			}
			n, v, ok := cutParam(rest)
			if ok {
				applyParam(cur, n, v)
			}
			continue
		}
		if cur == nil {
			continue
		}
		applyParam(cur, name, val)
	}
	if cur != nil {
		out = append(out, *cur)
	}
	return out
}

func applyParam(ch *rawChallenge, name, val string) {
	switch strings.ToLower(name) {
	case "realm":
		ch.realm = val
	case "nonce":
		ch.nonce = val
	case "opaque":
		ch.opaque = val
	case "algorithm":
		ch.algorithms = append(ch.algorithms, val)
	case "qop":
		for _, part := range strings.Split(val, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				ch.qop = append(ch.qop, part)
			}
		}
	case "stale":
		ch.stale = strings.EqualFold(val, "true")
	}
}

func splitComma(s string) []string {
	var out []string
	var b strings.Builder
	inQuote := false
	escape := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escape {
			b.WriteByte(c)
			escape = false
			continue
		}
		if inQuote && c == '\\' {
			b.WriteByte(c)
			escape = true
			continue
		}
		if c == '"' {
			inQuote = !inQuote
			b.WriteByte(c)
			continue
		}
		if c == ',' && !inQuote {
			out = append(out, b.String())
			b.Reset()
			continue
		}
		b.WriteByte(c)
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

func cutScheme(seg string) (string, string) {
	seg = strings.TrimSpace(seg)
	i := 0
	for i < len(seg) && isTokenChar(seg[i]) {
		i++
	}
	return seg[:i], strings.TrimSpace(seg[i:])
}

func cutParam(seg string) (string, string, bool) {
	seg = strings.TrimSpace(seg)
	i := 0
	for i < len(seg) && isTokenChar(seg[i]) {
		i++
	}
	if i == 0 {
		return "", "", false
	}
	j := i
	for j < len(seg) && (seg[j] == ' ' || seg[j] == '\t') {
		j++
	}
	if j >= len(seg) || seg[j] != '=' {
		return "", "", false
	}
	return seg[:i], unquote(strings.TrimSpace(seg[j+1:])), true
}

func unquote(v string) string {
	if len(v) < 2 || v[0] != '"' {
		return v
	}
	var b strings.Builder
	for i := 1; i < len(v); i++ {
		if v[i] == '"' {
			break
		}
		if v[i] == '\\' && i+1 < len(v) {
			i++
			b.WriteByte(v[i])
			continue
		}
		b.WriteByte(v[i])
	}
	return b.String()
}

func isTokenChar(c byte) bool {
	if c < 0x21 || c > 0x7e {
		return false
	}
	switch c {
	case '(', ')', '<', '>', '@', ',', ';', ':', '\\', '"', '/', '[', ']', '?', '=', '{', '}', ' ':
		return false
	default:
		return true
	}
}
