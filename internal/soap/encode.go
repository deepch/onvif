package soap

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

const (
	envelopeNamespace   = "http://www.w3.org/2003/05/soap-envelope"
	addressingNamespace = "http://www.w3.org/2005/08/addressing"
	xmlNamespace        = "http://www.w3.org/XML/1998/namespace"

	envelopePrefix   = "s"
	addressingPrefix = "wsa"
)

// envelope is one encoded request. The WS-Security block is added by
// build, so each authentication attempt gets its own header without
// rewriting the rest of the document.
type envelope struct {
	start  string // <s:Envelope ...> with every namespace declaration
	header string // header blocks other than WS-Security
	body   string // the body element
}

// build returns the document with security, which may be empty, as the
// first header block.
func (e envelope) build(security string) []byte {
	var b bytes.Buffer
	b.Grow(len(e.start) + len(e.header) + len(e.body) + len(security) + 96)
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
	b.WriteString(e.start)
	if security != "" || e.header != "" {
		b.WriteString("<s:Header>")
		b.WriteString(security)
		b.WriteString(e.header)
		b.WriteString("</s:Header>")
	}
	b.WriteString("<s:Body>")
	b.WriteString(e.body)
	b.WriteString("</s:Body></s:Envelope>")
	return b.Bytes()
}

// Encode returns the SOAP 1.2 envelope for one call, with no WS-Security
// header. endpoint is the address the call is posted to; it fills an
// empty wsa:To.
func Encode(op Operation, endpoint string, request any) ([]byte, error) {
	env, err := encodeEnvelope(op, endpoint, request)
	if err != nil {
		return nil, err
	}
	return env.build(""), nil
}

// encodeEnvelope writes the body element and the header blocks.
//
// The body element is op.Input. Each child element takes the namespace in
// its tag's ns option, which the generator writes from the schema: a
// qualified local element is in the target namespace of the schema that
// declares it, and a referenced element is in its own namespace. A field
// with no ns option takes its parent's namespace. op.Alias replaces
// op.Service wherever it would be written.
//
// A value field is always written, so a zero is sent. A nil pointer is
// omitted. A slice writes one element per item. Any content is written as
// given after a well-formedness check.
func encodeEnvelope(op Operation, endpoint string, request any) (envelope, error) {
	if op.Input.Local == "" || !xmlName(op.Input.Local) {
		return envelope{}, fmt.Errorf("soap: operation %q has no valid input element", op.Name)
	}
	e := &encoder{service: op.Service, alias: op.Alias}
	value, err := requestValue(request)
	if err != nil {
		return envelope{}, err
	}
	var body bytes.Buffer
	name := e.qname(op.Input.Space, op.Input.Local)
	body.WriteByte('<')
	body.WriteString(name)
	if value.IsValid() {
		if err := e.writeAttrs(&body, value); err != nil {
			return envelope{}, err
		}
	}
	body.WriteByte('>')
	if value.IsValid() {
		if err := e.writeElements(&body, value, op.Input.Space); err != nil {
			return envelope{}, err
		}
	}
	body.WriteString("</")
	body.WriteString(name)
	body.WriteByte('>')

	header, err := e.writeHeader(op, endpoint)
	if err != nil {
		return envelope{}, err
	}

	var start bytes.Buffer
	start.WriteString(`<s:Envelope xmlns:s="`)
	writeEscaped(&start, envelopeNamespace)
	start.WriteByte('"')
	for _, uri := range e.order {
		start.WriteString(` xmlns:`)
		start.WriteString(e.prefixes[uri])
		start.WriteString(`="`)
		writeEscaped(&start, e.declared(uri))
		start.WriteByte('"')
	}
	start.WriteByte('>')
	return envelope{start: start.String(), header: header, body: body.String()}, nil
}

type encoder struct {
	service  string
	alias    string
	prefixes map[string]string // namespace URI -> prefix
	used     map[string]bool   // prefix -> taken
	order    []string
}

// declared is the URI written for uri: the camera's alias for the
// service namespace, or uri itself.
func (e *encoder) declared(uri string) string {
	if e.alias != "" && uri == e.service {
		return e.alias
	}
	return uri
}

// prefix returns the prefix for uri and declares it on first use.
func (e *encoder) prefix(uri string) string {
	if uri == xmlNamespace {
		return "xml"
	}
	if p, ok := e.prefixes[uri]; ok {
		return p
	}
	if e.prefixes == nil {
		e.prefixes = map[string]string{}
		e.used = map[string]bool{envelopePrefix: true, "xml": true, "xmlns": true}
	}
	p := namespacePrefix[uri]
	if uri == addressingNamespace {
		p = addressingPrefix
	}
	if p == "" || e.used[p] {
		base := p
		if base == "" {
			base = "ns"
		}
		for i := 1; ; i++ {
			cand := base + strconv.Itoa(i)
			if !e.used[cand] {
				p = cand
				break
			}
		}
	}
	e.used[p] = true
	e.prefixes[uri] = p
	e.order = append(e.order, uri)
	return p
}

// qname is the written name of local in namespace uri. No namespace
// writes the bare local name.
func (e *encoder) qname(uri, local string) string {
	if uri == "" {
		return local
	}
	return e.prefix(uri) + ":" + local
}

func requestValue(request any) (reflect.Value, error) {
	if request == nil {
		return reflect.Value{}, nil
	}
	v := reflect.ValueOf(request)
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return reflect.Value{}, nil
		}
		v = v.Elem()
	}
	if !v.IsValid() || v.Kind() != reflect.Struct {
		return reflect.Value{}, fmt.Errorf("soap: request must be a struct")
	}
	return v, nil
}

func (e *encoder) writeElements(buf *bytes.Buffer, v reflect.Value, parentNS string) error {
	fields, err := compile(v.Type())
	if err != nil {
		return err
	}
	for _, spec := range fields.order {
		field := v.FieldByIndex(spec.index)
		switch {
		case spec.attr:
			continue
		case spec.chardata:
			field, ok := deref(field)
			if !ok {
				continue
			}
			text, err := scalarText(field)
			if err != nil {
				return err
			}
			writeEscaped(buf, text)
		case spec.any:
			raw := field.Interface().(Any).XML
			if strings.TrimSpace(raw) == "" {
				continue
			}
			if err := checkAny(raw); err != nil {
				return err
			}
			buf.WriteString(raw)
		default:
			ns := parentNS
			if spec.hasNS {
				ns = spec.ns
			}
			if err := e.writeElement(buf, spec, field, ns); err != nil {
				return err
			}
		}
	}
	return nil
}

// deref follows pointers. A nil pointer reports false.
func deref(v reflect.Value) (reflect.Value, bool) {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return reflect.Value{}, false
		}
		v = v.Elem()
	}
	return v, v.IsValid()
}

func (e *encoder) writeElement(buf *bytes.Buffer, spec fieldSpec, v reflect.Value, ns string) error {
	if v.Kind() == reflect.Slice {
		for i := 0; i < v.Len(); i++ {
			if err := e.writeElement(buf, spec, v.Index(i), ns); err != nil {
				return err
			}
		}
		return nil
	}
	v, ok := deref(v)
	if !ok {
		return nil
	}
	if !xmlName(spec.name) {
		return fmt.Errorf("soap: invalid XML name %q", spec.name)
	}
	name := e.qname(ns, spec.name)
	buf.WriteByte('<')
	buf.WriteString(name)
	if v.Kind() == reflect.Struct {
		if err := e.writeAttrs(buf, v); err != nil {
			return err
		}
		buf.WriteByte('>')
		if err := e.writeElements(buf, v, ns); err != nil {
			return err
		}
	} else {
		buf.WriteByte('>')
		text, err := scalarText(v)
		if err != nil {
			return err
		}
		writeEscaped(buf, text)
	}
	buf.WriteString("</")
	buf.WriteString(name)
	buf.WriteByte('>')
	return nil
}

func (e *encoder) writeAttrs(buf *bytes.Buffer, v reflect.Value) error {
	if v.Kind() != reflect.Struct {
		return nil
	}
	fields, err := compile(v.Type())
	if err != nil {
		return err
	}
	for _, spec := range fields.order {
		if !spec.attr {
			continue
		}
		value, ok := deref(v.FieldByIndex(spec.index))
		if !ok {
			continue
		}
		if !xmlName(spec.name) {
			return fmt.Errorf("soap: invalid XML name %q", spec.name)
		}
		text, err := scalarText(value)
		if err != nil {
			return err
		}
		buf.WriteByte(' ')
		if spec.hasNS && spec.ns != "" {
			buf.WriteString(e.qname(spec.ns, spec.name))
		} else {
			buf.WriteString(spec.name)
		}
		buf.WriteString(`="`)
		writeEscaped(buf, text)
		buf.WriteByte('"')
	}
	return nil
}

// writeHeader writes the WS-Addressing blocks and the extra blocks of op.
func (e *encoder) writeHeader(op Operation, endpoint string) (string, error) {
	var b bytes.Buffer
	if a := op.Header.Addressing; a != nil {
		action := a.Action
		if action == "" {
			action = op.Action
		}
		to := a.To
		if to == "" {
			to = endpoint
		}
		p := e.prefix(addressingNamespace)
		if action != "" {
			fmt.Fprintf(&b, `<%s:Action s:mustUnderstand="1">`, p)
			writeEscaped(&b, action)
			fmt.Fprintf(&b, `</%s:Action>`, p)
		}
		if to != "" {
			fmt.Fprintf(&b, `<%s:To s:mustUnderstand="1">`, p)
			writeEscaped(&b, to)
			fmt.Fprintf(&b, `</%s:To>`, p)
		}
		if !a.ReferenceParameters.IsZero() {
			raw := a.ReferenceParameters.XML
			marker := ` ` + p + `:IsReferenceParameter="true"`
			err := walkTopLevel(raw, func(_ xml.StartElement, from, to int) error {
				el := raw[from:to]
				end := nameEnd(el)
				if end < 0 {
					return errors.New("soap: reference parameter has no name")
				}
				b.WriteString(el[:end])
				b.WriteString(marker)
				b.WriteString(el[end:])
				return nil
			})
			if err != nil {
				return "", err
			}
		}
	}
	for _, block := range op.Header.Blocks {
		if block.IsZero() {
			continue
		}
		if err := checkAny(block.XML); err != nil {
			return "", err
		}
		b.WriteString(block.XML)
	}
	return b.String(), nil
}

func scalarText(v reflect.Value) (string, error) {
	switch v.Kind() {
	case reflect.Bool:
		if v.Bool() {
			return "true", nil
		}
		return "false", nil
	case reflect.String:
		return v.String(), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(v.Int(), 10), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(v.Uint(), 10), nil
	case reflect.Float32, reflect.Float64:
		return strconv.FormatFloat(v.Float(), 'f', -1, v.Type().Bits()), nil
	default:
		return "", fmt.Errorf("soap: cannot encode %s", v.Kind())
	}
}

func xmlName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		letter := c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
		if i == 0 {
			if !letter {
				return false
			}
			continue
		}
		digit := c >= '0' && c <= '9'
		if !letter && !digit && c != '-' && c != '.' {
			return false
		}
	}
	return true
}

func writeEscaped(buf *bytes.Buffer, s string) {
	_ = xml.EscapeText(buf, []byte(s))
}
