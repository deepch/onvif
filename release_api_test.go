package onvif_test

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

func goOutput(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go %v: %s %v", args, stderr.String(), err)
	}
	return out
}

func exportedAPI(t *testing.T, dir string) map[string]string {
	data := goOutput(t, dir, "list", "-mod=readonly", "-deps", "-export", "-json=ImportPath,Export,DepOnly,Name", "./...")
	dec := json.NewDecoder(bytes.NewReader(data))
	paths := map[string]string{}
	var packages []string
	for dec.More() {
		var p struct {
			ImportPath, Export, Name string
			DepOnly                  bool
		}
		if err := dec.Decode(&p); err != nil {
			t.Fatal(err)
		}
		paths[p.ImportPath] = p.Export
		if !p.DepOnly && p.Name != "main" && !strings.Contains(p.ImportPath+"/", "/internal/") {
			packages = append(packages, p.ImportPath)
		}
	}
	imp := importer.ForCompiler(token.NewFileSet(), "gc", func(path string) (io.ReadCloser, error) { return os.Open(paths[path]) })
	api := map[string]string{}
	for _, path := range packages {
		pkg, err := imp.Import(path)
		if err != nil {
			t.Fatal(err)
		}
		describePackage(pkg, api)
	}
	if len(api) == 0 {
		t.Fatal("empty API")
	}
	return api
}

func describePackage(pkg *types.Package, api map[string]string) {
	qualify := func(p *types.Package) string { return p.Path() }
	for _, name := range pkg.Scope().Names() {
		obj := pkg.Scope().Lookup(name)
		if !obj.Exported() {
			continue
		}
		key := pkg.Path() + "." + name
		api[key] = types.ObjectString(obj, qualify)
		if c, ok := obj.(*types.Const); ok {
			api[key] += "=" + c.Val().ExactString()
		}
		typ, ok := obj.(*types.TypeName)
		if !ok {
			continue
		}
		if s, ok := typ.Type().Underlying().(*types.Struct); ok {
			// Ignore private implementation details while preserving public field order.
			var fields []*types.Var
			var tags []string
			for i := range s.NumFields() {
				if s.Field(i).Exported() {
					fields = append(fields, s.Field(i))
					tags = append(tags, s.Tag(i))
				}
			}
			if !typ.IsAlias() {
				api[key] = types.TypeString(types.NewStruct(fields, tags), qualify)
			}
		}
		for _, recv := range []types.Type{typ.Type(), types.NewPointer(typ.Type())} {
			methods := types.NewMethodSet(recv)
			for i := range methods.Len() {
				m := methods.At(i)
				if m.Obj().Exported() {
					api[types.TypeString(recv, qualify)+"."+m.Obj().Name()] = types.TypeString(m.Type(), qualify)
				}
			}
		}
	}
}

func TestReleaseAPI(t *testing.T) {
	base := os.Getenv("ONVIF_API_BASE")
	if base == "" {
		t.Skip("set ONVIF_API_BASE to latest or a release tag")
	}
	if base != "latest" && !regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(base) {
		t.Fatal("expected latest or a stable release tag")
	}
	var mod struct{ Dir, Version string }
	if err := json.Unmarshal(goOutput(t, t.TempDir(), "mod", "download", "-json", "github.com/deepch/onvif@"+base), &mod); err != nil || mod.Dir == "" {
		t.Fatal("missing release module", err)
	}
	old, now := exportedAPI(t, mod.Dir), exportedAPI(t, ".")
	t.Logf("%s has %d API entries, current tree has %d", mod.Version, len(old), len(now))
	for name, sig := range old {
		if now[name] != sig {
			t.Errorf("%s changed from %.200s to %.200s", name, sig, now[name])
		}
	}
}

func TestAPIEntries(t *testing.T) {
	describe := func(src string) map[string]string {
		fs := token.NewFileSet()
		file, err := parser.ParseFile(fs, "fixture.go", "package fixture\n"+src, 0)
		if err != nil {
			t.Fatal(err)
		}
		pkg, err := new(types.Config).Check("fixture", fs, []*ast.File{file}, nil)
		if err != nil {
			t.Fatal(err)
		}
		api := map[string]string{}
		describePackage(pkg, api)
		return api
	}
	old := describe("type Camera struct { Model string; hidden int }; func (Camera) Open(){}; const Limit=1")
	changed := describe("type Camera struct { Model int }; func (*Camera) Open(){}; const Limit=2")
	for _, key := range []string{"fixture.Camera", "fixture.Camera.Open", "fixture.Limit"} {
		if old[key] == changed[key] {
			t.Errorf("missed change to %s", key)
		}
	}
	if old["fixture.Camera"] != describe("type Camera struct { Model string }")["fixture.Camera"] {
		t.Error("private field affected API")
	}
}
