package main

import (
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	soapImport   = "github.com/deepch/onvif/internal/soap"
	schemaImport = "github.com/deepch/onvif/schema"
)

type goField struct {
	name string
	xml  string
	attr bool
	expr string
	tag  string
	doc  string
	imp  string
}

type walked struct {
	fields  []goField
	any     bool
	anyAttr bool
}

type ref struct {
	expr       string
	schema     string
	structLike bool
	open       bool
	imp        string
}

type builtFile struct {
	pkg     string
	path    string
	comment string
	imps    map[string]struct{}
	body    strings.Builder
}

func (b *builtFile) add(frag string, imps ...string) {
	b.body.WriteString(frag)
	for _, imp := range imps {
		if imp != "" {
			b.imps[imp] = struct{}{}
		}
	}
}

type generator struct {
	cat        *catalog
	root       string
	svcNS      map[string]string // package -> targetNamespace
	nsPkg      map[string]string // targetNamespace -> package (services only)
	prefix     map[string]string
	taken      map[string]map[string]bool
	goName     map[string]string
	emitted    map[string]bool
	stack      map[string]bool
	walking    map[string]bool
	cache      map[string]walked
	files      map[string]*builtFile
	issuesOn   map[string]bool
	elemRef    map[string]bool
	simpleMemo map[*node]simpleInfo
	nsPrefix   map[string]string // namespace URI -> tag prefix
	prefixNS   map[string]string // tag prefix -> namespace URI
}

type simpleInfo struct {
	goType  string
	schema  string
	comment string
}

func newGenerator(root string, cat *catalog, services []serviceSpec) *generator {
	g := &generator{
		cat:        cat,
		root:       root,
		svcNS:      map[string]string{},
		nsPkg:      map[string]string{},
		prefix:     defaultPrefixes(),
		taken:      map[string]map[string]bool{},
		goName:     map[string]string{},
		emitted:    map[string]bool{},
		stack:      map[string]bool{},
		walking:    map[string]bool{},
		cache:      map[string]walked{},
		files:      map[string]*builtFile{},
		issuesOn:   map[string]bool{},
		elemRef:    map[string]bool{},
		simpleMemo: map[*node]simpleInfo{},
		nsPrefix:   map[string]string{},
		prefixNS:   map[string]string{},
	}
	for _, s := range services {
		g.svcNS[s.pkg] = s.ns
		g.nsPkg[s.ns] = s.pkg
	}
	return g
}

func defaultPrefixes() map[string]string {
	return map[string]string{
		"http://docs.oasis-open.org/wsn/b-2":             "Wsnt",
		"http://docs.oasis-open.org/wsn/t-1":             "Wstop",
		"http://docs.oasis-open.org/wsn/bw-2":            "Wsntw",
		"http://docs.oasis-open.org/wsrf/bf-2":           "Wsrfbf",
		"http://docs.oasis-open.org/wsrf/r-2":            "Wsrfr",
		"http://docs.oasis-open.org/wsrf/rw-2":           "Wsrfrw",
		"http://www.w3.org/2005/05/xmlmime":              "Xmime",
		"http://www.w3.org/2005/08/addressing":           "Wsa",
		"http://www.w3.org/2004/08/xop/include":          "Xop",
		"http://www.w3.org/2003/05/soap-envelope":        "Soap",
		"http://www.onvif.org/ver10/pacs":                "Pacs",
		"http://www.onvif.org/ver20/analytics/humanface": "Face",
		"http://www.onvif.org/ver20/analytics/humanbody": "Body",
		"http://www.w3.org/XML/1998/namespace":           "Xml",
	}
}

func (g *generator) pkgOf(ns string) string {
	if ns == ttNS {
		return "schema"
	}
	if p, ok := g.nsPkg[ns]; ok {
		return p
	}
	return "schema"
}

func (g *generator) file(pkg string) *builtFile {
	if f, ok := g.files[pkg]; ok {
		return f
	}
	path := filepath.Join(g.root, "schema", "types.go")
	comment := ""
	if pkg != "schema" {
		path = filepath.Join(g.root, "svc", pkg, pkg+".go")
		ns := g.svcNS[pkg]
		comment = serviceComment(pkg, ns)
	}
	f := &builtFile{
		pkg:     pkg,
		path:    path,
		comment: comment,
		imps:    map[string]struct{}{},
	}
	g.files[pkg] = f
	return f
}

func serviceComment(pkg, ns string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "// Package %s is the generated binding for the ONVIF service\n", pkg)
	fmt.Fprintf(&b, "// %s.\n", ns)
	b.WriteString("// Each operation is one function. The function takes a context,\n")
	b.WriteString("// a soap.Caller, and the request value, and returns the response\n")
	b.WriteString("// pointer and an error. It passes the SOAP action and an empty\n")
	b.WriteString("// endpoint and does not open a connection.\n")
	if pkg == "event" {
		b.WriteString("// The imported notification portType lives in this package.\n")
	}
	return b.String()
}

func (g *generator) reserve(pkg, name string) {
	if g.taken[pkg] == nil {
		g.taken[pkg] = map[string]bool{}
	}
	g.taken[pkg][name] = true
}

func (g *generator) unique(pkg, name string) string {
	if name == "" {
		name = "X"
	}
	if g.taken[pkg] == nil {
		g.taken[pkg] = map[string]bool{}
	}
	if !g.taken[pkg][name] {
		g.taken[pkg][name] = true
		return name
	}
	for _, suf := range []string{"Request", "Type", "Element"} {
		cand := name + suf
		if !g.taken[pkg][cand] {
			g.taken[pkg][cand] = true
			return cand
		}
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s%d", name, i)
		if !g.taken[pkg][cand] {
			g.taken[pkg][cand] = true
			return cand
		}
	}
}

func (g *generator) qualify(owner, name, inPkg string) (string, string) {
	if owner == inPkg {
		return name, ""
	}
	if inPkg == "schema" && owner != "schema" {
		return "", fmt.Sprintf("schema type cannot depend on service package %s (%s)", owner, name)
	}
	if owner == "schema" {
		return "schema." + name, schemaImport
	}
	return owner + "." + name, "github.com/deepch/onvif/svc/" + owner
}

func (g *generator) typeName(ns, local string) string {
	key := "type " + ns + " " + local
	if n, ok := g.goName[key]; ok {
		return n
	}
	base := exportIdent(local)
	if ns != ttNS && g.nsPkg[ns] == "" {
		base = g.prefixOf(ns) + base
	}
	name := g.unique(g.pkgOf(ns), base)
	g.goName[key] = name
	return name
}

func (g *generator) elementName(ns, local string) string {
	key := "elem " + ns + " " + local
	if n, ok := g.goName[key]; ok {
		return n
	}
	base := exportIdent(local)
	if ns != ttNS && g.nsPkg[ns] == "" {
		base = g.prefixOf(ns) + base
	}
	name := g.unique(g.pkgOf(ns), base)
	g.goName[key] = name
	return name
}

func (g *generator) prefixOf(ns string) string {
	if p, ok := g.prefix[ns]; ok && p != "" {
		return p
	}
	trim := strings.TrimRight(ns, "/")
	if i := strings.LastIndex(trim, "/"); i >= 0 {
		trim = trim[i+1:]
	}
	p := exportIdent(trim)
	if p == "" {
		p = "Ns"
	}
	g.prefix[ns] = p
	return p
}

func (g *generator) ensureType(ns, local string) error {
	if ns == xsNS {
		return nil
	}
	n := g.cat.lookupType(ns, local)
	if n == nil {
		return fmt.Errorf("type %s:%s is not in the pinned schemas", ns, local)
	}
	key := "type " + ns + " " + local
	if g.emitted[key] || g.stack[key] {
		return nil
	}
	g.stack[key] = true
	name := g.typeName(ns, local)
	if n.local == "simpleType" {
		g.stack[key] = false
		return g.emitSimple(n, ns, local, name)
	}
	w, err := g.walkType(n, ns, local, g.pkgOf(ns), name)
	g.stack[key] = false
	if err != nil {
		return err
	}
	g.emitted[key] = true
	doc := joinDoc(docOf(n), walkedNote(w))
	frag, imps := renderStruct(name, doc, finish(w), false)
	g.file(g.pkgOf(ns)).add(frag, imps...)
	return nil
}

func (g *generator) emitSimple(n *node, ns, local, name string) error {
	key := "type " + ns + " " + local
	if g.emitted[key] {
		return nil
	}
	g.emitted[key] = true
	info, err := g.underlying(n, map[*node]bool{})
	if err != nil {
		return err
	}
	doc := joinDoc(docOf(n), info.comment)
	var b strings.Builder
	writeDoc(&b, doc)
	fmt.Fprintf(&b, "type %s %s\n\n", name, info.goType)
	g.file(g.pkgOf(ns)).add(b.String())
	return nil
}

func (g *generator) ensureElement(ns, local string) (ref, error) {
	el := g.cat.lookupElement(ns, local)
	if el == nil {
		return ref{}, fmt.Errorf("element %s:%s is not in the pinned schemas", ns, local)
	}
	if typ := el.attr("type"); typ != "" {
		return g.refQName(el, typ, g.pkgOf(ns))
	}
	if st := el.child(xsNS, "simpleType"); st != nil {
		info, err := g.underlying(st, map[*node]bool{})
		if err != nil {
			return ref{}, err
		}
		return ref{expr: info.goType, schema: info.schema}, nil
	}
	ct := el.child(xsNS, "complexType")
	if ct == nil {
		return ref{expr: "string", schema: "xs:anyType"}, nil
	}
	key := "elem " + ns + " " + local
	owner := g.pkgOf(ns)
	name := g.elementName(ns, local)
	if g.stack[key] {
		return ref{expr: name, structLike: true, open: true}, nil
	}
	if !g.emitted[key] {
		g.stack[key] = true
		w, err := g.walkComplex(ct, owner, name)
		g.stack[key] = false
		if err != nil {
			return ref{}, fmt.Errorf("element %s:%s: %w", ns, local, err)
		}
		g.emitted[key] = true
		doc := joinDoc(docOf(el), walkedNote(w))
		issues := g.issuesOn[ns+" "+local]
		if issues {
			doc = joinDoc(doc, "Response value.")
		}
		frag, imps := renderStruct(name, doc, finish(w), issues)
		g.file(owner).add(frag, imps...)
	}
	return ref{expr: name, structLike: true}, nil
}

func (g *generator) refQName(at *node, qname, inPkg string) (ref, error) {
	ns, local, err := at.resolve(qname)
	if err != nil {
		return ref{}, err
	}
	return g.refNS(ns, local, inPkg)
}

func (g *generator) refNS(ns, local, inPkg string) (ref, error) {
	if ns == xsNS || ns == "" && isBuiltinName(local) {
		if ns == "" {
			ns = xsNS
		}
		return builtinRef(local), nil
	}
	key := "type " + ns + " " + local
	if g.stack[key] {
		name := g.typeName(ns, local)
		expr, impOrErr := g.qualify(g.pkgOf(ns), name, inPkg)
		if strings.HasPrefix(impOrErr, "schema type cannot") {
			return ref{}, fmt.Errorf("%s", impOrErr)
		}
		return ref{expr: expr, structLike: true, open: true, imp: impOrErr}, nil
	}
	n := g.cat.lookupType(ns, local)
	if n == nil {
		return ref{}, fmt.Errorf("type %s:%s is not in the pinned schemas", ns, local)
	}
	if err := g.ensureType(ns, local); err != nil {
		return ref{}, err
	}
	name := g.typeName(ns, local)
	expr, impOrErr := g.qualify(g.pkgOf(ns), name, inPkg)
	if strings.HasPrefix(impOrErr, "schema type cannot") {
		return ref{}, fmt.Errorf("%s", impOrErr)
	}
	if n.local == "simpleType" {
		info, err := g.underlying(n, map[*node]bool{})
		if err != nil {
			return ref{}, err
		}
		return ref{expr: expr, schema: info.schema, imp: impOrErr}, nil
	}
	return ref{expr: expr, structLike: true, imp: impOrErr}, nil
}

func (g *generator) walkType(n *node, ns, local, inPkg, parent string) (walked, error) {
	ck := ns + " " + local + "\n" + inPkg
	if w, ok := g.cache[ck]; ok {
		return w, nil
	}
	if g.walking[ck] {
		return walked{}, fmt.Errorf("cycle in %s:%s", ns, local)
	}
	g.walking[ck] = true
	w, err := g.walkComplex(n, inPkg, parent)
	g.walking[ck] = false
	if err != nil {
		return walked{}, err
	}
	g.cache[ck] = w
	return w, nil
}

func (g *generator) walkComplex(n *node, inPkg, parent string) (walked, error) {
	mixed := n.attr("mixed") == "true"
	if sc := n.child(xsNS, "simpleContent"); sc != nil {
		der := sc.child(xsNS, "extension")
		if der == nil {
			der = sc.child(xsNS, "restriction")
		}
		if der == nil {
			return walked{}, fmt.Errorf("%s: simpleContent without derivation", n.file)
		}
		return g.walkSimpleDer(der, inPkg, parent)
	}
	if cc := n.child(xsNS, "complexContent"); cc != nil {
		if cc.attr("mixed") == "true" {
			mixed = true
		}
		if ext := cc.child(xsNS, "extension"); ext != nil {
			return g.walkExtension(ext, inPkg, parent, mixed)
		}
		if rest := cc.child(xsNS, "restriction"); rest != nil {
			return g.walkRestriction(rest, inPkg, parent, mixed)
		}
		return walked{}, fmt.Errorf("%s: complexContent without derivation", n.file)
	}
	w, err := g.particles(n, inPkg, parent, false, false)
	if err != nil {
		return walked{}, err
	}
	if mixed {
		w.fields = append([]goField{mixedField()}, w.fields...)
	}
	return w, nil
}

func mixedField() goField {
	return textField("string", "xs:string", "Mixed content.", "")
}

// anyField keeps the elements an xs:any wildcard admits.
func anyField() goField {
	return goField{
		name: "Any",
		xml:  "",
		expr: "soap.Any",
		tag:  ",any",
		doc:  "Elements the schema wildcard admits, kept as XML.",
		imp:  soapImport,
	}
}

// finish appends the wildcard field when the walked type admits extra
// elements.
func finish(w walked) []goField {
	if !w.any {
		return w.fields
	}
	for _, f := range w.fields {
		if f.tag == ",any" {
			return w.fields
		}
	}
	return append(append([]goField{}, w.fields...), anyField())
}

func (g *generator) walkSimpleDer(der *node, inPkg, parent string) (walked, error) {
	var w walked
	if base := der.attr("base"); base != "" {
		ns, local, err := der.resolve(base)
		if err != nil {
			return walked{}, err
		}
		if bn := g.cat.lookupType(ns, local); ns != xsNS && bn != nil && bn.local == "complexType" {
			// A complex type with simple content: inherit its text and
			// attributes.
			bw, err := g.walkType(bn, ns, local, inPkg, g.typeName(ns, local))
			if err != nil {
				return walked{}, err
			}
			w.fields = append(w.fields, bw.fields...)
			w.anyAttr = bw.anyAttr
		} else {
			r, err := g.refQName(der, base, inPkg)
			if err != nil {
				return walked{}, err
			}
			w.fields = append(w.fields, textField(r.expr, r.schema, "Simple content.", r.imp))
		}
	} else if st := der.child(xsNS, "simpleType"); st != nil {
		info, err := g.underlying(st, map[*node]bool{})
		if err != nil {
			return walked{}, err
		}
		w.fields = append(w.fields, textField(info.goType, info.schema, "Simple content.", ""))
	}
	attrs, err := g.particles(der, inPkg, parent, false, false)
	if err != nil {
		return walked{}, err
	}
	w.fields = mergeFields(w.fields, attrs.fields)
	w.anyAttr = w.anyAttr || attrs.anyAttr
	return w, nil
}

// textField is the character data of an element with simple or mixed
// content. The decoder and encoder read it from the chardata tag option.
func textField(expr, schema, doc, imp string) goField {
	if schema == "" {
		schema = "xs:string"
	}
	return goField{
		name: "Value",
		xml:  "",
		expr: expr,
		tag:  ",chardata," + schema,
		doc:  doc,
		imp:  imp,
	}
}

func (g *generator) walkExtension(ext *node, inPkg, parent string, mixed bool) (walked, error) {
	var w walked
	if base := ext.attr("base"); base != "" {
		ns, local, err := ext.resolve(base)
		if err != nil {
			return walked{}, err
		}
		if ns != xsNS {
			n := g.cat.lookupType(ns, local)
			if n == nil {
				return walked{}, fmt.Errorf("%s: base %s:%s is not pinned", ext.file, ns, local)
			}
			if n.local == "simpleType" {
				r, err := g.refNS(ns, local, inPkg)
				if err != nil {
					return walked{}, err
				}
				w.fields = append(w.fields, textField(r.expr, r.schema, "Simple content.", r.imp))
			} else {
				baseName := g.typeName(ns, local)
				bw, err := g.walkType(n, ns, local, inPkg, baseName)
				if err != nil {
					return walked{}, err
				}
				w = bw
				if err := g.ensureType(ns, local); err != nil {
					return walked{}, err
				}
			}
		}
	}
	own, err := g.particles(ext, inPkg, parent, false, false)
	if err != nil {
		return walked{}, err
	}
	w.fields = mergeFields(w.fields, own.fields)
	w.any = w.any || own.any
	w.anyAttr = w.anyAttr || own.anyAttr
	if mixed {
		w.fields = append([]goField{mixedField()}, w.fields...)
	}
	return w, nil
}

func (g *generator) walkRestriction(rest *node, inPkg, parent string, mixed bool) (walked, error) {
	own, err := g.particles(rest, inPkg, parent, false, false)
	if err != nil {
		return walked{}, err
	}
	if len(own.fields) == 0 && !own.any && !own.anyAttr {
		if base := rest.attr("base"); base != "" {
			ns, local, err := rest.resolve(base)
			if err != nil {
				return walked{}, err
			}
			if ns != xsNS {
				n := g.cat.lookupType(ns, local)
				if n != nil && n.local == "complexType" {
					return g.walkType(n, ns, local, inPkg, g.typeName(ns, local))
				}
			}
		}
	}
	if mixed {
		own.fields = append([]goField{mixedField()}, own.fields...)
	}
	return own, nil
}

func (g *generator) particles(n *node, inPkg, parent string, parentRepeat, parentOpt bool) (walked, error) {
	var w walked
	for _, c := range n.kids {
		if c.space != xsNS {
			continue
		}
		switch c.local {
		case "sequence", "all", "choice":
			inner, err := g.particles(c, inPkg, parent, parentRepeat || repeats(c, false), parentOpt || c.local == "choice" || c.attr("minOccurs") == "0")
			if err != nil {
				return walked{}, err
			}
			if c.local == "choice" {
				for i := range inner.fields {
					inner.fields[i].doc = joinDoc(inner.fields[i].doc, "Choice.")
				}
			}
			w.fields = append(w.fields, inner.fields...)
			w.any = w.any || inner.any
			w.anyAttr = w.anyAttr || inner.anyAttr
		case "element":
			f, err := g.elementField(c, inPkg, parent, parentRepeat, parentOpt)
			if err != nil {
				return walked{}, err
			}
			w.fields = append(w.fields, f)
		case "attribute":
			f, ok, err := g.attributeField(c, inPkg, parent)
			if err != nil {
				return walked{}, err
			}
			if ok {
				w.fields = append(w.fields, f)
			}
		case "any":
			w.any = true
		case "anyAttribute":
			w.anyAttr = true
		case "group":
			if ref := c.attr("ref"); ref != "" {
				ns, local, err := c.resolve(ref)
				if err != nil {
					return walked{}, err
				}
				gr := g.cat.groups[ns][local]
				if gr == nil {
					return walked{}, fmt.Errorf("%s: group %s:%s is not pinned", c.file, ns, local)
				}
				inner, err := g.particles(gr, inPkg, parent, parentRepeat || repeats(c, false), parentOpt || c.attr("minOccurs") == "0")
				if err != nil {
					return walked{}, err
				}
				w.fields = append(w.fields, inner.fields...)
				w.any = w.any || inner.any
			}
		case "attributeGroup":
			if ref := c.attr("ref"); ref != "" {
				ns, local, err := c.resolve(ref)
				if err != nil {
					return walked{}, err
				}
				gr := g.cat.attrGroups[ns][local]
				if gr == nil {
					return walked{}, fmt.Errorf("%s: attribute group %s:%s is not pinned", c.file, ns, local)
				}
				inner, err := g.particles(gr, inPkg, parent, false, false)
				if err != nil {
					return walked{}, err
				}
				w.fields = append(w.fields, inner.fields...)
			}
		}
	}
	return w, nil
}

func (g *generator) elementField(el *node, inPkg, parent string, parentRepeat, parentOpt bool) (goField, error) {
	slice := repeats(el, parentRepeat)
	optional := el.attr("minOccurs") == "0" || parentOpt
	nillable := el.attr("nillable") == "true" || el.attr("nillable") == "1"
	var r ref
	var xmlName string
	var elemNS string
	localElem := true
	var err error
	if refName := el.attr("ref"); refName != "" {
		localElem = false
		ns, local, e := el.resolve(refName)
		if e != nil {
			return goField{}, e
		}
		xmlName = local
		elemNS = ns
		r, err = g.elementRef(ns, local, inPkg)
		if err != nil {
			return goField{}, err
		}
	} else {
		xmlName = el.attr("name")
		if typ := el.attr("type"); typ != "" {
			r, err = g.refQName(el, typ, inPkg)
		} else if st := el.child(xsNS, "simpleType"); st != nil {
			info, e := g.underlying(st, map[*node]bool{})
			if e != nil {
				return goField{}, e
			}
			r = ref{expr: info.goType, schema: info.schema}
		} else if ct := el.child(xsNS, "complexType"); ct != nil {
			r, err = g.anonComplex(ct, inPkg, parent, xmlName)
		} else {
			r = ref{expr: "string", schema: "xs:anyType"}
		}
		if err != nil {
			return goField{}, err
		}
	}
	expr := strings.TrimPrefix(r.expr, "*")
	structLike := r.structLike
	schema := r.schema
	switch {
	case slice:
		expr = "[]" + expr
		if structLike {
			schema = ""
		}
	case optional, r.open && structLike, strings.HasPrefix(r.expr, "*"):
		// An optional element is a pointer, so a set zero is sent and an
		// unset field is omitted. A recursive reference is a pointer too.
		expr = "*" + expr
	}
	form := ""
	if localElem {
		form = el.attr("form")
		if form == "" {
			form = el.elemForm
		}
		if form == "" {
			form = "unqualified"
		}
		if form == "qualified" {
			elemNS = el.targetNS
		}
	}
	doc := formDoc(localElem, form, optional, nillable)
	tag := tagFor(xmlName, schema, false, structLike) + ",ns=" + g.prefixFor(elemNS)
	return goField{
		name: exportIdent(xmlName),
		xml:  xmlName,
		expr: expr,
		tag:  tag,
		doc:  doc,
		imp:  r.imp,
	}, nil
}

// prefixFor returns the tag prefix that stands for namespace ns. The
// empty namespace is the empty prefix. The table is written to
// internal/soap so the encoder can read it.
func (g *generator) prefixFor(ns string) string {
	if ns == "" {
		return ""
	}
	if ns == xmlNS {
		// The xml prefix is bound by definition and never declared.
		g.nsPrefix[ns] = "xml"
		g.prefixNS["xml"] = ns
		return "xml"
	}
	if p, ok := g.nsPrefix[ns]; ok {
		return p
	}
	base := wellKnownPrefix[ns]
	if base == "" {
		base = strings.ToLower(g.prefixOf(ns))
	}
	p := base
	for i := 2; g.prefixNS[p] != "" || p == "s" || p == "xml" || p == "xmlns"; i++ {
		p = fmt.Sprintf("%s%d", base, i)
	}
	g.nsPrefix[ns] = p
	g.prefixNS[p] = ns
	return p
}

// wellKnownPrefix holds the prefixes ONVIF documents use.
var wellKnownPrefix = map[string]string{
	"http://www.onvif.org/ver10/schema":                      "tt",
	"http://www.onvif.org/ver10/device/wsdl":                 "tds",
	"http://www.onvif.org/ver10/events/wsdl":                 "tev",
	"http://www.onvif.org/ver10/media/wsdl":                  "trt",
	"http://www.onvif.org/ver20/media/wsdl":                  "tr2",
	"http://www.onvif.org/ver20/ptz/wsdl":                    "tptz",
	"http://www.onvif.org/ver20/imaging/wsdl":                "timg",
	"http://www.onvif.org/ver20/analytics/wsdl":              "tan",
	"http://www.onvif.org/ver10/deviceIO/wsdl":               "tmd",
	"http://www.onvif.org/ver10/recording/wsdl":              "trc",
	"http://www.onvif.org/ver10/search/wsdl":                 "tse",
	"http://www.onvif.org/ver10/replay/wsdl":                 "trp",
	"http://www.onvif.org/ver10/receiver/wsdl":               "trv",
	"http://www.onvif.org/ver10/display/wsdl":                "tls",
	"http://www.onvif.org/ver10/accesscontrol/wsdl":          "tac",
	"http://www.onvif.org/ver10/doorcontrol/wsdl":            "tdc",
	"http://www.onvif.org/ver10/accessrules/wsdl":            "tar",
	"http://www.onvif.org/ver10/credential/wsdl":             "tcr",
	"http://www.onvif.org/ver10/schedule/wsdl":               "tsc",
	"http://www.onvif.org/ver10/authenticationbehavior/wsdl": "tab",
	"http://www.onvif.org/ver10/provisioning/wsdl":           "tpv",
	"http://www.onvif.org/ver10/actionengine/wsdl":           "tae",
	"http://www.onvif.org/ver10/appmgmt/wsdl":                "tam",
	"http://www.onvif.org/ver10/advancedsecurity/wsdl":       "tas",
	"http://www.onvif.org/ver10/thermal/wsdl":                "tth",
	"http://www.onvif.org/ver10/uplink/wsdl":                 "tup",
	"http://www.onvif.org/ver10/pacs":                        "pt",
	"http://docs.oasis-open.org/wsn/b-2":                     "wsnt",
	"http://docs.oasis-open.org/wsn/t-1":                     "wstop",
	"http://docs.oasis-open.org/wsrf/bf-2":                   "wsrfbf",
	"http://docs.oasis-open.org/wsrf/r-2":                    "wsrfr",
	"http://www.w3.org/2005/08/addressing":                   "wsa",
	"http://www.w3.org/2005/05/xmlmime":                      "xmime",
	"http://www.w3.org/2004/08/xop/include":                  "xop",
	"http://www.w3.org/2003/05/soap-envelope":                "env",
}

const xmlNS = "http://www.w3.org/XML/1998/namespace"

func (g *generator) elementRef(ns, local, inPkg string) (ref, error) {
	el := g.cat.lookupElement(ns, local)
	if el == nil {
		return ref{}, fmt.Errorf("element ref %s:%s is not pinned", ns, local)
	}
	if typ := el.attr("type"); typ != "" {
		r, err := g.refQName(el, typ, inPkg)
		return r, err
	}
	if st := el.child(xsNS, "simpleType"); st != nil {
		info, err := g.underlying(st, map[*node]bool{})
		if err != nil {
			return ref{}, err
		}
		return ref{expr: info.goType, schema: info.schema}, nil
	}
	if ct := el.child(xsNS, "complexType"); ct != nil {
		if err := g.emitElementStruct(ns, local); err != nil {
			return ref{}, err
		}
		name := g.elementName(ns, local)
		expr, imp := g.qualify(g.pkgOf(ns), name, inPkg)
		if strings.HasPrefix(imp, "schema type cannot") {
			return ref{}, fmt.Errorf("%s", imp)
		}
		open := g.stack["elem "+ns+" "+local]
		return ref{expr: expr, structLike: true, open: open, imp: imp}, nil
	}
	return ref{expr: "string", schema: "xs:anyType"}, nil
}

func (g *generator) emitElementStruct(ns, local string) error {
	_, err := g.ensureElement(ns, local)
	return err
}

func (g *generator) anonComplex(ct *node, inPkg, parent, field string) (ref, error) {
	base := parent + exportIdent(field)
	if parent == "" {
		base = exportIdent(field)
	}
	name := g.unique(inPkg, base)
	w, err := g.walkComplex(ct, inPkg, name)
	if err != nil {
		return ref{}, err
	}
	doc := joinDoc(docOf(ct), walkedNote(w))
	frag, imps := renderStruct(name, doc, finish(w), false)
	g.file(inPkg).add(frag, imps...)
	return ref{expr: name, structLike: true}, nil
}

func (g *generator) attributeField(a *node, inPkg, parent string) (goField, bool, error) {
	if a.attr("use") == "prohibited" {
		return goField{}, false, nil
	}
	var local string
	var r ref
	var err error
	if refA := a.attr("ref"); refA != "" {
		ns, name, e := a.resolve(refA)
		if e != nil {
			return goField{}, false, e
		}
		local = name
		if ns == "http://www.w3.org/XML/1998/namespace" || g.cat.attributes[ns] != nil && g.cat.attributes[ns][name] != nil {
			attr := (*node)(nil)
			if g.cat.attributes[ns] != nil {
				attr = g.cat.attributes[ns][name]
			}
			if attr == nil {
				r = ref{expr: "string", schema: "xs:string"}
			} else if typ := attr.attr("type"); typ != "" {
				r, err = g.refQName(attr, typ, inPkg)
			} else if st := attr.child(xsNS, "simpleType"); st != nil {
				info, e := g.underlying(st, map[*node]bool{})
				if e != nil {
					return goField{}, false, e
				}
				r = ref{expr: info.goType, schema: info.schema}
			} else {
				r = ref{expr: "string", schema: "xs:string"}
			}
		} else {
			return goField{}, false, fmt.Errorf("%s: attribute %s:%s is not pinned", a.file, ns, name)
		}
		if err != nil {
			return goField{}, false, err
		}
	} else {
		local = a.attr("name")
		if local == "" {
			return goField{}, false, nil
		}
		if typ := a.attr("type"); typ != "" {
			r, err = g.refQName(a, typ, inPkg)
		} else if st := a.child(xsNS, "simpleType"); st != nil {
			info, e := g.underlying(st, map[*node]bool{})
			if e != nil {
				return goField{}, false, e
			}
			r = ref{expr: info.goType, schema: info.schema}
		} else {
			r = ref{expr: "string", schema: "xs:string"}
		}
		if err != nil {
			return goField{}, false, err
		}
	}
	expr := r.expr
	// An optional attribute is a pointer. The pan and tilt components of
	// a PTZ vector are one exception: the schema requires both, but a
	// pan-only or tilt-only move omits the other, so they are pointers too.
	if a.attr("use") != "required" || lenientAttr[parent+"@"+local] {
		expr = "*" + expr
	}
	tag := tagFor(local, r.schema, true, r.structLike)
	if a.attr("ref") != "" {
		if ns, _, err := a.resolve(a.attr("ref")); err == nil && ns != "" {
			tag += ",ns=" + g.prefixFor(ns)
		}
	}
	return goField{
		name: exportIdent(local),
		xml:  local,
		attr: true,
		expr: expr,
		tag:  tag,
		imp:  r.imp,
	}, true, nil
}

// lenientAttr names required attributes that are generated as pointers.
var lenientAttr = map[string]bool{
	"Vector2D@x": true,
	"Vector2D@y": true,
}

func (g *generator) underlying(n *node, seen map[*node]bool) (simpleInfo, error) {
	if info, ok := g.simpleMemo[n]; ok && n.local == "simpleType" {
		return info, nil
	}
	if seen[n] {
		return simpleInfo{goType: "string", schema: "xs:string", comment: "Cycle in simple type."}, nil
	}
	seen[n] = true
	info, err := g.underlyingBody(n, seen)
	if err != nil {
		return simpleInfo{}, err
	}
	if n.local == "simpleType" {
		g.simpleMemo[n] = info
	}
	return info, nil
}

func (g *generator) underlyingBody(n *node, seen map[*node]bool) (simpleInfo, error) {
	if list := n.child(xsNS, "list"); list != nil {
		item := list.attr("itemType")
		comment := "Space-separated list."
		if item != "" {
			comment = "Space-separated list of " + item + "."
		} else if st := list.child(xsNS, "simpleType"); st != nil {
			info, err := g.underlying(st, seen)
			if err != nil {
				return simpleInfo{}, err
			}
			comment = "Space-separated list of " + info.schema + "."
		}
		return simpleInfo{goType: "string", schema: "xs:string", comment: comment}, nil
	}
	if union := n.child(xsNS, "union"); union != nil {
		members := collapse(union.attr("memberTypes"))
		if members == "" {
			members = "anonymous members"
		}
		return simpleInfo{goType: "string", schema: "xs:string", comment: "Union of " + members + "."}, nil
	}
	rest := n.child(xsNS, "restriction")
	if rest == nil && n.local == "restriction" {
		rest = n
	}
	if rest == nil {
		return simpleInfo{goType: "string", schema: "xs:string"}, nil
	}
	comment := ""
	var info simpleInfo
	if base := rest.attr("base"); base != "" {
		ns, local, err := rest.resolve(base)
		if err != nil {
			return simpleInfo{}, err
		}
		if ns == xsNS {
			info = builtinInfo(local)
			comment = "Restricts " + info.schema + "."
		} else {
			bn := g.cat.lookupType(ns, local)
			if bn == nil {
				return simpleInfo{}, fmt.Errorf("%s: base %s:%s is not pinned", rest.file, ns, local)
			}
			baseInfo, err := g.underlying(bn, seen)
			if err != nil {
				return simpleInfo{}, err
			}
			info = baseInfo
			comment = "Restricts " + local + "."
		}
	} else if st := rest.child(xsNS, "simpleType"); st != nil {
		var err error
		info, err = g.underlying(st, seen)
		if err != nil {
			return simpleInfo{}, err
		}
	} else {
		info = simpleInfo{goType: "string", schema: "xs:string"}
	}
	var vals []string
	for _, e := range rest.children(xsNS, "enumeration") {
		vals = append(vals, e.attr("value"))
	}
	if len(vals) > 0 {
		show := vals
		tail := ""
		if len(show) > 12 {
			tail = fmt.Sprintf(", and %d more", len(vals)-12)
			show = show[:12]
		}
		comment = joinDoc(comment, "Values: "+strings.Join(show, ", ")+tail+".")
	}
	info.comment = comment
	return info, nil
}

func builtinRef(local string) ref {
	info := builtinInfo(local)
	return ref{expr: info.goType, schema: info.schema}
}

func builtinInfo(local string) simpleInfo {
	switch local {
	case "boolean":
		return simpleInfo{goType: "bool", schema: "xs:boolean"}
	case "float", "double":
		return simpleInfo{goType: "float64", schema: "xs:" + local}
	case "byte":
		return simpleInfo{goType: "int8", schema: "xs:byte"}
	case "short":
		return simpleInfo{goType: "int16", schema: "xs:short"}
	case "int":
		return simpleInfo{goType: "int", schema: "xs:int"}
	case "long":
		return simpleInfo{goType: "int64", schema: "xs:long"}
	case "integer", "nonPositiveInteger", "negativeInteger", "nonNegativeInteger", "positiveInteger":
		return simpleInfo{goType: "int64", schema: "xs:" + local}
	case "unsignedLong":
		return simpleInfo{goType: "uint64", schema: "xs:unsignedLong"}
	case "unsignedInt":
		return simpleInfo{goType: "uint32", schema: "xs:unsignedInt"}
	case "unsignedShort":
		return simpleInfo{goType: "uint16", schema: "xs:unsignedShort"}
	case "unsignedByte":
		return simpleInfo{goType: "uint8", schema: "xs:unsignedByte"}
	default:
		if local == "" {
			local = "string"
		}
		return simpleInfo{goType: "string", schema: "xs:" + local}
	}
}

func isBuiltinName(local string) bool {
	switch local {
	case "boolean", "float", "double", "byte", "short", "int", "long", "integer",
		"string", "token", "decimal", "anyURI", "QName", "dateTime", "duration":
		return true
	default:
		return false
	}
}

func (g *generator) emitAllNamed(ns string) error {
	names := make([]string, 0, len(g.cat.types[ns]))
	for name := range g.cat.types[ns] {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := g.ensureType(ns, name); err != nil {
			return err
		}
	}
	elNames := make([]string, 0, len(g.cat.elements[ns]))
	for name := range g.cat.elements[ns] {
		elNames = append(elNames, name)
	}
	sort.Strings(elNames)
	for _, name := range elNames {
		el := g.cat.elements[ns][name]
		if el.child(xsNS, "complexType") == nil {
			continue
		}
		if _, err := g.ensureElement(ns, name); err != nil {
			return err
		}
	}
	return nil
}

func (g *generator) writeFiles() error {
	pkgs := make([]string, 0, len(g.files))
	for pkg := range g.files {
		pkgs = append(pkgs, pkg)
	}
	sort.Strings(pkgs)
	var paths []string
	for _, pkg := range pkgs {
		f := g.files[pkg]
		src, err := f.source()
		if err != nil {
			return fmt.Errorf("%s: %w", f.path, err)
		}
		if err := writeFile(f.path, src); err != nil {
			return err
		}
		paths = append(paths, f.path)
	}
	return removeStale(g.root, paths)
}

func (b *builtFile) source() ([]byte, error) {
	var buf strings.Builder
	buf.WriteString("// Code generated by tools/gen from spec/. DO NOT EDIT.\n\n")
	if b.comment != "" {
		buf.WriteString(b.comment)
	}
	buf.WriteString("package ")
	buf.WriteString(b.pkg)
	buf.WriteString("\n\n")
	if len(b.imps) > 0 {
		imps := make([]string, 0, len(b.imps))
		for imp := range b.imps {
			imps = append(imps, imp)
		}
		sort.Strings(imps)
		buf.WriteString("import (\n")
		for _, imp := range imps {
			buf.WriteString("\t\"")
			buf.WriteString(imp)
			buf.WriteString("\"\n")
		}
		buf.WriteString(")\n\n")
	}
	buf.WriteString(b.body.String())
	out, err := format.Source([]byte(buf.String()))
	if err != nil {
		return nil, err
	}
	return out, nil
}

func writeFile(path string, src []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, src, 0o644)
}

func removeStale(root string, keep []string) error {
	keepSet := map[string]bool{}
	for _, p := range keep {
		keepSet[p] = true
	}
	roots := []string{filepath.Join(root, "schema"), filepath.Join(root, "svc")}
	for _, dir := range roots {
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			if keepSet[path] {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if bytesHasGenerated(b) {
				return os.Remove(path)
			}
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func bytesHasGenerated(b []byte) bool {
	if len(b) > 80 {
		b = b[:80]
	}
	return strings.Contains(string(b), "Code generated by tools/gen")
}

func renderStruct(name, doc string, fields []goField, issues bool) (string, []string) {
	var b strings.Builder
	writeDoc(&b, doc)
	b.WriteString("type ")
	b.WriteString(name)
	b.WriteString(" struct {\n")
	var imps []string
	used := map[string]bool{}
	if issues {
		b.WriteString("\tsoap.Issues\n")
		imps = append(imps, soapImport)
		used["Issues"] = true
		used["DecodeIssues"] = true
	}
	for _, f := range fields {
		fname := f.name
		if fname == "" {
			fname = "Field"
		}
		if used[fname] {
			base := fname
			for i := 2; used[fname]; i++ {
				fname = fmt.Sprintf("%s%d", base, i)
			}
		}
		used[fname] = true
		if f.doc != "" {
			b.WriteString("\t// ")
			b.WriteString(sanitizeComment(f.doc))
			b.WriteString("\n")
		}
		b.WriteString("\t")
		b.WriteString(fname)
		b.WriteString(" ")
		b.WriteString(f.expr)
		if f.tag != "" {
			b.WriteString(" `soap:")
			b.WriteString(strconv.Quote(f.tag))
			b.WriteString("`")
		}
		b.WriteString("\n")
		if f.imp != "" {
			imps = append(imps, f.imp)
		}
	}
	b.WriteString("}\n\n")
	return b.String(), imps
}

func writeDoc(b *strings.Builder, doc string) {
	doc = sanitizeComment(doc)
	if doc == "" {
		return
	}
	b.WriteString("// ")
	b.WriteString(doc)
	b.WriteString("\n")
}

func formDoc(local bool, form string, optional, nillable bool) string {
	s := "Global element form: qualified."
	if local {
		if form != "qualified" && form != "unqualified" {
			form = "unqualified"
		}
		s = "Local element form: " + form + "."
	}
	if optional {
		s += " Optional."
	}
	if nillable {
		s += " Nillable."
	}
	return s
}

func tagFor(xmlName, schema string, attr, structLike bool) string {
	if xmlName == "" {
		xmlName = "Value"
	}
	if attr {
		if schema == "" || structLike {
			schema = "xs:string"
		}
		return xmlName + ",attr," + schema
	}
	if structLike || schema == "" {
		return xmlName
	}
	return xmlName + "," + schema
}

func repeats(n *node, parent bool) bool {
	if parent {
		return true
	}
	switch n.attr("maxOccurs") {
	case "", "0", "1":
		return false
	case "unbounded":
		return true
	default:
		v, err := strconv.Atoi(n.attr("maxOccurs"))
		return err == nil && v > 1
	}
}

func mergeFields(base, extra []goField) []goField {
	type key struct {
		xml  string
		attr bool
	}
	out := append([]goField{}, base...)
	idx := map[key]int{}
	for i, f := range out {
		idx[key{f.xml, f.attr}] = i
	}
	for _, f := range extra {
		k := key{f.xml, f.attr}
		if i, ok := idx[k]; ok {
			out[i] = f
			continue
		}
		idx[k] = len(out)
		out = append(out, f)
	}
	return out
}

func walkedNote(w walked) string {
	if w.any || w.anyAttr {
		return "The schema allows extra elements."
	}
	return ""
}

func joinDoc(a, b string) string {
	a = sanitizeComment(a)
	b = sanitizeComment(b)
	switch {
	case a == "":
		return b
	case b == "":
		return a
	default:
		return a + " " + b
	}
}

func sanitizeComment(s string) string {
	s = strings.ReplaceAll(s, "*/", "")
	s = collapse(s)
	return s
}

func exportIdent(s string) string {
	var b strings.Builder
	upper := true
	for _, r := range s {
		if r == '_' {
			b.WriteRune('_')
			upper = true
			continue
		}
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			upper = true
			continue
		}
		if upper {
			r = unicode.ToUpper(r)
			upper = false
		}
		b.WriteRune(r)
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "X"
	}
	r, _ := utf8.DecodeRuneInString(out)
	if unicode.IsDigit(r) {
		out = "X" + out
	}
	return out
}
