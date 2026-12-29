package macos

import (
	"context"
	"errors"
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

	recs, err := QueryPkgReceipts(context.Background(), runner, "com.demo.app", []string{"Demo App", "DemoBin"})
	if err != nil || len(recs) != 2 || len(recs[0].Files) != 1 || recs[0].Files[0] != "/Library/Demo/helper.bin" {
		t.Fatalf("unexpected pkg receipts: %+v err=%v", recs, err)
	}
}

func TestDiscoverAppsDepth5AndNoBundleDescent(t *testing.T) {
	tmp := t.TempDir()
	appsRoot := filepath.Join(tmp, "Applications")
	userAppsRoot := filepath.Join(tmp, "UserApplications")

	makeBundle := func(p string) {
		if err := os.MkdirAll(filepath.Join(p, "Contents"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	makeBundle(filepath.Join(appsRoot, "Foo.app"))
	makeBundle(filepath.Join(appsRoot, "Foo.app", "Contents", "Helpers", "Inner.app"))
	makeBundle(filepath.Join(appsRoot, "Python 3.14", "IDLE.app"))
	makeBundle(filepath.Join(userAppsRoot, "Chrome Apps.localized", "MyPWA.app"))
	makeBundle(filepath.Join(userAppsRoot, "CrossOver", "Loxone", "LoxoneConfig", "Loxone Config.app"))
	makeBundle(filepath.Join(appsRoot, "Lvl1", "Lvl2", "Lvl3", "Lvl4", "Depth5.app"))
	makeBundle(filepath.Join(appsRoot, "Lvl1", "Lvl2", "Lvl3", "Lvl4", "Lvl5", "TooDeep.app"))

	runner := stubAppRunner{
		fn: func(name string, args ...string) (CmdResult, error) {
			return CmdResult{}, nil
		},
	}

	got := DiscoverApps(context.Background(), runner, []string{appsRoot, userAppsRoot}, false)
	paths := make(map[string]bool)
	for _, a := range got {
		paths[a.Path] = true
	}

	want := []string{
		filepath.Join(appsRoot, "Foo.app"),
		filepath.Join(appsRoot, "Python 3.14", "IDLE.app"),
		filepath.Join(userAppsRoot, "Chrome Apps.localized", "MyPWA.app"),
		filepath.Join(userAppsRoot, "CrossOver", "Loxone", "LoxoneConfig", "Loxone Config.app"),
		filepath.Join(appsRoot, "Lvl1", "Lvl2", "Lvl3", "Lvl4", "Depth5.app"),
	}
	for _, w := range want {
		if !paths[w] {
			t.Errorf("expected discovered app %q, got %v", w, paths)
		}
	}
	for _, bad := range []string{
		filepath.Join(appsRoot, "Foo.app", "Contents", "Helpers", "Inner.app"),
		filepath.Join(appsRoot, "Lvl1", "Lvl2", "Lvl3", "Lvl4", "Lvl5", "TooDeep.app"),
	} {
		if paths[bad] {
			t.Errorf("did NOT expect discovered app %q", bad)
		}
	}
}

func TestQueryPkgReceiptsRejectsSharedBOMAncestors(t *testing.T) {
	runner := stubAppRunner{
		fn: func(name string, args ...string) (CmdResult, error) {
			joined := strings.Join(args, " ")
			if name == "pkgutil" {
				if joined == "--pkgs" {
					return CmdResult{Stdout: "com.acme.synth\n"}, nil
				}
				if strings.HasPrefix(joined, "--pkg-info") {
					return CmdResult{Stdout: "volume: /\nlocation: \n"}, nil
				}
				if strings.HasPrefix(joined, "--only-files --files") {
					return CmdResult{Stdout: "Library/Audio/Plug-Ins/Components/AcmeSynth.component\nLibrary/Application Support/AcmeSynth/presets/init.dat\nusr/local/bin/acmesynth\n"}, nil
				}
				if strings.HasPrefix(joined, "--only-dirs --files") {
					return CmdResult{Stdout: "Library\nLibrary/Audio\nLibrary/Audio/Apple Loops\nLibrary/Audio/Plug-Ins\nLibrary/Audio/Plug-Ins/Components\nLibrary/Application Support\nLibrary/Application Support/AcmeSynth\nLibrary/Application Support/AcmeSynth/presets\nusr\nusr/local\nusr/local/bin\n"}, nil
				}
			}
			return CmdResult{}, nil
		},
	}

	recs, err := QueryPkgReceipts(context.Background(), runner, "com.acme.synth", []string{"AcmeSynth"})
	if err != nil {
		t.Fatalf("QueryPkgReceipts failed: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("expected 1 receipt, got %d", len(recs))
	}
	rec := recs[0]
	if len(rec.Dirs) != 1 || rec.Dirs[0] != "/Library/Application Support/AcmeSynth" {
		t.Fatalf("expected only top-most owned dir /Library/Application Support/AcmeSynth, got %v", rec.Dirs)
	}
	for _, bad := range []string{
		"/Library",
		"/Library/Audio",
		"/Library/Audio/Apple Loops",
		"/Library/Audio/Plug-Ins",
		"/Library/Audio/Plug-Ins/Components",
		"/Library/Application Support",
		"/usr",
		"/usr/local",
		"/usr/local/bin",
	} {
		for _, d := range rec.Dirs {
			if d == bad {
				t.Fatalf("shared ancestor %q leaked into Dirs: %v", bad, rec.Dirs)
			}
		}
		for _, f := range rec.Files {
			if f == bad {
				t.Fatalf("shared ancestor %q leaked into Files: %v", bad, rec.Files)
			}
		}
	}
	// Preset file inside kept owned dir must be collapsed out of Files.
	for _, f := range rec.Files {
		if strings.Contains(f, "init.dat") {
			t.Fatalf("file inside owned dir should be collapsed out of Files: %v", rec.Files)
		}
	}
	if len(rec.Files) != 2 {
		t.Fatalf("expected 2 leaf files remaining, got %v", rec.Files)
	}
}

func TestQueryCodesignTeamIDFailClosed(t *testing.T) {
	ctx := context.Background()

	unsignedRunner := stubAppRunner{fn: func(_ string, _ ...string) (CmdResult, error) {
		return CmdResult{Stderr: "/Applications/X.app: code object is not signed at all\n"}, errors.New("exit 1")
	}}
	if tid, err := QueryCodesignTeamID(ctx, unsignedRunner, "/Applications/X.app"); err != nil || tid != "" {
		t.Fatalf("unsigned expected (\"\", nil), got (%q, %v)", tid, err)
	}

	notSetRunner := stubAppRunner{fn: func(_ string, _ ...string) (CmdResult, error) {
		return CmdResult{Stderr: "TeamIdentifier=not set\n"}, nil
	}}
	if tid, err := QueryCodesignTeamID(ctx, notSetRunner, "/Applications/X.app"); err != nil || tid != "" {
		t.Fatalf("not set expected (\"\", nil), got (%q, %v)", tid, err)
	}

	validRunner := stubAppRunner{fn: func(_ string, _ ...string) (CmdResult, error) {
		return CmdResult{Stderr: "TeamIdentifier=ABC1234567\n"}, nil
	}}
	if tid, err := QueryCodesignTeamID(ctx, validRunner, "/Applications/X.app"); err != nil || tid != "ABC1234567" {
		t.Fatalf("valid expected (ABC1234567, nil), got (%q, %v)", tid, err)
	}

	failRunner := stubAppRunner{fn: func(_ string, _ ...string) (CmdResult, error) {
		return CmdResult{Stderr: "permission denied"}, errors.New("exit status 1")
	}}
	if tid, err := QueryCodesignTeamID(ctx, failRunner, "/Applications/X.app"); err == nil || tid != "" {
		t.Fatalf("error expected (\"\", non-nil err), got (%q, %v)", tid, err)
	}
}
