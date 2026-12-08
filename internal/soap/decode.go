package soap

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"reflect"
	"strings"
	"sync"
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
// elements and attributes are ignored, unless the struct has a field of
// type Any tagged `soap:",any"`, which keeps them. A value that fits the
// Go field is kept even when an XSD facet would reject it.
//
// A field tagged `soap:",chardata,xs:string"` receives the character data
// of its parent element. That is simple content, such as wsa:Address and
// wsnt:Topic. A child element named Value is an ordinary element.
//
// A pointer field is set only when its element or attribute is present
// and, for a scalar, parses.
//
// Input that is not valid UTF-8 is read as ISO-8859-1 when the document
// declares that family of charsets, and otherwise with each invalid byte
// replaced by U+FFFD. Any declared charset is accepted.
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

	return decodeScoped(toUTF8(data, ""), dst, nil)
}

// decoder walks one document. depth and count enforce the caps. data is
// the input, used to copy xs:any content as written.
type decoder struct {
	dec   *xml.Decoder
	data  []byte
	depth int
	count int
	sink  *Issues
}

func newXMLDecoder(data []byte) *xml.Decoder {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.CharsetReader = identityCharset
	return dec
}

func (d *decoder) enter() error {
	d.count++
	if d.count > MaxElements {
		return ErrTooManyElements
	}
	d.depth++
	if d.depth > MaxDepth {
		return ErrTooDeep
	}
	return nil
}

func (d *decoder) leave() error {
	d.depth--
	if d.depth < 0 {
		return fmt.Errorf("soap: unbalanced element depth")
	}
	return nil
}

// settle returns the value a field stores into. A pointer field gets a
// new value only when set is true; otherwise the pointer stays as it is
// and the returned value is a scratch copy.
func settle(field reflect.Value) reflect.Value {
	for field.Kind() == reflect.Pointer {
		if field.IsNil() {
			field.Set(reflect.New(field.Type().Elem()))
		}
		field = field.Elem()
	}
	return field
}

func (d *decoder) decodeStruct(start xml.StartElement, dst reflect.Value, path string, scope nsScope) error {
	fields, err := compile(dst.Type())
	if err != nil {
		return err
	}
	for _, attr := range start.Attr {
		if _, ok := declaredPrefix(attr); ok {
			continue
		}
		fs, ok := fields.attrs[attr.Name.Local]
		if !ok {
			continue
		}
		target := dst.FieldByIndex(fs.index)
		if !target.CanSet() {
			return fmt.Errorf("soap: %s@%s is not settable", path, attr.Name.Local)
		}
		if err := applyScalar(target, fs.schema, attr.Value, path+"@"+attr.Name.Local, d.sink); err != nil {
			return err
		}
	}
	var text strings.Builder
	for {
		off := int(d.dec.InputOffset())
		tok, err := d.dec.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.CharData:
			text.Write(t)
		case xml.StartElement:
			if err := d.enter(); err != nil {
				return err
			}
			child := path + "/" + t.Name.Local
			inner := scope.push(t.Attr)
			fs, ok := fields.elems[t.Name.Local]
			if !ok {
				if fields.anyField == nil {
					if err := d.skip(); err != nil {
						return err
					}
					continue
				}
				if err := d.skip(); err != nil {
					return err
				}
				end := int(d.dec.InputOffset())
				target := dst.FieldByIndex(fields.anyField.index)
				held := target.Addr().Interface().(*Any)
				held.XML += standalone(string(d.data[off:end]), t, scope)
				continue
			}
			target := dst.FieldByIndex(fs.index)
			if !target.CanSet() {
				return fmt.Errorf("soap: %s is not settable", child)
			}
			if target.Kind() == reflect.Slice {
				if err := d.decodeSliceItem(t, target, fs, child, inner); err != nil {
					return err
				}
				continue
			}
			if fs.structLike {
				if fs.schema != "" {
					return fmt.Errorf("soap: %s: struct field has schema type %s", child, fs.schema)
				}
				if err := d.decodeStruct(t, settle(target), child, inner); err != nil {
					return err
				}
				continue
			}
			if err := d.decodeScalar(target, fs.schema, child); err != nil {
				return err
			}
		case xml.EndElement:
			if err := d.leave(); err != nil {
				return err
			}
			return applySimpleContent(dst, fields, text.String(), path, d.sink)
		}
	}
}

// applySimpleContent stores the parent element's character data in the
// field tagged chardata. Whitespace alone does not set it.
func applySimpleContent(dst reflect.Value, fields compiled, raw, path string, sink *Issues) error {
	fs := fields.text
	if fs == nil {
		return nil
	}
	text := strings.TrimSpace(raw)
	if text == "" {
		return nil
	}
	target := dst.FieldByIndex(fs.index)
	if !target.CanSet() {
		return fmt.Errorf("soap: %s text is not settable", path)
	}
	return applyScalar(target, fs.schema, text, path, sink)
}

func (d *decoder) decodeScalar(field reflect.Value, schema, path string) error {
	var text strings.Builder
	sawChild := false
	for {
		tok, err := d.dec.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.CharData:
			text.Write(t)
		case xml.StartElement:
			sawChild = true
			if err := d.enter(); err != nil {
				return err
			}
			if err := d.skip(); err != nil {
				return err
			}
		case xml.EndElement:
			if err := d.leave(); err != nil {
				return err
			}
			raw := text.String()
			if sawChild {
				d.sink.add(path, schema, raw)
				return nil
			}
			return applyScalar(field, schema, raw, path, d.sink)
		}
	}
}

// skip consumes the element that the caller already counted.
func (d *decoder) skip() error {
	target := d.depth - 1
	for {
		tok, err := d.dec.Token()
		if err != nil {
			return err
		}
		switch tok.(type) {
		case xml.StartElement:
			if err := d.enter(); err != nil {
				return err
			}
		case xml.EndElement:
			if err := d.leave(); err != nil {
				return err
			}
			if d.depth == target {
				return nil
			}
		}
	}
}

// applyScalar parses raw into field. A pointer field is set only when the
// value parses, so a malformed field stays nil.
func applyScalar(field reflect.Value, schema, raw, path string, sink *Issues) error {
	if field.Kind() == reflect.Pointer {
		tmp := reflect.New(field.Type().Elem())
		ok, err := assignScalar(tmp.Elem(), schema, raw)
		if err != nil {
			return fmt.Errorf("soap: %s: %w", path, err)
		}
		if !ok {
			sink.add(path, schema, raw)
			return nil
		}
		field.Set(tmp)
		return nil
	}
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
	name       string
	attr       bool
	chardata   bool
	any        bool
	schema     string
	index      []int
	structLike bool
	// ns is the namespace URI of the element, from the ns= option.
	// hasNS is false when the tag has no ns option; the element then
	// takes the namespace of its parent.
	ns    string
	hasNS bool
}

type compiled struct {
	attrs    map[string]fieldSpec
	elems    map[string]fieldSpec
	order    []fieldSpec
	text     *fieldSpec
	anyField *fieldSpec
}

var compileCache sync.Map // reflect.Type -> compiledResult

type compiledResult struct {
	c   compiled
	err error
}

func compile(t reflect.Type) (compiled, error) {
	if v, ok := compileCache.Load(t); ok {
		r := v.(compiledResult)
		return r.c, r.err
	}
	c, err := compileType(t)
	compileCache.Store(t, compiledResult{c: c, err: err})
	return c, err
}

func compileType(t reflect.Type) (compiled, error) {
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
		switch {
		case spec.chardata:
			if out.text != nil {
				return compiled{}, fmt.Errorf("soap: two chardata fields on %s", t)
			}
			s := spec
			out.text = &s
			out.order = append(out.order, spec)
			continue
		case spec.any:
			if out.anyField != nil {
				return compiled{}, fmt.Errorf("soap: two any fields on %s", t)
			}
			s := spec
			out.anyField = &s
			out.order = append(out.order, spec)
			continue
		}
		dest := out.elems
		if spec.attr {
			dest = out.attrs
		}
		if _, exists := dest[spec.name]; exists {
			return compiled{}, fmt.Errorf("soap: duplicate soap name %q on %s", spec.name, t)
		}
		dest[spec.name] = spec
		out.order = append(out.order, spec)
	}
	return out, nil
}

var anyType = reflect.TypeOf(Any{})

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
	for _, opt := range parts[1:] {
		switch {
		case opt == "attr":
			spec.attr = true
		case opt == "chardata":
			spec.chardata = true
		case opt == "any":
			spec.any = true
		case strings.HasPrefix(opt, "ns="):
			spec.hasNS = true
			spec.ns = namespaceOption(strings.TrimPrefix(opt, "ns="))
		case strings.HasPrefix(opt, "xs:") || strings.HasPrefix(opt, "xsd:"):
			if spec.schema != "" {
				return fieldSpec{}, false, fmt.Errorf("soap: field %s has two schema types", sf.Name)
			}
			spec.schema = opt
		default:
			return fieldSpec{}, false, fmt.Errorf("soap: unknown tag option %q on %s", opt, sf.Name)
		}
	}
	if spec.any {
		if sf.Type != anyType {
			return fieldSpec{}, false, fmt.Errorf("soap: any field %s must have type soap.Any", sf.Name)
		}
		return spec, true, nil
	}
	if spec.name == "" && !spec.chardata {
		spec.name = sf.Name
	}
	spec.structLike = base.Kind() == reflect.Struct
	if spec.schema == "" && !spec.structLike {
		spec.schema = inferSchema(base.Kind())
		if spec.schema == "" {
			return fieldSpec{}, false, fmt.Errorf("soap: field %s has no schema type", sf.Name)
		}
	}
	if (spec.attr || spec.chardata) && spec.structLike {
		return fieldSpec{}, false, fmt.Errorf("soap: attribute or chardata field %s cannot be a struct", sf.Name)
	}
	if (spec.attr || spec.chardata) && sf.Type.Kind() == reflect.Slice {
		return fieldSpec{}, false, fmt.Errorf("soap: attribute or chardata field %s cannot be a slice", sf.Name)
	}
	return spec, true, nil
}

// namespaceOption reads the value of an ns= tag option. A known prefix,
// such as tt, stands for its namespace URI. An empty value is no
// namespace. Anything else is the URI itself.
func namespaceOption(v string) string {
	if uri, ok := prefixNamespace[v]; ok {
		return uri
	}
	return v
}

// baseType is the type stored in a field. A slice field stores its
// element, and a pointer field stores what it points to.
func baseType(t reflect.Type) (reflect.Type, error) {
	if t.Kind() == reflect.Slice {
		t = t.Elem()
	}
	if t.Kind() == reflect.Pointer {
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
func (d *decoder) decodeSliceItem(start xml.StartElement, slice reflect.Value, fs fieldSpec, path string, scope nsScope) error {
	elemType := slice.Type().Elem()
	holder := reflect.New(elemType).Elem()
	if fs.structLike {
		if fs.schema != "" {
			return fmt.Errorf("soap: %s: struct field has schema type %s", path, fs.schema)
		}
		if err := d.decodeStruct(start, settle(holder), path, scope); err != nil {
			return err
		}
		slice.Set(reflect.Append(slice, holder))
		return nil
	}
	before := 0
	if d.sink != nil {
		before = len(d.sink.list)
	}
	if err := d.decodeScalar(holder, fs.schema, path); err != nil {
		return err
	}
	if d.sink != nil && len(d.sink.list) > before {
		return nil
	}
	if holder.Kind() == reflect.Pointer && holder.IsNil() {
		return nil
	}
	slice.Set(reflect.Append(slice, holder))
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
