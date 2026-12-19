package macos

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type stubAppRunner struct {
	fn func(name string, args ...string) (CmdResult, error)
}

func (s stubAppRunner) LookPath(name string) (string, error) { return "/usr/bin/" + name, nil }
func (s stubAppRunner) Run(_ context.Context, name string, args ...string) (CmdResult, error) {
	return s.fn(name, args...)
}

func TestParseCodesignTeamID(t *testing.T) {
	out := `Executable=/Applications/Demo.app/Contents/MacOS/Demo
Identifier=com.vendor.demo
Authority=Developer ID Application: Demo Inc (AB12CD34EF)
TeamIdentifier=AB12CD34EF
`
	if got := ParseCodesignTeamID(out); got != "AB12CD34EF" {
		t.Fatalf("got %q, want AB12CD34EF", got)
	}
	if got := ParseCodesignTeamID("TeamIdentifier=not set\n"); got != "" {
		t.Fatalf("expected empty for not set, got %q", got)
	}
}

func TestParseBrewCaskJSON(t *testing.T) {
	raw := []byte(`{
		"casks": [
			{"token": "cursor", "artifacts": [{"app": ["Cursor.app"]}]},
			{"token": "demo-renamed", "artifacts": [{"app": ["Source.app", {"target": "Renamed App.app"}]}]}
		]
	}`)
	m, err := ParseBrewCaskJSON(raw)
	if err != nil {
		t.Fatalf("ParseBrewCaskJSON failed: %v", err)
	}
	if m["cursor.app"] != "cursor" {
		t.Fatalf("expected cursor.app -> cursor, got %q", m["cursor.app"])
	}
	if m["renamed app.app"] != "demo-renamed" {
		t.Fatalf("expected renamed app.app -> demo-renamed, got %q", m["renamed app.app"])
	}
}

func TestParsePkgInfoAndResolveFiles(t *testing.T) {
	vol, loc := ParsePkgInfo("package-id: com.example.app\nvolume: /\nlocation: Applications\n")
	if vol != "/" || loc != "Applications" {
		t.Fatalf("got vol=%q loc=%q", vol, loc)
	}
	files := ResolvePkgFiles(vol, loc, "Example.app\nExample.app/Contents/Info.plist\n")
	if len(files) != 2 || files[0] != "/Applications/Example.app" || files[1] != "/Applications/Example.app/Contents/Info.plist" {
		t.Fatalf("unexpected resolved pkg files: %#v", files)
	}
}

func TestDiscoverAppsAndInspectFallback(t *testing.T) {
	tmp := t.TempDir()
	appDir := filepath.Join(tmp, "Demo.app")
	if err := os.MkdirAll(filepath.Join(appDir, "Contents"), 0o755); err != nil {
		t.Fatal(err)
	}
	runner := stubAppRunner{
		fn: func(name string, args ...string) (CmdResult, error) {
			joined := strings.Join(args, " ")
			switch name {
			case "plutil":
				return CmdResult{Stdout: `{"CFBundleIdentifier":"com.demo.app","CFBundleDisplayName":"Demo App","CFBundleExecutable":"DemoBin","CFBundleShortVersionString":"1.2.3"}`}, nil
			case "codesign":
				return CmdResult{Stderr: "TeamIdentifier=XYZ9876543\n"}, nil
			case "pkgutil":
				if joined == "--pkgs" {
					return CmdResult{Stdout: "com.demo.app\ncom.demo.app.helper\ncom.other.pkg\n"}, nil
				}
				if strings.HasPrefix(joined, "--pkg-info") {
					return CmdResult{Stdout: "volume: /\nlocation: Library/Demo\n"}, nil
				}
				return CmdResult{Stdout: "helper.bin\n"}, nil
			}
			return CmdResult{}, nil
		},
	}

	apps := DiscoverApps(context.Background(), runner, []string{tmp}, true)
	if len(apps) != 1 {
		t.Fatalf("expected 1 app, got %d", len(apps))
	}
	if apps[0].BundleID != "com.demo.app" || apps[0].Name != "Demo App" || apps[0].TeamID != "XYZ9876543" {
		t.Fatalf("unexpected app bundle: %+v", apps[0])
	}

	recs, err := QueryPkgReceipts(context.Background(), runner, "com.demo.app")
	if err != nil || len(recs) != 2 || len(recs[0].Files) != 1 || recs[0].Files[0] != "/Library/Demo/helper.bin" {
		t.Fatalf("unexpected pkg receipts: %+v err=%v", recs, err)
	}
}
