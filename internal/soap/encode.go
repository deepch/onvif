package soap

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"net/url"
	"reflect"
	"strconv"
	"strings"
)

const (
	envelopeNamespace = "http://www.w3.org/2003/05/soap-envelope"
	schemaNamespace   = "http://www.onvif.org/ver10/schema"
	schemaPackage     = "github.com/deepch/onvif/schema"
)

// SplitAction splits a SOAP action URI into the service namespace and the
// operation name. The operation is the final path segment.
func SplitAction(action string) (namespace, operation string, err error) {
	if action == "" || strings.ContainsAny(action, " \t\r\n") {
		return "", "", fmt.Errorf("soap: invalid action %q", action)
	}
	i := strings.LastIndex(action, "/")
	if i <= 0 || i == len(action)-1 {
		return "", "", fmt.Errorf("soap: action %q has no operation", action)
	}
	namespace = action[:i]
	operation = action[i+1:]
	if !xmlName(operation) {
		return "", "", fmt.Errorf("soap: action %q has an invalid operation name", action)
	}
	u, perr := url.Parse(namespace)
	if perr != nil || !u.IsAbs() || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", "", fmt.Errorf("soap: action %q has an invalid service namespace", action)
	}
	return namespace, operation, nil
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

// encodeEnvelope writes a SOAP 1.2 envelope for one operation.
//
// The operation element is in the service namespace. Child elements of a
// struct use that struct's namespace: types from the schema package use
// the tt namespace, and other structs stay in the service namespace.
// Booleans are always written, because false is a value. Empty strings,
// empty slices, and zero numbers are omitted.
func encodeEnvelope(action string, request any) ([]byte, error) {
	namespace, operation, err := SplitAction(action)
	if err != nil {
		return nil, err
	}
	value, err := requestValue(request)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
	buf.WriteString(`<s:Envelope xmlns:s="`)
	writeEscaped(&buf, envelopeNamespace)
	buf.WriteByte('"')
	if namespace != schemaNamespace {
		buf.WriteString(` xmlns:u="`)
		writeEscaped(&buf, namespace)
		buf.WriteByte('"')
	}
	buf.WriteString(` xmlns:tt="`)
	writeEscaped(&buf, schemaNamespace)
	buf.WriteString(`"><s:Body><`)
	pfx := prefixFor(namespace)
	buf.WriteString(pfx)
	buf.WriteByte(':')
	buf.WriteString(operation)
	if value.IsValid() {
		if err := writeAttrs(&buf, value); err != nil {
			return nil, err
		}
	}
	buf.WriteByte('>')
	if value.IsValid() {
		if err := writeElements(&buf, value, namespace); err != nil {
			return nil, err
		}
	}
	buf.WriteString("</")
	buf.WriteString(pfx)
	buf.WriteByte(':')
	buf.WriteString(operation)
	buf.WriteString("></s:Body></s:Envelope>")
	return buf.Bytes(), nil
}

func prefixFor(ns string) string {
	if ns == schemaNamespace {
		return "tt"
	}
	return "u"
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

func writeElements(buf *bytes.Buffer, v reflect.Value, elemNS string) error {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		spec, ok, err := parseTag(sf)
		if err != nil {
			return err
		}
		if !ok || spec.attr {
			continue
		}
		if err := writeElement(buf, spec, v.Field(i), elemNS); err != nil {
			return err
		}
	}
	return nil
}

func writeElement(buf *bytes.Buffer, spec fieldSpec, v reflect.Value, elemNS string) error {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	if v.Kind() == reflect.Slice {
		for i := 0; i < v.Len(); i++ {
			if err := writeElement(buf, spec, v.Index(i), elemNS); err != nil {
				return err
			}
		}
		return nil
	}
	if !shouldWrite(v) {
		return nil
	}
	if !xmlName(spec.name) {
		return fmt.Errorf("soap: invalid XML name %q", spec.name)
	}
	pfx := prefixFor(elemNS)
	buf.WriteByte('<')
	buf.WriteString(pfx)
	buf.WriteByte(':')
	buf.WriteString(spec.name)
	if v.Kind() == reflect.Struct {
		if err := writeAttrs(buf, v); err != nil {
			return err
		}
		buf.WriteByte('>')
		if err := writeElements(buf, v, targetNS(v.Type(), elemNS)); err != nil {
			return err
		}
		buf.WriteString("</")
		buf.WriteString(pfx)
		buf.WriteByte(':')
		buf.WriteString(spec.name)
		buf.WriteByte('>')
		return nil
	}
	buf.WriteByte('>')
	text, err := scalarText(v)
	if err != nil {
		return err
	}
	writeEscaped(buf, text)
	buf.WriteString("</")
	buf.WriteString(pfx)
	buf.WriteByte(':')
	buf.WriteString(spec.name)
	buf.WriteByte('>')
	return nil
}

func writeAttrs(buf *bytes.Buffer, v reflect.Value) error {
	if v.Kind() != reflect.Struct {
		return nil
	}
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		spec, ok, err := parseTag(t.Field(i))
		if err != nil {
			return err
		}
		if !ok || !spec.attr {
			continue
		}
		value := v.Field(i)
		for value.Kind() == reflect.Pointer {
			if value.IsNil() {
				value = reflect.Value{}
				break
			}
			value = value.Elem()
		}
		if !value.IsValid() || !shouldWrite(value) {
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
		buf.WriteString(spec.name)
		buf.WriteString(`="`)
		writeEscaped(buf, text)
		buf.WriteByte('"')
	}
	return nil
}

func shouldWrite(v reflect.Value) bool {
	if !v.IsValid() {
		return false
	}
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return false
		}
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.Bool:
		return true
	case reflect.String:
		return v.String() != ""
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int() != 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return v.Uint() != 0
	case reflect.Float32, reflect.Float64:
		return v.Float() != 0
	case reflect.Slice:
		return v.Len() > 0
	case reflect.Struct:
		t := v.Type()
		for i := 0; i < t.NumField(); i++ {
			_, ok, err := parseTag(t.Field(i))
			if err != nil || !ok {
				continue
			}
			if shouldWrite(v.Field(i)) {
				return true
			}
		}
		return false
	default:
		return false
	}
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

func targetNS(t reflect.Type, fallback string) string {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice {
		t = t.Elem()
	}
	if t.Kind() == reflect.Struct && t.PkgPath() == schemaPackage {
		return schemaNamespace
	}
	return fallback
}

func writeEscaped(buf *bytes.Buffer, s string) {
	_ = xml.EscapeText(buf, []byte(s))
}
