package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type serviceSpec struct {
	pkg  string
	rel  string
	ns   string
	note bool
}

func services() []serviceSpec {
	return []serviceSpec{
		{pkg: "device", rel: "spec/wsdl/ver10/device/wsdl/devicemgmt.wsdl"},
		{pkg: "event", rel: "spec/wsdl/ver10/events/wsdl/event.wsdl"},
		{pkg: "media", rel: "spec/wsdl/ver10/media/wsdl/media.wsdl"},
		{pkg: "media2", rel: "spec/wsdl/ver20/media/wsdl/media.wsdl"},
		{pkg: "ptz", rel: "spec/wsdl/ver20/ptz/wsdl/ptz.wsdl"},
		{pkg: "imaging", rel: "spec/wsdl/ver20/imaging/wsdl/imaging.wsdl"},
		{pkg: "analytics", rel: "spec/wsdl/ver20/analytics/wsdl/analytics.wsdl"},
		{pkg: "deviceio", rel: "spec/wsdl/ver10/deviceio.wsdl"},
		{pkg: "recording", rel: "spec/wsdl/ver10/recording.wsdl"},
		{pkg: "search", rel: "spec/wsdl/ver10/search.wsdl"},
		{pkg: "replay", rel: "spec/wsdl/ver10/replay.wsdl"},
		{pkg: "receiver", rel: "spec/wsdl/ver10/receiver.wsdl"},
		{pkg: "display", rel: "spec/wsdl/ver10/display.wsdl"},
		{pkg: "accesscontrol", rel: "spec/wsdl/ver10/pacs/accesscontrol.wsdl"},
		{pkg: "door", rel: "spec/wsdl/ver10/pacs/doorcontrol.wsdl"},
		{pkg: "accessrules", rel: "spec/wsdl/ver10/accessrules/wsdl/accessrules.wsdl"},
		{pkg: "credential", rel: "spec/wsdl/ver10/credential/wsdl/credential.wsdl"},
		{pkg: "schedule", rel: "spec/wsdl/ver10/schedule/wsdl/schedule.wsdl"},
		{pkg: "authbehavior", rel: "spec/wsdl/ver10/authenticationbehavior/wsdl/authenticationbehavior.wsdl"},
		{pkg: "provisioning", rel: "spec/wsdl/ver10/provisioning/wsdl/provisioning.wsdl"},
		{pkg: "actionengine", rel: "spec/wsdl/ver10/actionengine.wsdl"},
		{pkg: "appmgmt", rel: "spec/wsdl/ver10/appmgmt/wsdl/appmgmt.wsdl"},
		{pkg: "security", rel: "spec/wsdl/ver10/advancedsecurity/wsdl/advancedsecurity.wsdl"},
		{pkg: "thermal", rel: "spec/wsdl/ver10/thermal/wsdl/thermal.wsdl"},
		{pkg: "uplink", rel: "spec/wsdl/ver10/uplink/wsdl/uplink.wsdl"},
	}
}

func main() {
	root, err := repoRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := generate(root); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "spec", "VERSION")); err == nil {
			if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
				return dir, nil
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("repository root not found")
		}
		dir = parent
	}
}

func generate(root string) error {
	cat, err := loadCatalog(root)
	if err != nil {
		return err
	}
	specs := services()
	byFile := map[string]*definitions{}
	for _, d := range cat.defs {
		byFile[filepath.Clean(d.file)] = d
	}
	var ops []*op
	for i := range specs {
		path := filepath.Clean(filepath.Join(root, filepath.FromSlash(specs[i].rel)))
		def := byFile[path]
		if def == nil {
			return fmt.Errorf("missing WSDL %s", specs[i].rel)
		}
		specs[i].ns = def.targetNS
		if def.targetNS == "" {
			return fmt.Errorf("%s has no targetNamespace", specs[i].rel)
		}
		for _, pt := range def.ports {
			for _, o := range pt.ops {
				o.kind = "service"
				o.pkg = specs[i].pkg
				o.portNS = pt.ns
				ops = append(ops, o)
			}
		}
	}
	notePath := filepath.Clean(filepath.Join(root, filepath.FromSlash("spec/wsdl/docs.oasis-open.org/wsn/bw-2.wsdl")))
	note := byFile[notePath]
	if note == nil {
		return fmt.Errorf("missing notification WSDL")
	}
	var notes []*op
	for _, pt := range note.ports {
		for _, o := range pt.ops {
			o.kind = "notification"
			o.pkg = "event"
			o.portNS = pt.ns
			notes = append(notes, o)
		}
	}
	if len(ops) != 614 {
		return fmt.Errorf("service portType operations = %d, want 614", len(ops))
	}
	if len(notes) != 13 {
		return fmt.Errorf("notification portType operations = %d, want 13", len(notes))
	}
	for _, o := range ops {
		o.action = cat.actionFor(o)
		if o.action == "" {
			return fmt.Errorf("%s: %s.%s has no SOAP action", o.file, o.port, o.name)
		}
	}
	for _, o := range notes {
		o.action = cat.actionFor(o)
		if o.action == "" {
			return fmt.Errorf("notification %s.%s has no SOAP action", o.port, o.name)
		}
	}
	g := newGenerator(root, cat, specs)
	g.reserveNames(ops, notes)
	g.markRefs()
	g.markResponses(append(append([]*op{}, ops...), notes...))
	if err := g.emitAllNamed(ttNS); err != nil {
		return err
	}
	seenNS := map[string]bool{}
	for _, s := range specs {
		if seenNS[s.ns] {
			continue
		}
		seenNS[s.ns] = true
		if err := g.emitAllNamed(s.ns); err != nil {
			return err
		}
	}
	if err := g.emitOps(ops, "service"); err != nil {
		return err
	}
	if err := g.emitOps(notes, "notification"); err != nil {
		return err
	}
	g.writeDocs(specs, note.targetNS)
	g.writeNamespaces(specs)
	if err := g.writeFiles(); err != nil {
		return err
	}
	fmt.Printf("service operations: %d\nnotification operations: %d\n", len(ops), len(notes))
	return nil
}

func loadCatalog(root string) (*catalog, error) {
	var paths []string
	err := filepath.WalkDir(filepath.Join(root, "spec"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if strings.HasSuffix(path, ".xsd") || strings.HasSuffix(path, ".wsdl") {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	cat := newCatalog()
	for _, path := range paths {
		n, err := parseFile(path)
		if err != nil {
			return nil, err
		}
		if err := cat.addSchemaTree(n); err != nil {
			return nil, err
		}
		if err := cat.addWSDL(n, path); err != nil {
			return nil, err
		}
	}
	return cat, nil
}

func (c *catalog) actionFor(o *op) string {
	if o.action != "" {
		return o.action
	}
	key := o.portNS + "\n" + o.port + "\n" + o.name
	var same, other string
	for _, b := range c.bindings[key] {
		act := b.soapAction
		if act == "" {
			act = b.inputAct
		}
		if act == "" {
			continue
		}
		if b.file == o.file && same == "" {
			same = act
		}
		if other == "" {
			other = act
		}
	}
	if same != "" {
		return same
	}
	return other
}

func (g *generator) reserveNames(ops, notes []*op) {
	used := map[string]map[string]bool{}
	take := func(o *op) {
		if used[o.pkg] == nil {
			used[o.pkg] = map[string]bool{}
		}
		fn := exportIdent(o.name)
		if used[o.pkg][fn] {
			fn = exportIdent(o.port) + exportIdent(o.name)
		}
		base := fn
		for i := 2; used[o.pkg][fn]; i++ {
			fn = fmt.Sprintf("%s%d", base, i)
		}
		used[o.pkg][fn] = true
		o.fn = fn
		g.reserve(o.pkg, fn)
		g.reserve(o.pkg, "Action"+fn)
	}
	for _, o := range ops {
		take(o)
	}
	for _, o := range notes {
		take(o)
	}
}

func (g *generator) markRefs() {
	var walk func(*node)
	walk = func(n *node) {
		if n == nil {
			return
		}
		if n.space == xsNS && n.local == "element" {
			if ref := n.attr("ref"); ref != "" {
				if ns, local, err := n.resolve(ref); err == nil {
					g.elemRef[ns+" "+local] = true
				}
			}
		}
		for _, c := range n.kids {
			walk(c)
		}
	}
	for _, m := range g.cat.types {
		for _, n := range m {
			walk(n)
		}
	}
	for _, m := range g.cat.elements {
		for _, n := range m {
			walk(n)
		}
	}
	for _, m := range g.cat.groups {
		for _, n := range m {
			walk(n)
		}
	}
}

func (g *generator) markResponses(ops []*op) {
	for _, o := range ops {
		msg := g.cat.messageOf(o.outMsg)
		if msg == nil || len(msg.parts) != 1 || msg.parts[0].element == "" {
			continue
		}
		ns, local := qkey(msg.parts[0].element)
		el := g.cat.lookupElement(ns, local)
		if el == nil || el.child(xsNS, "complexType") == nil {
			continue
		}
		if g.elemRef[ns+" "+local] {
			continue
		}
		g.issuesOn[ns+" "+local] = true
	}
}

func (c *catalog) messageOf(key string) *message {
	if key == "" {
		return nil
	}
	ns, local := qkey(key)
	if c.messages[ns] == nil {
		return nil
	}
	return c.messages[ns][local]
}

func (g *generator) emitOps(ops []*op, kind string) error {
	for _, o := range ops {
		req, err := g.requestType(o)
		if err != nil {
			return fmt.Errorf("%s %s: request: %w", o.pkg, o.name, err)
		}
		resp, err := g.responseType(o)
		if err != nil {
			return fmt.Errorf("%s %s: response: %w", o.pkg, o.name, err)
		}
		input, err := g.inputElement(o)
		if err != nil {
			return fmt.Errorf("%s %s: %w", o.pkg, o.name, err)
		}
		g.prefixFor(input.space)
		service := g.svcNS[o.pkg]
		if pkg, ok := g.nsPkg[input.space]; ok && pkg != o.pkg {
			// The input element belongs to another service, such as the
			// DeviceIO relay operations whose elements are in the device
			// namespace. The camera serves them there.
			service = input.space
		}
		f := g.file(o.pkg)
		var b strings.Builder
		fmt.Fprintf(&b, "// Action%s is the SOAP action for %s, as the WSDL binding writes it.\n", o.fn, o.fn)
		fmt.Fprintf(&b, "const Action%s = %q\n\n", o.fn, o.action)
		output := g.outputElement(o)
		if output.local != "" {
			fmt.Fprintf(&b, "// Op%s describes %s. The body element is the WSDL input element; the\n// reply body element is the WSDL output element.\n", o.fn, o.fn)
		} else {
			fmt.Fprintf(&b, "// Op%s describes %s. The body element is the WSDL input element.\n", o.fn, o.fn)
		}
		fmt.Fprintf(&b, "var Op%s = soap.Operation{\n", o.fn)
		fmt.Fprintf(&b, "\tService: %q,\n", service)
		fmt.Fprintf(&b, "\tName: %q,\n", o.name)
		fmt.Fprintf(&b, "\tAction: Action%s,\n", o.fn)
		fmt.Fprintf(&b, "\tInput: xml.Name{Space: %q, Local: %q},\n", input.space, input.local)
		if output.local != "" {
			fmt.Fprintf(&b, "\tOutput: xml.Name{Space: %q, Local: %q},\n", output.space, output.local)
		}
		b.WriteString("}\n\n")
		fmt.Fprintf(&b, "// %s is a %s portType operation.\n", o.fn, kind)
		if o.doc != "" {
			fmt.Fprintf(&b, "// %s\n", sanitizeComment(o.doc))
		}
		fmt.Fprintf(&b, "func %s(ctx context.Context, caller soap.Caller, req %s) (*%s, error) {\n", o.fn, req, resp)
		b.WriteString("\tresp := new(")
		b.WriteString(resp)
		b.WriteString(")\n")
		fmt.Fprintf(&b, "\terr := caller.Call(ctx, Op%s, req, resp)\n", o.fn)
		b.WriteString("\tif err != nil {\n\t\treturn nil, err\n\t}\n")
		b.WriteString("\treturn resp, nil\n}\n\n")
		imps := []string{soapImport, "context", "encoding/xml"}
		imps = append(imps, importsIn(req)...)
		imps = append(imps, importsIn(resp)...)
		f.add(b.String(), imps...)
	}
	return nil
}

type qname struct{ space, local string }

// inputElement is the SOAP body element of o: the element of the single
// part of the WSDL input message. An input message with no element part
// uses the operation name in the port type namespace.
func (g *generator) inputElement(o *op) (qname, error) {
	msg := g.cat.messageOf(o.inMsg)
	if msg != nil && len(msg.parts) == 1 && msg.parts[0].element != "" {
		ns, local := qkey(msg.parts[0].element)
		if g.cat.lookupElement(ns, local) == nil {
			return qname{}, fmt.Errorf("input element %s:%s is not pinned", ns, local)
		}
		return qname{ns, local}, nil
	}
	if msg != nil && len(msg.parts) > 1 {
		return qname{}, fmt.Errorf("input message has %d parts", len(msg.parts))
	}
	return qname{o.portNS, o.name}, nil
}

// outputElement is the SOAP body element of the reply to o: the element
// of the single part of the WSDL output message. An operation with no
// output message, or whose output message has no single element part,
// has none, and the reply body is not checked.
func (g *generator) outputElement(o *op) qname {
	msg := g.cat.messageOf(o.outMsg)
	if msg == nil || len(msg.parts) != 1 || msg.parts[0].element == "" {
		return qname{}
	}
	ns, local := qkey(msg.parts[0].element)
	return qname{ns, local}
}

func importsIn(expr string) []string {
	var out []string
	if strings.Contains(expr, "schema.") {
		out = append(out, schemaImport)
	}
	for _, pkg := range []string{
		"device", "event", "media", "media2", "ptz", "imaging", "analytics", "deviceio",
		"recording", "search", "replay", "receiver", "display", "accesscontrol", "door",
		"accessrules", "credential", "schedule", "authbehavior", "provisioning",
		"actionengine", "appmgmt", "security", "thermal", "uplink",
	} {
		if strings.Contains(expr, pkg+".") {
			out = append(out, "github.com/deepch/onvif/svc/"+pkg)
		}
	}
	return out
}

func (g *generator) requestType(o *op) (string, error) {
	msg := g.cat.messageOf(o.inMsg)
	if msg == nil || len(msg.parts) == 0 {
		return g.synthetic(o.pkg, o.fn+"Request", nil, false)
	}
	if len(msg.parts) == 1 {
		return g.partExpr(msg.parts[0], o.pkg)
	}
	var fields []goField
	for _, p := range msg.parts {
		expr, err := g.partExpr(p, o.pkg)
		if err != nil {
			return "", err
		}
		fields = append(fields, goField{
			name: exportIdent(p.name),
			xml:  p.name,
			expr: expr,
			tag:  tagFor(p.name, "", false, true) + ",ns=",
			doc:  "Message part.",
		})
	}
	return g.synthetic(o.pkg, o.fn+"Request", fields, false)
}

func (g *generator) responseType(o *op) (string, error) {
	msg := g.cat.messageOf(o.outMsg)
	if msg == nil || len(msg.parts) == 0 {
		return g.synthetic(o.pkg, o.fn+"Response", nil, true)
	}
	if len(msg.parts) == 1 {
		p := msg.parts[0]
		if p.element != "" {
			ns, local := qkey(p.element)
			if g.issuesOn[ns+" "+local] {
				if err := g.emitElementStruct(ns, local); err != nil {
					return "", err
				}
				expr, imp := g.qualify(g.pkgOf(ns), g.elementName(ns, local), o.pkg)
				if strings.HasPrefix(imp, "schema type cannot") {
					return "", fmt.Errorf("%s", imp)
				}
				if imp != "" {
					g.file(o.pkg).add("", imp)
				}
				return expr, nil
			}
			el := g.cat.lookupElement(ns, local)
			if el == nil {
				return "", fmt.Errorf("element %s:%s is not pinned", ns, local)
			}
			return g.wrapResponse(o, el, local)
		}
		if p.typ != "" {
			return g.wrapType(o, p)
		}
	}
	var fields []goField
	for _, p := range msg.parts {
		expr, err := g.partExpr(p, o.pkg)
		if err != nil {
			return "", err
		}
		fields = append(fields, goField{
			name: exportIdent(p.name),
			xml:  p.name,
			expr: expr,
			tag:  tagFor(p.name, "", false, true) + ",ns=",
			doc:  "Message part.",
		})
	}
	return g.synthetic(o.pkg, o.fn+"Response", fields, true)
}

func (g *generator) partExpr(p part, inPkg string) (string, error) {
	if p.element != "" {
		ns, local := qkey(p.element)
		r, err := g.elementRef(ns, local, inPkg)
		if err != nil {
			return "", err
		}
		return r.expr, nil
	}
	if p.typ != "" {
		ns, local := qkey(p.typ)
		r, err := g.refNS(ns, local, inPkg)
		if err != nil {
			return "", err
		}
		return r.expr, nil
	}
	return "string", nil
}

func (g *generator) wrapResponse(o *op, el *node, local string) (string, error) {
	name := g.unique(o.pkg, exportIdent(local))
	var w walked
	var err error
	switch {
	case el.attr("type") != "":
		ns, tlocal, e := el.resolve(el.attr("type"))
		if e != nil {
			return "", e
		}
		w, err = g.fieldsFromType(ns, tlocal, o.pkg)
	case el.child(xsNS, "complexType") != nil:
		w, err = g.walkComplex(el.child(xsNS, "complexType"), o.pkg, name)
	case el.child(xsNS, "simpleType") != nil:
		info, e := g.underlying(el.child(xsNS, "simpleType"), map[*node]bool{})
		if e != nil {
			return "", e
		}
		w.fields = []goField{textField(info.goType, info.schema, "Simple content.", "")}
	default:
		w.fields = []goField{textField("string", "xs:string", "Simple content.", "")}
	}
	if err != nil {
		return "", err
	}
	doc := joinDoc(docOf(el), "Response value.")
	frag, imps := renderStruct(name, doc, finish(w), true)
	g.file(o.pkg).add(frag, imps...)
	return name, nil
}

func (g *generator) wrapType(o *op, p part) (string, error) {
	ns, local := qkey(p.typ)
	name := g.unique(o.pkg, exportIdent(o.fn)+"Response")
	w, err := g.fieldsFromType(ns, local, o.pkg)
	if err != nil {
		return "", err
	}
	frag, imps := renderStruct(name, "Response value.", finish(w), true)
	g.file(o.pkg).add(frag, imps...)
	return name, nil
}

func (g *generator) fieldsFromType(ns, local, inPkg string) (walked, error) {
	if ns == xsNS {
		info := builtinInfo(local)
		return walked{fields: []goField{textField(info.goType, info.schema, "Simple content.", "")}}, nil
	}
	n := g.cat.lookupType(ns, local)
	if n == nil {
		return walked{}, fmt.Errorf("type %s:%s is not pinned", ns, local)
	}
	if n.local == "simpleType" {
		r, err := g.refNS(ns, local, inPkg)
		if err != nil {
			return walked{}, err
		}
		return walked{fields: []goField{textField(r.expr, r.schema, "Simple content.", r.imp)}}, nil
	}
	if err := g.ensureType(ns, local); err != nil {
		return walked{}, err
	}
	return g.walkType(n, ns, local, inPkg, g.typeName(ns, local))
}

func (g *generator) synthetic(pkg, base string, fields []goField, issues bool) (string, error) {
	name := g.unique(pkg, exportIdent(base))
	doc := "Empty request."
	if issues {
		doc = "Response value."
	}
	frag, imps := renderStruct(name, doc, fields, issues)
	g.file(pkg).add(frag, imps...)
	return name, nil
}

func (g *generator) writeDocs(specs []serviceSpec, noteNS string) {
	schemaDoc := &builtFile{
		pkg:  "schema",
		path: filepath.Join(g.root, "schema", "doc.go"),
		comment: "// Package schema holds generated types for the ONVIF tt namespace\n" +
			"// http://www.onvif.org/ver10/schema and the schemas those types need.\n" +
			"// Response elements embed soap.Issues. Nested schema types do not.\n",
		imps: map[string]struct{}{},
	}
	g.files["schema/doc"] = schemaDoc
	svcDoc := &builtFile{
		pkg:  "svc",
		path: filepath.Join(g.root, "svc", "doc.go"),
		comment: "// Package svc maps each ONVIF service namespace to the generated\n" +
			"// package that holds its operations.\n",
		imps: map[string]struct{}{},
	}
	g.files["svc/doc"] = svcDoc

	nsFile := &builtFile{
		pkg:  "svc",
		path: filepath.Join(g.root, "svc", "namespace.go"),
		imps: map[string]struct{}{},
	}
	type pair struct{ uri, path string }
	var pairs []pair
	for _, s := range specs {
		pairs = append(pairs, pair{s.ns, "github.com/deepch/onvif/svc/" + s.pkg})
	}
	pairs = append(pairs, pair{noteNS, "github.com/deepch/onvif/svc/event"})
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].uri < pairs[j].uri })
	var b strings.Builder
	b.WriteString("// NamespacePackage maps a service namespace URI to its Go package path.\n")
	b.WriteString("// The WS-Notification namespace is the imported notification portType\n")
	b.WriteString("// hosted by the event package.\n")
	b.WriteString("var NamespacePackage = map[string]string{\n")
	for _, p := range pairs {
		fmt.Fprintf(&b, "\t%q: %q,\n", p.uri, p.path)
	}
	b.WriteString("}\n")
	nsFile.add(b.String())
	g.files["svc/namespace"] = nsFile
}

// writeNamespaces writes the tag prefix table to internal/soap. The ns
// option of a generated tag names one of these prefixes, and the encoder
// declares the same prefix in the envelope.
func (g *generator) writeNamespaces(specs []serviceSpec) {
	for _, sp := range specs {
		g.prefixFor(sp.ns)
	}
	f := &builtFile{
		pkg:  "soap",
		path: filepath.Join(g.root, "internal", "soap", "namespaces.go"),
		imps: map[string]struct{}{},
	}
	prefixes := make([]string, 0, len(g.prefixNS))
	for p := range g.prefixNS {
		prefixes = append(prefixes, p)
	}
	sort.Strings(prefixes)
	var b strings.Builder
	b.WriteString("// prefixNamespace maps the prefix in a generated ns tag option to its\n")
	b.WriteString("// namespace URI.\n")
	b.WriteString("var prefixNamespace = map[string]string{\n")
	for _, p := range prefixes {
		fmt.Fprintf(&b, "\t%q: %q,\n", p, g.prefixNS[p])
	}
	b.WriteString("}\n\n")
	b.WriteString("// namespacePrefix maps a namespace URI to the prefix the encoder\n")
	b.WriteString("// declares for it.\n")
	b.WriteString("var namespacePrefix = map[string]string{\n")
	for _, p := range prefixes {
		fmt.Fprintf(&b, "\t%q: %q,\n", g.prefixNS[p], p)
	}
	b.WriteString("}\n")
	f.add(b.String())
	g.files["internal/soap/namespaces"] = f
}
