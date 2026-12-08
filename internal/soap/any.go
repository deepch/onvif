package soap

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

// Any is xs:any content kept as XML.
//
// Decode stores each child element that no field claims, in document
// order, as the camera wrote it. Every prefix the element uses and the
// camera declared on an ancestor is declared again on that element, so
// the text stands alone. Encode writes XML as given, after checking that
// it is a sequence of well-formed elements.
//
// A generated struct whose schema allows extra elements has one field of
// this type, tagged `soap:",any"`.
type Any struct {
	XML string
}

// IsZero reports whether a holds no element.
func (a Any) IsZero() bool {
	return strings.TrimSpace(a.XML) == ""
}

// Elements returns the local name of each top-level element in a.
func (a Any) Elements() []string {
	var out []string
	_ = walkTopLevel(a.XML, func(start xml.StartElement, _, _ int) error {
		out = append(out, start.Name.Local)
		return nil
	})
	return out
}

// Decode reads the first top-level element of a into dst with the same
// rules as the package Decode. dst must embed Issues. An empty a returns
// an error and leaves dst unchanged.
func (a Any) Decode(dst any) error {
	var first string
	err := walkTopLevel(a.XML, func(_ xml.StartElement, from, to int) error {
		if first == "" {
			first = a.XML[from:to]
		}
		return nil
	})
	if err != nil {
		return err
	}
	if first == "" {
		return errors.New("soap: xs:any content is empty")
	}
	return Decode([]byte(first), dst)
}

// walkTopLevel calls fn with each top-level element and its byte range.
// Text between elements must be whitespace.
func walkTopLevel(raw string, fn func(start xml.StartElement, from, to int) error) error {
	dec := xml.NewDecoder(strings.NewReader(raw))
	dec.CharsetReader = identityCharset
	depth := 0
	var start xml.StartElement
	from := 0
	for {
		off := int(dec.InputOffset())
		tok, err := dec.Token()
		if err == io.EOF {
			if depth != 0 {
				return errors.New("soap: xs:any content is not well-formed")
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("soap: xs:any content: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if depth == 0 {
				start = t.Copy()
				from = off
			}
			depth++
		case xml.EndElement:
			depth--
			if depth == 0 {
				if err := fn(start, from, int(dec.InputOffset())); err != nil {
					return err
				}
			}
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(t)) != 0 {
				return errors.New("soap: xs:any content has text outside an element")
			}
		case xml.ProcInst, xml.Directive:
			if depth == 0 {
				return errors.New("soap: xs:any content has a declaration")
			}
		}
	}
}

// checkAny verifies that raw is a sequence of well-formed elements.
func checkAny(raw string) error {
	return walkTopLevel(raw, func(xml.StartElement, int, int) error { return nil })
}

// nsScope is the set of prefix declarations in force at one element.
// The empty prefix is the default namespace.
type nsScope map[string]string

// push returns the scope inside an element with attrs. The receiver is
// not changed.
func (s nsScope) push(attrs []xml.Attr) nsScope {
	var out nsScope
	for _, a := range attrs {
		prefix, ok := declaredPrefix(a)
		if !ok {
			continue
		}
		if out == nil {
			out = make(nsScope, len(s)+1)
			for k, v := range s {
				out[k] = v
			}
		}
		out[prefix] = a.Value
	}
	if out == nil {
		return s
	}
	return out
}

func declaredPrefix(a xml.Attr) (string, bool) {
	if a.Name.Space == "xmlns" {
		return a.Name.Local, true
	}
	if a.Name.Space == "" && a.Name.Local == "xmlns" {
		return "", true
	}
	return "", false
}

// standalone returns raw, the text of one element, with the declarations
// of scope that the element does not make itself added to its start tag.
func standalone(raw string, start xml.StartElement, scope nsScope) string {
	if len(scope) == 0 {
		return raw
	}
	own := map[string]bool{}
	for _, a := range start.Attr {
		if prefix, ok := declaredPrefix(a); ok {
			own[prefix] = true
		}
	}
	prefixes := make([]string, 0, len(scope))
	for p := range scope {
		if !own[p] {
			prefixes = append(prefixes, p)
		}
	}
	if len(prefixes) == 0 {
		return raw
	}
	sort.Strings(prefixes)
	end := nameEnd(raw)
	if end < 0 {
		return raw
	}
	var b strings.Builder
	b.WriteString(raw[:end])
	for _, p := range prefixes {
		b.WriteByte(' ')
		if p == "" {
			b.WriteString("xmlns")
		} else {
			b.WriteString("xmlns:")
			b.WriteString(p)
		}
		b.WriteString(`="`)
		var esc bytes.Buffer
		_ = xml.EscapeText(&esc, []byte(scope[p]))
		b.Write(esc.Bytes())
		b.WriteByte('"')
	}
	b.WriteString(raw[end:])
	return b.String()
}

// nameEnd returns the index after the element name of the start tag that
// begins raw, or -1.
func nameEnd(raw string) int {
	i := strings.IndexByte(raw, '<')
	if i < 0 {
		return -1
	}
	i++
	for i < len(raw) {
		switch raw[i] {
		case ' ', '\t', '\r', '\n', '/', '>':
			return i
		}
		i++
	}
	return -1
}

// identityCharset accepts any declared charset. Input is converted to
// UTF-8 before the XML decoder reads it, so the declaration no longer
// describes the bytes.
func identityCharset(_ string, r io.Reader) (io.Reader, error) {
	return r, nil
}
