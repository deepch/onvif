package soap

import (
	"bytes"
	"mime"
	"strings"
	"unicode/utf8"
)

// toUTF8 returns data as UTF-8. Valid UTF-8 is returned unchanged.
// Otherwise, when the HTTP charset or the XML declaration names
// ISO-8859-1, Windows-1252, or US-ASCII, each byte is read as one
// ISO-8859-1 character. Any other input keeps its valid sequences and
// has each invalid byte replaced by U+FFFD. One bad byte in one field
// does not fail the response.
func toUTF8(data []byte, contentType string) []byte {
	if utf8.Valid(data) {
		return data
	}
	if latin1Charset(httpCharset(contentType)) || latin1Charset(declaredCharset(data)) {
		var b bytes.Buffer
		b.Grow(len(data) + len(data)/4)
		for _, c := range data {
			b.WriteRune(rune(c))
		}
		return b.Bytes()
	}
	return bytes.ToValidUTF8(data, []byte("�"))
}

func httpCharset(contentType string) string {
	if contentType == "" {
		return ""
	}
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return ""
	}
	return params["charset"]
}

// declaredCharset returns the encoding pseudo-attribute of the XML
// declaration at the start of data, or "".
func declaredCharset(data []byte) string {
	head := data
	if len(head) > 256 {
		head = head[:256]
	}
	s := string(bytes.TrimLeft(bytes.TrimPrefix(head, []byte("\xef\xbb\xbf")), " \t\r\n"))
	if !strings.HasPrefix(s, "<?xml") {
		return ""
	}
	end := strings.Index(s, "?>")
	if end < 0 {
		return ""
	}
	decl := s[:end]
	i := strings.Index(decl, "encoding")
	if i < 0 {
		return ""
	}
	rest := strings.TrimLeft(decl[i+len("encoding"):], " \t\r\n")
	if !strings.HasPrefix(rest, "=") {
		return ""
	}
	rest = strings.TrimLeft(rest[1:], " \t\r\n")
	if rest == "" || (rest[0] != '"' && rest[0] != '\'') {
		return ""
	}
	q := rest[0]
	j := strings.IndexByte(rest[1:], q)
	if j < 0 {
		return ""
	}
	return rest[1 : 1+j]
}

func latin1Charset(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "iso-8859-1", "iso8859-1", "latin1", "latin-1", "l1", "iso_8859-1",
		"windows-1252", "cp1252", "us-ascii", "ascii":
		return true
	default:
		return false
	}
}
