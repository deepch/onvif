package svc

import (
	"crypto/sha256"
	"encoding/hex"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestOperationCount(t *testing.T) {
	root := moduleRoot(t)
	var service, notification, exported int
	entries, err := os.ReadDir(filepath.Join(root, "svc"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		fset := token.NewFileSet()
		pkgs, err := parser.ParseDir(fset, filepath.Join(root, "svc", entry.Name()), func(fi os.FileInfo) bool {
			name := fi.Name()
			return strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go")
		}, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		for _, pkg := range pkgs {
			for _, file := range pkg.Files {
				for _, decl := range file.Decls {
					fn, ok := decl.(*ast.FuncDecl)
					if !ok || fn.Recv != nil || !ast.IsExported(fn.Name.Name) {
						continue
					}
					exported++
					text := ""
					if fn.Doc != nil {
						text = fn.Doc.Text()
					}
					line, _, _ := strings.Cut(text, "\n")
					switch {
					case strings.Contains(line, "is a service portType operation."):
						service++
					case strings.Contains(line, "is a notification portType operation."):
						notification++
					default:
						t.Errorf("%s.%s is not marked as a portType operation", entry.Name(), fn.Name.Name)
					}
				}
			}
		}
	}
	if service != 614 || notification != 13 || exported != 614+13 {
		t.Fatalf("got %d service and %d notification operations (%d exported functions)", service, notification, exported)
	}
	if NamespacePackage["http://www.onvif.org/ver10/device/wsdl"] != "github.com/deepch/onvif/svc/device" {
		t.Fatal("device namespace is not mapped to svc/device")
	}
	if NamespacePackage["http://docs.oasis-open.org/wsn/bw-2"] != "github.com/deepch/onvif/svc/event" {
		t.Fatal("notification namespace is not mapped to svc/event")
	}
}

func TestLocalElementQualified(t *testing.T) {
	root := moduleRoot(t)
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filepath.Join(root, "schema", "types.go"), nil, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	var doc string
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range gen.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok || ts.Name.Name != "IntRectangleRange" {
				continue
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				t.Fatal("IntRectangleRange is not a struct")
			}
			for _, field := range st.Fields.List {
				for _, name := range field.Names {
					if name.Name != "XRange" {
						continue
					}
					if field.Doc != nil {
						doc = field.Doc.Text()
					}
				}
			}
		}
	}
	if doc == "" {
		t.Fatal("IntRectangleRange.XRange has no documentation")
	}
	if strings.Contains(doc, "unqualified") || !strings.Contains(doc, "Local element form: qualified") {
		t.Fatalf("XRange is a local element of a qualified schema, got %q", doc)
	}
}

func TestGeneratorIdempotent(t *testing.T) {
	root := moduleRoot(t)
	before := hashGenerated(t, root)
	tmp := t.TempDir()
	for _, dir := range []string{"spec", "tools/gen"} {
		if err := os.CopyFS(filepath.Join(tmp, dir), os.DirFS(filepath.Join(root, dir))); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(tmp, "go.mod"), []byte("module example.org/generator\n"), 0600); err != nil {
		t.Fatal(err)
	}
	root = tmp
	runGenerator(t, root)
	afterFirst := hashGenerated(t, root)
	if diff := hashDiff(before, afterFirst); diff != "" {
		t.Fatalf("generator changed committed output:\n%s", diff)
	}
	runGenerator(t, root)
	afterSecond := hashGenerated(t, root)
	if diff := hashDiff(afterFirst, afterSecond); diff != "" {
		t.Fatalf("second generator run changed a file:\n%s", diff)
	}
}

func runGenerator(t *testing.T, root string) {
	t.Helper()
	cmd := exec.Command("go", "run", ".")
	cmd.Dir = filepath.Join(root, "tools", "gen")
	env := make([]string, 0, len(os.Environ())+2)
	for _, e := range os.Environ() {
		if strings.HasPrefix(e, "GOTOOLCHAIN=") || strings.HasPrefix(e, "GOFLAGS=") {
			continue
		}
		env = append(env, e)
	}
	cmd.Env = append(env, "GOTOOLCHAIN=local", "CGO_ENABLED=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("generator: %v\n%s", err, out)
	}
}

func hashGenerated(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, dir := range []string{"schema", "svc"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(b)
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			out[rel] = hex.EncodeToString(sum[:])
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func hashDiff(a, b map[string]string) string {
	var lines []string
	seen := map[string]bool{}
	for path, sum := range a {
		seen[path] = true
		if b[path] == "" {
			lines = append(lines, "removed "+path)
			continue
		}
		if b[path] != sum {
			lines = append(lines, "changed "+path)
		}
	}
	for path := range b {
		if !seen[path] {
			lines = append(lines, "added "+path)
		}
	}
	return strings.Join(lines, "\n")
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err == nil && strings.HasPrefix(string(b), "module github.com/deepch/onvif\n") {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("module root not found")
		}
		dir = parent
	}
}
