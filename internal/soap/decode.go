package soap

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"reflect"
	"strings"
	"time"
)

// Decode reads one XML document into dst.
//
// dst must be a non-nil pointer to a struct that embeds Issues. On success
// the struct is replaced with the decoded value and Decode returns nil,
// including when individual fields were malformed. Those fields are unset
// and listed by DecodeIssues on the value.
//
// A document that exceeds MaxDocumentBytes, MaxDepth, or MaxElements, or
// that is not well-formed, returns an error and leaves dst unchanged.
//
// Element tags use the form `soap:"Name,xs:int"`. Attribute tags use
// `soap:"name,attr,xs:boolean"`. Names are XML local names. Unknown
// elements and attributes are ignored. A value that fits the Go field is
// kept even when an XSD facet would reject it.
//
// A scalar field named Value also receives the parent element's character
// data. That is simple content, such as wsa:Address and wsnt:Topic.
func Decode(data []byte, dst any) error {
	if len(data) > MaxDocumentBytes {
		return ErrDocumentTooLarge
	}
	rv := reflect.ValueOf(dst)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return fmt.Errorf("soap: destination must be a non-nil pointer")
	}
	elem := rv.Elem()
	if elem.Kind() != reflect.Struct {
		return fmt.Errorf("soap: destination must point to a struct")
	}
	if findIssues(elem) == nil {
		return fmt.Errorf("soap: destination must embed soap.Issues")
	}

	tmp := reflect.New(elem.Type())
	if err := decodeDocument(data, tmp); err != nil {
		return err
	}
	elem.Set(tmp.Elem())
	return nil
}

func decodeDocument(data []byte, dst reflect.Value) error {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var depth, count int
	rootDone := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			if !rootDone {
				return fmt.Errorf("soap: XML has no element")
			}
			return nil
		}
		if err != nil {
			return err
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if err := enter(&depth, &count); err != nil {
			return err
		}
		if rootDone {
			return fmt.Errorf("soap: extra element after the document root")
		}
		if err := decodeStruct(dec, start, dst.Elem(), start.Name.Local, &depth, &count, findIssues(dst.Elem())); err != nil {
			return err
		}
		rootDone = true
	}
}

func enter(depth, count *int) error {
	*count++
	if *count > MaxElements {
		return ErrTooManyElements
	}
	*depth++
	if *depth > MaxDepth {
		return ErrTooDeep
	}
	return nil
}

func leave(depth *int) error {
	*depth--
	if *depth < 0 {
		return fmt.Errorf("soap: unbalanced element depth")
	}
	return nil
}

func decodeStruct(dec *xml.Decoder, start xml.StartElement, dst reflect.Value, path string, depth, count *int, sink *Issues) error {
	fields, err := compile(dst.Type())
	if err != nil {
		return err
	}
	for _, attr := range start.Attr {
		fs, ok := fields.attrs[attr.Name.Local]
		if !ok {
			continue
		}
		target := dst.FieldByIndex(fs.index)
		if !target.CanSet() {
			return fmt.Errorf("soap: %s@%s is not settable", path, attr.Name.Local)
		}
		if err := applyScalar(target, fs.schema, attr.Value, path+"@"+attr.Name.Local, sink); err != nil {
			return err
		}
	}
	var text strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.CharData:
			text.Write(t)
		case xml.StartElement:
			if err := enter(depth, count); err != nil {
				return err
			}
			child := path + "/" + t.Name.Local
			fs, ok := fields.elems[t.Name.Local]
			if !ok {
				if err := skipElement(dec, depth, count); err != nil {
					return err
				}
				continue
			}
			target := dst.FieldByIndex(fs.index)
			if !target.CanSet() {
				return fmt.Errorf("soap: %s is not settable", child)
			}
			if target.Kind() == reflect.Slice {
				if err := decodeSliceItem(dec, t, target, fs, child, depth, count, sink); err != nil {
					return err
				}
				continue
			}
			if target.Kind() == reflect.Struct {
				if fs.schema != "" {
					return fmt.Errorf("soap: %s: struct field has schema type %s", child, fs.schema)
				}
				if err := decodeStruct(dec, t, target, child, depth, count, sink); err != nil {
					return err
				}
				continue
			}
			if err := decodeScalar(dec, target, fs.schema, child, depth, count, sink); err != nil {
				return err
			}
		case xml.EndElement:
			if err := leave(depth); err != nil {
				return err
			}
			return applySimpleContent(dst, fields, text.String(), path, sink)
		}
	}
}

// applySimpleContent stores the parent element's character data in a
// scalar field tagged Value. Whitespace alone does not replace a child
// element of that name.
func applySimpleContent(dst reflect.Value, fields compiled, raw, path string, sink *Issues) error {
	fs, ok := fields.elems["Value"]
	if !ok {
		return nil
	}
	text := strings.TrimSpace(raw)
	if text == "" {
		return nil
	}
	target := dst.FieldByIndex(fs.index)
	if !target.CanSet() {
		return fmt.Errorf("soap: %s/Value is not settable", path)
	}
	switch target.Kind() {
	case reflect.Struct, reflect.Slice, reflect.Pointer, reflect.Interface, reflect.Map:
		return nil
	}
	return applyScalar(target, fs.schema, text, path+"/Value", sink)
}

func decodeScalar(dec *xml.Decoder, field reflect.Value, schema, path string, depth, count *int, sink *Issues) error {
	var text strings.Builder
	sawChild := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.CharData:
			text.Write(t)
		case xml.StartElement:
			sawChild = true
			if err := enter(depth, count); err != nil {
				return err
			}
			if err := skipElement(dec, depth, count); err != nil {
				return err
			}
		case xml.EndElement:
			if err := leave(depth); err != nil {
				return err
			}
			raw := text.String()
			if sawChild {
				sink.add(path, schema, raw)
				return nil
			}
			return applyScalar(field, schema, raw, path, sink)
		}
	}
}

// skipElement consumes the element that the caller already counted.
func skipElement(dec *xml.Decoder, depth, count *int) error {
	target := *depth - 1
	for {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch tok.(type) {
		case xml.StartElement:
			if err := enter(depth, count); err != nil {
				return err
			}
		case xml.EndElement:
			if err := leave(depth); err != nil {
				return err
			}
			if *depth == target {
				return nil
			}
		}
	}
}

func applyScalar(field reflect.Value, schema, raw, path string, sink *Issues) error {
	ok, err := assignScalar(field, schema, raw)
	if err != nil {
		return fmt.Errorf("soap: %s: %w", path, err)
	}
	if !ok {
		sink.add(path, schema, raw)
	}
	return nil
}

func assignScalar(field reflect.Value, schema, raw string) (bool, error) {
	switch schema {
	case "xs:boolean", "xsd:boolean":
		if field.Kind() != reflect.Bool {
			return false, fmt.Errorf("%s requires a bool field", schema)
		}
		v, ok := parseXSBool(raw)
		if !ok {
			return false, nil
		}
		field.SetBool(v)
		return true, nil
	case "xs:string", "xsd:string", "xs:token", "xs:normalizedString", "xs:anyURI",
		"xs:NCName", "xs:QName", "xs:Name", "xs:ID", "xs:IDREF", "xs:language",
		"xs:anySimpleType", "xsd:anySimpleType", "xs:anyType", "xsd:anyType",
		"xs:duration", "xsd:duration", "xs:hexBinary", "xsd:hexBinary",
		"xs:base64Binary", "xsd:base64Binary":
		if field.Kind() != reflect.String {
			return false, fmt.Errorf("%s requires a string field", schema)
		}
		field.SetString(raw)
		return true, nil
	case "xs:int", "xsd:int", "xs:integer", "xs:long", "xs:short", "xs:byte",
		"xs:unsignedLong", "xs:unsignedInt", "xs:unsignedShort", "xs:unsignedByte",
		"xs:nonNegativeInteger", "xs:positiveInteger", "xs:negativeInteger",
		"xs:nonPositiveInteger":
		return assignInteger(field, raw)
	case "xs:float", "xsd:float", "xs:double", "xsd:double":
		return assignFloat(field, schema, raw)
	case "xs:dateTime", "xsd:dateTime", "xs:date", "xsd:date", "xs:time", "xsd:time":
		return assignTemporal(field, schema, raw)
	default:
		return false, fmt.Errorf("unsupported schema type %s", schema)
	}
}

func assignTemporal(field reflect.Value, schema, raw string) (bool, error) {
	if field.Kind() != reflect.String {
		return false, fmt.Errorf("%s requires a string field", schema)
	}
	text := strings.TrimSpace(raw)
	if !temporalText(schema, text) {
		return false, nil
	}
	field.SetString(text)
	return true, nil
}

func temporalText(schema, text string) bool {
	if text == "" || infinityText(text) {
		return false
	}
	for _, layout := range temporalLayouts(schema) {
		if _, err := time.Parse(layout, text); err == nil {
			return true
		}
	}
	return false
}

func infinityText(text string) bool {
	switch strings.ToLower(text) {
	case "inf", "+inf", "-inf", "infinity", "+infinity", "-infinity":
		return true
	default:
		return false
	}
}

func temporalLayouts(schema string) []string {
	switch schema {
	case "xs:dateTime", "xsd:dateTime":
		return []string{
			time.RFC3339Nano,
			"2006-01-02T15:04:05.999999999",
		}
	case "xs:date", "xsd:date":
		return []string{
			"2006-01-02Z07:00",
			"2006-01-02",
		}
	case "xs:time", "xsd:time":
		return []string{
			"15:04:05.999999999Z07:00",
			"15:04:05.999999999",
		}
	default:
		return nil
	}
}

func assignInteger(field reflect.Value, raw string) (bool, error) {
	switch field.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, ok := parseSigned(raw, field.Type().Bits())
		if !ok {
			return false, nil
		}
		field.SetInt(n)
		return true, nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, ok := parseUnsigned(raw, field.Type().Bits())
		if !ok {
			return false, nil
		}
		field.SetUint(n)
		return true, nil
	default:
		return false, fmt.Errorf("integer value requires an integer field")
	}
}

func assignFloat(field reflect.Value, schema, raw string) (bool, error) {
	var bits int
	switch field.Kind() {
	case reflect.Float32:
		bits = 32
	case reflect.Float64:
		bits = 64
	default:
		return false, fmt.Errorf("%s requires a float32 or float64 field", schema)
	}
	n, ok := parseFloat(raw, bits)
	if !ok {
		return false, nil
	}
	field.SetFloat(n)
	return true, nil
}

var issuesType = reflect.TypeOf(Issues{})

func findIssues(v reflect.Value) *Issues {
	if v.Kind() != reflect.Struct {
		return nil
	}
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.Anonymous && f.Type == issuesType {
			fv := v.Field(i)
			if !fv.CanAddr() {
				return nil
			}
			return fv.Addr().Interface().(*Issues)
		}
	}
	return nil
}

type fieldSpec struct {
	name   string
	attr   bool
	schema string
	index  []int
}

type compiled struct {
	attrs map[string]fieldSpec
	elems map[string]fieldSpec
}

func compile(t reflect.Type) (compiled, error) {
	if t.Kind() != reflect.Struct {
		return compiled{}, fmt.Errorf("soap: %s is not a struct", t)
	}
	out := compiled{
		attrs: map[string]fieldSpec{},
		elems: map[string]fieldSpec{},
	}
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		spec, ok, err := parseTag(sf)
		if err != nil {
			return compiled{}, err
		}
		if !ok {
			continue
		}
		spec.index = sf.Index
		dest := out.elems
		if spec.attr {
			dest = out.attrs
		}
		if _, exists := dest[spec.name]; exists {
			return compiled{}, fmt.Errorf("soap: duplicate soap name %q on %s", spec.name, t)
		}
		dest[spec.name] = spec
	}
	return out, nil
}

func parseTag(sf reflect.StructField) (fieldSpec, bool, error) {
	tag, has := sf.Tag.Lookup("soap")
	if !has || tag == "-" {
		return fieldSpec{}, false, nil
	}
	if sf.Anonymous {
		return fieldSpec{}, false, fmt.Errorf("soap: embedded field %s cannot have a soap tag", sf.Name)
	}
	if sf.PkgPath != "" {
		return fieldSpec{}, false, fmt.Errorf("soap: unexported field %s cannot have a soap tag", sf.Name)
	}
	base, err := baseType(sf.Type)
	if err != nil {
		return fieldSpec{}, false, fmt.Errorf("soap: field %s has %w", sf.Name, err)
	}

	parts := strings.Split(tag, ",")
	spec := fieldSpec{name: parts[0]}
	if spec.name == "" {
		spec.name = sf.Name
	}
	for _, opt := range parts[1:] {
		switch {
		case opt == "attr":
			spec.attr = true
		case strings.HasPrefix(opt, "xs:") || strings.HasPrefix(opt, "xsd:"):
			if spec.schema != "" {
				return fieldSpec{}, false, fmt.Errorf("soap: field %s has two schema types", sf.Name)
			}
			spec.schema = opt
		default:
			return fieldSpec{}, false, fmt.Errorf("soap: unknown tag option %q on %s", opt, sf.Name)
		}
	}
	if spec.schema == "" && base.Kind() != reflect.Struct {
		spec.schema = inferSchema(base.Kind())
		if spec.schema == "" {
			return fieldSpec{}, false, fmt.Errorf("soap: field %s has no schema type", sf.Name)
		}
	}
	if spec.attr && base.Kind() == reflect.Struct {
		return fieldSpec{}, false, fmt.Errorf("soap: attribute field %s cannot be a struct", sf.Name)
	}
	if spec.attr && sf.Type.Kind() == reflect.Slice {
		return fieldSpec{}, false, fmt.Errorf("soap: attribute field %s cannot be a slice", sf.Name)
	}
	return spec, true, nil
}

// baseType is the type stored in a field. A slice field stores its element.
func baseType(t reflect.Type) (reflect.Type, error) {
	if t.Kind() == reflect.Slice {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Struct, reflect.Bool, reflect.String,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return t, nil
	default:
		return nil, fmt.Errorf("unsupported kind %s", t.Kind())
	}
}

// decodeSliceItem appends one occurrence of a repeated element.
// A malformed scalar item is reported and not appended, so a zero is
// not stored as if the camera sent that value.
func decodeSliceItem(dec *xml.Decoder, start xml.StartElement, slice reflect.Value, fs fieldSpec, path string, depth, count *int, sink *Issues) error {
	elemType := slice.Type().Elem()
	elem := reflect.New(elemType).Elem()
	if elemType.Kind() == reflect.Struct {
		if fs.schema != "" {
			return fmt.Errorf("soap: %s: struct field has schema type %s", path, fs.schema)
		}
		if err := decodeStruct(dec, start, elem, path, depth, count, sink); err != nil {
			return err
		}
		slice.Set(reflect.Append(slice, elem))
		return nil
	}
	before := 0
	if sink != nil {
		before = len(sink.list)
	}
	if err := decodeScalar(dec, elem, fs.schema, path, depth, count, sink); err != nil {
		return err
	}
	if sink != nil && len(sink.list) > before {
		return nil
	}
	slice.Set(reflect.Append(slice, elem))
	return nil
}

func inferSchema(k reflect.Kind) string {
	switch k {
	case reflect.Bool:
		return "xs:boolean"
	case reflect.String:
		return "xs:string"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "xs:int"
	default:
		return ""
	}
}
