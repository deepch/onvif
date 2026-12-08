package main

import (
	"os"
	"strings"
	"testing"
)

func TestBundleExecutableName(t *testing.T) {
	data, err := os.ReadFile("Info.plist")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if got := plistString(t, text, "CFBundleExecutable"); got != "onvif" {
		t.Fatalf("CFBundleExecutable = %q, want onvif", got)
	}
	if got := plistString(t, text, "CFBundleIdentifier"); got != "com.deepch.onvif" {
		t.Fatalf("CFBundleIdentifier = %q", got)
	}
	if got := plistString(t, text, "CFBundleIconFile"); got != "AppIcon" {
		t.Fatalf("CFBundleIconFile = %q", got)
	}
	if got := plistString(t, text, "CFBundleDisplayName"); got != "ONVIF" {
		t.Fatalf("CFBundleDisplayName = %q", got)
	}
	if got := plistString(t, text, "LSMinimumSystemVersion"); got != "11.0" {
		t.Fatalf("LSMinimumSystemVersion = %q", got)
	}
	if got := plistString(t, text, "LSApplicationCategoryType"); got != "public.app-category.utilities" {
		t.Fatalf("LSApplicationCategoryType = %q", got)
	}
	if got := plistString(t, text, "CFBundleShortVersionString"); got != "__VERSION__" {
		t.Fatalf("CFBundleShortVersionString = %q, want the build placeholder", got)
	}
	if got := plistString(t, text, "CFBundleVersion"); got != "__VERSION__" {
		t.Fatalf("CFBundleVersion = %q, want the build placeholder", got)
	}
	if !strings.Contains(text, "<key>NSHighResolutionCapable</key>\n\t<true/>") {
		t.Fatal("NSHighResolutionCapable is not true")
	}
	info, err := os.Stat("AppIcon.png")
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() == 0 {
		t.Fatal("AppIcon.png is empty")
	}
}

func TestLauncherStartsSiblingUI(t *testing.T) {
	data, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		`"onvif-ui"`,
		`"-addr"`,
		`"127.0.0.1:8787"`,
		"syscall.SIGINT",
		"syscall.SIGTERM",
		"2*time.Second",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("main.go missing %q", want)
		}
	}
}

func TestCommandLineUIDoesNotOpenABrowser(t *testing.T) {
	data, err := os.ReadFile("../ui/main.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, `fmt.Printf("http://%s\n"`) {
		t.Fatal("tools/ui must print the listen URL")
	}
	if strings.Contains(text, "exec.") || strings.Contains(text, `"open"`) {
		t.Fatal("tools/ui must not open a browser")
	}
}

func TestReleaseWorkflowBuildsDMG(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		"needs: ui",
		"runs-on: macos-latest",
		"hdiutil create",
		"-volname ONVIF",
		"-format UDZO",
		"codesign --force --sign -",
		"ln -s /Applications",
		"ONVIF-${version}.dmg",
		"s/__VERSION__/",
		"sha256sum",
		"shasum -a 256",
		"darwin/amd64",
		"darwin/arm64",
		"linux/arm",
		"windows/arm64",
		"GOARM=7",
		`-ldflags "-s -w"`,
		"-trimpath",
		"gh release create",
		"gh release upload",
		"iconutil",
		"sips -z",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("release.yml missing %q", want)
		}
	}
	if strings.Contains(text, "Developer ID") || strings.Contains(text, "notarytool") {
		t.Error("release.yml must not notarize or sign with a Developer ID")
	}
}

func plistString(t *testing.T, text, key string) string {
	t.Helper()
	needle := "<key>" + key + "</key>"
	i := strings.Index(text, needle)
	if i < 0 {
		t.Fatalf("plist missing %s", key)
	}
	rest := text[i+len(needle):]
	const open = "<string>"
	j := strings.Index(rest, open)
	k := strings.Index(rest, "</string>")
	if j < 0 || k < j {
		t.Fatalf("plist %s has no string value", key)
	}
	if strings.Contains(rest[:j], "<key>") {
		t.Fatalf("plist %s is not followed by its string", key)
	}
	return rest[j+len(open) : k]
}
