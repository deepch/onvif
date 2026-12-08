package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/deepch/onvif/svc"
)

// updateFullOps rewrites fullops.go from the svc packages:
//
//	go test -run TestFullOpsUpToDate -update-fullops .
var updateFullOps = flag.Bool("update-fullops", false, "rewrite fullops.go from ../../svc")

const fullOpsFile = "fullops.go"

// TestFullOpsUpToDate parses ../../svc and fails when fullops.go does not
// list every exported Get function there. It only reads files.
func TestFullOpsUpToDate(t *testing.T) {
	want, err := generateFullOps("../../svc", "../../schema")
	if err != nil {
		t.Fatal(err)
	}
	if *updateFullOps {
		if err := os.WriteFile(fullOpsFile, want, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(fullOpsFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is stale; run: go test -run TestFullOpsUpToDate -update-fullops .", fullOpsFile)
	}
}

// genField is one request field the generator must fill.
type genField struct {
	name string
	typ  string // Go type expression, qualified for package main
	kind string // needProfile, needVideoSource, needPTZNode, or "" when unknown
}

type genOp struct {
	pkg       string
	name      string
	namespace string
	reqType   string
	need      string
	fields    []genField
	skip      string
}

// tokenKinds maps a required request field name to the token the walk
// can supply. Any other required field makes the operation a skip.
var tokenKinds = map[string]string{
	"ProfileToken":     "needProfile",
	"VideoSourceToken": "needVideoSource",
	"NodeToken":        "needPTZNode",
}

func generateFullOps(svcDir, schemaDir string) ([]byte, error) {
	fset := token.NewFileSet()
	schemaStructs, err := parseStructs(fset, schemaDir)
	if err != nil {
		return nil, err
	}
	dirs, err := os.ReadDir(svcDir)
	if err != nil {
		return nil, err
	}
	pkgStructs := map[string]map[string]*ast.StructType{"schema": schemaStructs}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		structs, err := parseStructs(fset, filepath.Join(svcDir, d.Name()))
		if err != nil {
			return nil, err
		}
		pkgStructs[d.Name()] = structs
	}
	var ops []genOp
	imports := map[string]bool{}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		pkg := d.Name()
		dir := filepath.Join(svcDir, pkg)
		structs := pkgStructs[pkg]
		actions, funcs, err := parseFuncs(fset, dir)
		if err != nil {
			return nil, err
		}
		for _, fn := range funcs {
			name := fn.Name.Name
			if !strings.HasPrefix(name, "Get") || !fn.Name.IsExported() || fn.Recv != nil {
				continue
			}
			params := fn.Type.Params.List
			if len(params) != 3 {
				continue
			}
			action, ok := actions["Action"+name]
			if !ok {
				return nil, fmt.Errorf("%s.%s has no Action%s constant", pkg, name, name)
			}
			op := genOp{pkg: pkg, name: name, namespace: namespaceOf(action)}
			var st *ast.StructType
			switch rt := params[2].Type.(type) {
			case *ast.Ident:
				op.reqType = pkg + "." + rt.Name
				st = structs[rt.Name]
			case *ast.SelectorExpr:
				op.reqType = exprString(rt)
				if x, ok := rt.X.(*ast.Ident); ok && pkgStructs[x.Name] != nil {
					st = pkgStructs[x.Name][rt.Sel.Name]
					imports[x.Name] = true
				}
			}
			if st == nil {
				op.skip = "request type " + op.reqType + " is not a struct the test can fill"
			} else {
				classify(&op, st)
			}
			if op.skip == "" && len(op.fields) > 0 {
				for _, f := range op.fields {
					if strings.HasPrefix(f.typ, "schema.") {
						imports["schema"] = true
					}
				}
			}
			ops = append(ops, op)
			imports[pkg] = true
		}
	}
	sort.SliceStable(ops, func(i, j int) bool {
		if ops[i].pkg != ops[j].pkg {
			return ops[i].pkg < ops[j].pkg
		}
		return false
	})
	return render(ops, imports)
}

func classify(op *genOp, st *ast.StructType) {
	for _, f := range st.Fields.List {
		doc := ""
		if f.Doc != nil {
			doc = f.Doc.Text()
		}
		if strings.Contains(doc, "Optional.") {
			continue
		}
		if len(f.Names) != 1 {
			op.skip = "needs an embedded request field"
			return
		}
		name := f.Names[0].Name
		kind, ok := tokenKinds[name]
		typ := qualify(f.Type, op.pkg)
		if typ == "bool" {
			// false is a valid value, for example GetServices without
			// capabilities.
			continue
		}
		if !ok || (typ != "schema.ReferenceToken" && typ != "string") {
			op.skip = "needs " + name
			return
		}
		if op.need != "" && op.need != kind {
			op.skip = "needs " + name + " and another token"
			return
		}
		op.need = kind
		op.fields = append(op.fields, genField{name: name, typ: typ, kind: kind})
	}
}

func qualify(e ast.Expr, pkg string) string {
	if id, ok := e.(*ast.Ident); ok && ast.IsExported(id.Name) {
		return pkg + "." + id.Name
	}
	return exprString(e)
}

func exprString(e ast.Expr) string {
	switch v := e.(type) {
	case *ast.Ident:
		return v.Name
	case *ast.SelectorExpr:
		return exprString(v.X) + "." + v.Sel.Name
	case *ast.StarExpr:
		return "*" + exprString(v.X)
	case *ast.ArrayType:
		return "[]" + exprString(v.Elt)
	}
	return fmt.Sprintf("%T", e)
}

// namespaceOf picks the longest service namespace that prefixes action.
func namespaceOf(action string) string {
	best := ""
	for ns := range svc.NamespacePackage {
		if strings.HasPrefix(action, ns+"/") && len(ns) > len(best) {
			best = ns
		}
	}
	if best == "" {
		// Some actions do not match the GetServices namespace, for
		// example deviceio against deviceIO. Keep the action's own
		// namespace; the session routes by it.
		if i := strings.LastIndex(action, "/"); i > 0 {
			best = action[:i]
		}
	}
	return best
}

func parseStructs(fset *token.FileSet, dir string) (map[string]*ast.StructType, error) {
	out := map[string]*ast.StructType{}
	err := eachFile(fset, dir, func(f *ast.File) {
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, spec := range gd.Specs {
				ts := spec.(*ast.TypeSpec)
				if st, ok := ts.Type.(*ast.StructType); ok {
					out[ts.Name.Name] = st
				}
			}
		}
	})
	return out, err
}

func parseFuncs(fset *token.FileSet, dir string) (map[string]string, []*ast.FuncDecl, error) {
	actions := map[string]string{}
	var funcs []*ast.FuncDecl
	err := eachFile(fset, dir, func(f *ast.File) {
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				funcs = append(funcs, d)
			case *ast.GenDecl:
				if d.Tok != token.CONST {
					continue
				}
				for _, spec := range d.Specs {
					vs := spec.(*ast.ValueSpec)
					for i, n := range vs.Names {
						if !strings.HasPrefix(n.Name, "Action") || i >= len(vs.Values) {
							continue
						}
						if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							v, err := strconv.Unquote(lit.Value)
							if err == nil {
								actions[n.Name] = v
							}
						}
					}
				}
			}
		}
	})
	return actions, funcs, err
}

func eachFile(fset *token.FileSet, dir string, fn func(*ast.File)) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.ParseComments)
		if err != nil {
			return err
		}
		fn(f)
	}
	return nil
}

func render(ops []genOp, imports map[string]bool) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("// Code generated by go test -run TestFullOpsUpToDate -update-fullops. DO NOT EDIT.\n\n")
	b.WriteString("package main\n\nimport (\n\t\"context\"\n\n\t\"github.com/deepch/onvif\"\n")
	names := make([]string, 0, len(imports))
	for name := range imports {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if name == "schema" {
			fmt.Fprintf(&b, "\t\"github.com/deepch/onvif/schema\"\n")
			continue
		}
		fmt.Fprintf(&b, "\t\"github.com/deepch/onvif/svc/%s\"\n", name)
	}
	b.WriteString(")\n\n")
	b.WriteString("// fullOps lists every exported Get function in the svc packages.\n")
	b.WriteString("// Each one is read only. An entry with skip set is never called.\n")
	b.WriteString("var fullOps = []fullOp{\n")
	for _, op := range ops {
		fmt.Fprintf(&b, "\t{service: %q, namespace: %q, name: %q", op.pkg, op.namespace, op.name)
		if op.skip != "" {
			fmt.Fprintf(&b, ", skip: %q},\n", op.skip)
			continue
		}
		if op.need != "" {
			fmt.Fprintf(&b, ", need: %s", op.need)
		}
		b.WriteString(", call: func(ctx context.Context, s *onvif.Session, tok string) (any, error) {\n")
		fmt.Fprintf(&b, "\t\treturn %s.%s(ctx, s, %s{", op.pkg, op.name, op.reqType)
		for i, f := range op.fields {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "%s: %s(tok)", f.name, f.typ)
		}
		b.WriteString("})\n\t}},\n")
	}
	b.WriteString("}\n")
	return format.Source(b.Bytes())
}
