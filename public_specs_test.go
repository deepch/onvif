package onvif_test

import (
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	historyVersion = regexp.MustCompile(`Version\s*<a[^>]*>\s*([0-9]{2}\.[0-9]{2})\s*</a>`)
	yamlVersion    = regexp.MustCompile(`(?m)^  version: *["']?([0-9]{2}\.[0-9]{2})["']?\s*$`)
	serviceLink    = regexp.MustCompile(`href=["'](?:https://www\.onvif\.org)?(/ver[0-9]+/[a-zA-Z0-9_./-]+\.wsdl)["']`)
)

func publicDocument(t *testing.T, path string) []byte {
	t.Helper()
	client := http.Client{Timeout: 20 * time.Second}
	req, err := http.NewRequestWithContext(t.Context(), "GET", "https://www.onvif.org"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("%s: %s", path, res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 8<<20+1))
	if err != nil || len(b) > 8<<20 {
		t.Fatalf("cannot read %s within 8 MiB: %v", path, err)
	}
	return b
}

func serviceOperations(data []byte) ([]string, error) {
	var wsdl struct {
		XMLName xml.Name `xml:"http://schemas.xmlsoap.org/wsdl/ definitions"`
		NS      string   `xml:"targetNamespace,attr"`
		Ports   []struct {
			Name string `xml:"name,attr"`
			Ops  []struct {
				Name string `xml:"name,attr"`
			} `xml:"operation"`
		} `xml:"portType"`
	}
	if err := xml.Unmarshal(data, &wsdl); err != nil {
		return nil, err
	}
	var names []string
	for _, port := range wsdl.Ports {
		for _, op := range port.Ops {
			names = append(names, wsdl.NS+" "+port.Name+" "+op.Name)
		}
	}
	if len(names) == 0 || wsdl.NS == "" {
		return nil, fmt.Errorf("empty service definition")
	}
	slices.Sort(names)
	return names, nil
}

func TestSnapshotOperations(t *testing.T) {
	paths, err := filepath.Glob("spec/wsdl/ver*/*.wsdl")
	if err != nil || len(paths) == 0 {
		t.Fatal("missing WSDL fixture", err)
	}
	data, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := serviceOperations(data); err != nil {
		t.Fatal(err)
	}
	if _, err := serviceOperations([]byte("<html/>")); err == nil {
		t.Fatal("accepted HTML")
	}
	for re, input := range map[*regexp.Regexp]string{historyVersion: `Version <a href="/june">26.06</a> Version <a>25.12</a>`, yamlVersion: "  version: \"26.06\"\r\n"} {
		if v := re.FindStringSubmatch(input); len(v) != 2 || v[1] != "26.06" {
			t.Fatalf("version parser: %q", v)
		}
	}
}

func TestPublicSpecifications(t *testing.T) {
	if os.Getenv("ONVIF_SPEC_CHECK") != "1" {
		t.Skip("set ONVIF_SPEC_CHECK=1 for live ONVIF comparisons")
	}
	version, err := os.ReadFile("spec/VERSION")
	if err != nil {
		t.Fatal(err)
	}
	check := func(path string, re *regexp.Regexp, want string) {
		v := re.FindSubmatch(publicDocument(t, path))
		if len(v) != 2 || string(v[1]) != want {
			t.Errorf("%s: expected %s, matched %q", path, want, v)
		}
	}
	check("/profiles/specifications/specification-history/", historyVersion, strings.TrimSpace(string(version)))
	for _, name := range []string{"cloudintegration", "storagerenewal"} {
		check("/yaml/"+name+".yaml", yamlVersion, "25.12")
	}
	links := serviceLink.FindAllSubmatch(publicDocument(t, "/profiles/specifications/"), -1)
	remote := map[string]bool{}
	for _, link := range links {
		remote[string(link[1])] = true
	}
	local := map[string]bool{}
	err = filepath.WalkDir("spec/wsdl", func(path string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		name := strings.TrimPrefix(filepath.ToSlash(path), "spec/wsdl")
		if strings.HasPrefix(name, "/ver") && strings.HasSuffix(name, ".wsdl") {
			local[name] = true
		}
		return nil
	})
	if err != nil || len(local) == 0 {
		t.Fatal("missing WSDL snapshot", err)
	}
	for path := range remote {
		if !local[path] {
			t.Errorf("new WSDL %s", path)
		}
	}
	var total int
	for path := range local {
		if !remote[path] {
			t.Errorf("unlisted WSDL %s", path)
			continue
		}
		data, err := os.ReadFile("spec/wsdl" + path)
		if err != nil {
			t.Fatal(err)
		}
		want, err := serviceOperations(data)
		if err != nil {
			t.Fatal(path, err)
		}
		got, err := serviceOperations(publicDocument(t, path))
		if err != nil || !slices.Equal(want, got) {
			t.Errorf("changed portType operations in %s: %d local, %d remote, %v", path, len(want), len(got), err)
		}
		total += len(got)
	}
	t.Logf("%d services and %d operations checked", len(local), total)
}
