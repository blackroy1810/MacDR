package uninstall

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"macdr/internal/config"
	"macdr/internal/macos"
	"macdr/internal/safety"
)

type fakeRunner struct {
	mu    sync.Mutex
	bins  map[string]string
	calls []string
	fn    func(name string, args ...string) (macos.CmdResult, error)
}

func (f *fakeRunner) LookPath(name string) (string, error) {
	if p, ok := f.bins[name]; ok {
		return p, nil
	}
	return "", errors.New("not found")
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) (macos.CmdResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	f.mu.Unlock()
	if f.fn != nil {
		return f.fn(name, args...)
	}
	return macos.CmdResult{}, nil
}

func (f *fakeRunner) recorded() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.calls))
	copy(out, f.calls)
	return out
}

type fakeProcChecker struct {
	running map[string]bool
}

func (f fakeProcChecker) IsRunning(name string) (bool, error) {
	return f.running[name], nil
}

func writeFile(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	data := []byte("x")
	if size > 0 {
		data = bytes.Repeat([]byte("a"), size)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func makeApp(t *testing.T, dir, appFile string) string {
	t.Helper()
	appPath := filepath.Join(dir, appFile)
	writeFile(t, filepath.Join(appPath, "Contents", "Info.plist"), 64)
	writeFile(t, filepath.Join(appPath, "Contents", "MacOS", strings.TrimSuffix(appFile, ".app")), 4096)
	return appPath
}

func plistJSON(bundleID, name, exe string) string {
	b, _ := json.Marshal(map[string]string{
		"CFBundleIdentifier":         bundleID,
		"CFBundleDisplayName":        name,
		"CFBundleExecutable":         exe,
		"CFBundleShortVersionString": "1.0.0",
	})
	return string(b)
}

func TestPlanAndExecuteTrashVsPurgeVsDryRun(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	appDir := filepath.Join(tmp, "Applications")
	binDir := filepath.Join(tmp, "bin")
	sysLib := filepath.Join(tmp, "Library")

	appPath := makeApp(t, appDir, "DemoApp.app")
	supPath := filepath.Join(home, "Library", "Application Support", "com.example.demo")
	cachePath := filepath.Join(home, "Library", "Caches", "com.example.demo")
	prefPath := filepath.Join(home, "Library", "Preferences", "com.example.demo.plist")
	prefHelper := filepath.Join(home, "Library", "Preferences", "com.example.demo.helper.plist")
	savedState := filepath.Join(home, "Library", "Saved Application State", "com.example.demo.savedState")
	logPath := filepath.Join(home, "Library", "Logs", "DemoApp")
	gcPath := filepath.Join(home, "Library", "Group Containers", "TEAM123.com.example.shared")

	writeFile(t, filepath.Join(supPath, "state.db"), 8192)
	writeFile(t, filepath.Join(cachePath, "blob"), 16384)
	writeFile(t, prefPath, 256)
	writeFile(t, prefHelper, 256)
	writeFile(t, filepath.Join(savedState, "window"), 512)
	writeFile(t, filepath.Join(logPath, "app.log"), 1024)
	writeFile(t, filepath.Join(gcPath, "data"), 4096)

	_ = os.MkdirAll(binDir, 0o755)
	cliLink := filepath.Join(binDir, "demo")
	_ = os.Symlink(filepath.Join(appPath, "Contents", "MacOS", "DemoApp"), cliLink)

	runner := &fakeRunner{
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			joined := strings.Join(args, " ")
			switch name {
			case "plutil":
				if strings.Contains(joined, "DemoApp.app") {
					return macos.CmdResult{Stdout: plistJSON("com.example.demo", "DemoApp", "DemoApp")}, nil
				}
			case "codesign":
				if strings.Contains(joined, "DemoApp.app") {
					return macos.CmdResult{Stderr: "TeamIdentifier=TEAM123\n"}, nil
				}
			}
			return macos.CmdResult{}, nil
		},
	}

	opts := Options{
		HomeDir:          home,
		AppDirs:          []string{appDir},
		SystemAppDirs:    []string{filepath.Join(tmp, "SysApps")},
		BinDirs:          []string{binDir},
		SystemLibraryDir: sysLib,
		Config:           config.DefaultConfig(),
		Runner:           runner,
		ProcessChecker:   fakeProcChecker{running: map[string]bool{"DemoApp": true}},
	}

	plan, err := PlanApp(context.Background(), opts, "DemoApp")
	if err != nil {
		t.Fatalf("PlanApp failed: %v", err)
	}
	if !plan.RunningProcess {
		t.Fatalf("expected RunningProcess=true")
	}
	if plan.TeamID != "TEAM123" || len(plan.TeamSiblings) != 0 {
		t.Fatalf("expected TeamID=TEAM123 with refcount=1, got %+v", plan)
	}

	kindByPath := make(map[string]Artifact)
	for _, a := range plan.Artifacts {
		kindByPath[a.Path] = a
	}
	if kindByPath[appPath].Mode != safety.ModeTrash || kindByPath[supPath].Mode != safety.ModeTrash {
		t.Fatalf("expected Trash-first mode for app and support")
	}
	if kindByPath[cachePath].Mode != safety.ModeDirect || kindByPath[savedState].Mode != safety.ModeDirect {
		t.Fatalf("expected Direct mode for caches and savedState")
	}
	if _, ok := kindByPath[gcPath]; !ok {
		t.Fatalf("expected Group Container included when refcount=1")
	}
	if _, ok := kindByPath[cliLink]; !ok {
		t.Fatalf("expected CLI symlink detected")
	}
	if _, ok := kindByPath[prefHelper]; !ok {
		t.Fatalf("expected helper plist glob matched")
	}

	// 1. Dry-run must perform zero mutations and never call osascript.
	opts.DryRun = true
	dryRep := ExecutePlan(context.Background(), opts, plan, nil)
	for _, c := range runner.recorded() {
		if strings.HasPrefix(c, "osascript") {
			t.Fatalf("dry-run must NOT call osascript: %s", c)
		}
	}
	if _, err := os.Stat(appPath); err != nil {
		t.Fatalf("dry-run deleted app: %v", err)
	}
	if dryRep.TotalReclaimedBytes == 0 {
		t.Fatalf("expected non-zero dry-run reclaimable bytes")
	}

	// 2. Live Trash-first execution moves app/support/gc to ~/.Trash and deletes cache directly.
	opts.DryRun = false
	opts.Purge = false
	liveRep := ExecutePlan(context.Background(), opts, plan, nil)
	if _, err := os.Stat(appPath); !os.IsNotExist(err) {
		t.Fatalf("expected app moved out of Applications")
	}
	if _, err := os.Stat(filepath.Join(home, ".Trash", "DemoApp.app")); err != nil {
		t.Fatalf("expected app inside ~/.Trash: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".Trash", "com.example.demo")); err != nil {
		t.Fatalf("expected Application Support inside ~/.Trash: %v", err)
	}
	if _, err := os.Stat(cachePath); !os.IsNotExist(err) {
		t.Fatalf("expected cache deleted directly")
	}
	if liveRep.TotalReclaimedBytes == 0 {
		t.Fatalf("expected non-zero reclaimed bytes")
	}

	// 3. Purge mode deletes .app directly instead of moving to Trash.
	appPath2 := makeApp(t, appDir, "PurgeApp.app")
	runner2 := &fakeRunner{
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			if name == "plutil" {
				return macos.CmdResult{Stdout: plistJSON("com.example.purge", "PurgeApp", "PurgeApp")}, nil
			}
			return macos.CmdResult{}, nil
		},
	}
	optsPurge := Options{
		HomeDir:          home,
		AppDirs:          []string{appDir},
		SystemAppDirs:    []string{filepath.Join(tmp, "SysApps")},
		BinDirs:          []string{binDir},
		SystemLibraryDir: sysLib,
		Config:           config.DefaultConfig(),
		Runner:           runner2,
		Purge:            true,
		ProcessChecker:   fakeProcChecker{},
	}
	plan2, err := PlanApp(context.Background(), optsPurge, "PurgeApp")
	if err != nil {
		t.Fatalf("PlanApp PurgeApp failed: %v", err)
	}
	ExecutePlan(context.Background(), optsPurge, plan2, nil)
	if _, err := os.Stat(appPath2); !os.IsNotExist(err) {
		t.Fatalf("expected PurgeApp deleted")
	}
	if _, err := os.Stat(filepath.Join(home, ".Trash", "PurgeApp.app")); !os.IsNotExist(err) {
		t.Fatalf("purge mode must delete directly, not trash")
	}
}

func TestTeamIDSiblingProtectsGroupContainer(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	appDir := filepath.Join(tmp, "Applications")

	makeApp(t, appDir, "SuiteA.app")
	makeApp(t, appDir, "SuiteB.app")
	gcPath := filepath.Join(home, "Library", "Group Containers", "SIBLING99.group.example")
	writeFile(t, filepath.Join(gcPath, "shared.db"), 4096)

	runner := &fakeRunner{
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			joined := strings.Join(args, " ")
			switch name {
			case "plutil":
				if strings.Contains(joined, "SuiteA.app") {
					return macos.CmdResult{Stdout: plistJSON("com.example.a", "SuiteA", "SuiteA")}, nil
				}
				if strings.Contains(joined, "SuiteB.app") {
					return macos.CmdResult{Stdout: plistJSON("com.example.b", "SuiteB", "SuiteB")}, nil
				}
			case "codesign":
				return macos.CmdResult{Stderr: "TeamIdentifier=SIBLING99\n"}, nil
			}
			return macos.CmdResult{}, nil
		},
	}

	opts := Options{
		HomeDir:          home,
		AppDirs:          []string{appDir},
		SystemAppDirs:    []string{filepath.Join(tmp, "SysApps")},
		SystemLibraryDir: filepath.Join(tmp, "Library"),
		Config:           config.DefaultConfig(),
		Runner:           runner,
		ProcessChecker:   fakeProcChecker{},
	}

	plan, err := PlanApp(context.Background(), opts, "SuiteA")
	if err != nil {
		t.Fatalf("PlanApp failed: %v", err)
	}
	if len(plan.TeamSiblings) != 1 || plan.TeamSiblings[0] != "SuiteB" {
		t.Fatalf("expected sibling SuiteB, got %+v", plan.TeamSiblings)
	}
	for _, a := range plan.Artifacts {
		if a.Path == gcPath {
			t.Fatalf("protected Group Container must NOT be in Artifacts")
		}
	}
	foundProt := false
	for _, p := range plan.Protected {
		if p.Path == gcPath && p.GuardSource == "team_id_sibling" && strings.Contains(p.Reason, "SuiteB") {
			foundProt = true
		}
	}
	if !foundProt {
		t.Fatalf("expected team_id_sibling protection entry for %s, got %+v", gcPath, plan.Protected)
	}

	ExecutePlan(context.Background(), opts, plan, nil)
	if _, err := os.Stat(gcPath); err != nil {
		t.Fatalf("shared Group Container was unexpectedly modified: %v", err)
	}
}

func TestSharedGuardsDoubleLockGarageBandLogicPro(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	appDir := filepath.Join(tmp, "Applications")
	sysLib := filepath.Join(tmp, "Library")

	makeApp(t, appDir, "GarageBand.app")
	logicApp := makeApp(t, appDir, "Logic Pro.app")
	gbSupport := filepath.Join(sysLib, "Application Support", "GarageBand")
	instLib := filepath.Join(gbSupport, "Instrument Library")
	safeSibling := filepath.Join(gbSupport, "Learn to Play")
	appleLoops := filepath.Join(sysLib, "Audio", "Apple Loops")

	writeFile(t, filepath.Join(instLib, "piano.exs"), 8192)
	writeFile(t, filepath.Join(safeSibling, "lesson.band"), 2048)
	writeFile(t, filepath.Join(appleLoops, "beat.caf"), 4096)

	cfg := config.DefaultConfig()
	cfg.SharedGuards = []config.SharedGuard{
		{
			WhenAppInstalled: logicApp,
			TargetApp:        "GarageBand",
			ProtectedPaths:   []string{instLib, appleLoops},
			Reason:           "Logic Pro shares GarageBand Instrument Library and Apple Loops",
		},
	}

	runner := &fakeRunner{
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			if name == "plutil" && strings.Contains(strings.Join(args, " "), "GarageBand.app") {
				return macos.CmdResult{Stdout: plistJSON("com.apple.garageband10", "GarageBand", "GarageBand")}, nil
			}
			return macos.CmdResult{}, nil
		},
	}

	opts := Options{
		HomeDir:          home,
		AppDirs:          []string{appDir},
		SystemAppDirs:    []string{filepath.Join(tmp, "SysApps")},
		SystemLibraryDir: sysLib,
		Config:           cfg,
		Runner:           runner,
		ProcessChecker:   fakeProcChecker{},
	}

	plan, err := PlanApp(context.Background(), opts, "GarageBand")
	if err != nil {
		t.Fatalf("PlanApp failed: %v", err)
	}
	if len(plan.Protected) != 2 {
		t.Fatalf("expected 2 shared_guard protected paths, got %+v", plan.Protected)
	}
	for _, a := range plan.Artifacts {
		if a.Path == gbSupport || a.Path == instLib || a.Path == appleLoops {
			t.Fatalf("protected path or parent directory leaked into Artifacts: %+v", a)
		}
	}
	// Verify safe sibling inside GarageBand folder is still offered while parent dir is protected.
	foundSafeSibling := false
	for _, a := range plan.Artifacts {
		if a.Path == safeSibling {
			foundSafeSibling = true
		}
	}
	if !foundSafeSibling {
		t.Fatalf("expected safe sibling %s to be preserved as selectable artifact", safeSibling)
	}

	// Verify safety.Gate double-lock physically blocks protected path even if directly invoked.
	gate := opts.makeGate(false, []string{instLib, appleLoops})
	res := gate.Execute(safety.MutationItem{Path: instLib, Mode: safety.ModeDirect, Category: "test"})
	if res.Status != safety.ActionError {
		t.Fatalf("expected safety.Gate to block protected path, got %+v", res)
	}
	if _, err := os.Stat(instLib); err != nil {
		t.Fatalf("Instrument Library must still exist: %v", err)
	}
}

func TestBrewCaskLaunchdBootoutAndPkgReceipts(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	appDir := filepath.Join(tmp, "Applications")
	binDir := filepath.Join(tmp, "bin")

	appPath := makeApp(t, appDir, "ToolApp.app")
	agentPlist := filepath.Join(home, "Library", "LaunchAgents", "com.example.tool.agent.plist")
	pkgHelper := filepath.Join(home, "Library", "Application Support", "ToolHelper", "helper.bin")
	writeFile(t, agentPlist, 256)
	writeFile(t, pkgHelper, 1024)
	_ = os.MkdirAll(binDir, 0o755)
	cliLink := filepath.Join(binDir, "toolcli")
	_ = os.Symlink(filepath.Join(appPath, "Contents", "MacOS", "ToolApp"), cliLink)

	runner := &fakeRunner{
		bins: map[string]string{"brew": "/opt/homebrew/bin/brew"},
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			joined := strings.Join(args, " ")
			switch name {
			case "plutil":
				if strings.Contains(joined, "ToolApp.app") {
					return macos.CmdResult{Stdout: plistJSON("com.example.tool", "ToolApp", "ToolApp")}, nil
				}
				if strings.Contains(joined, "agent.plist") {
					return macos.CmdResult{Stdout: `{"Label":"com.example.tool.agent"}`}, nil
				}
			case "brew":
				if strings.Contains(joined, "info --cask") {
					return macos.CmdResult{Stdout: `{"casks":[{"token":"tool-app","artifacts":[{"app":["ToolApp.app"]}]}]}`}, nil
				}
				if strings.Contains(joined, "uninstall --cask tool-app") {
					return macos.CmdResult{Stdout: "Uninstalled"}, nil
				}
			case "pkgutil":
				if joined == "--pkgs" {
					return macos.CmdResult{Stdout: "com.example.tool.pkg\n"}, nil
				}
				if strings.Contains(joined, "--pkg-info") {
					return macos.CmdResult{Stdout: "volume: /\nlocation: \n"}, nil
				}
				if strings.Contains(joined, "--files") {
					rel := strings.TrimPrefix(pkgHelper, "/")
					return macos.CmdResult{Stdout: rel + "\n"}, nil
				}
			case "launchctl":
				return macos.CmdResult{}, nil
			}
			return macos.CmdResult{}, nil
		},
	}

	opts := Options{
		HomeDir:          home,
		AppDirs:          []string{appDir},
		SystemAppDirs:    []string{filepath.Join(tmp, "SysApps")},
		BinDirs:          []string{binDir},
		SystemLibraryDir: filepath.Join(tmp, "Library"),
		Config:           config.DefaultConfig(),
		Runner:           runner,
		ProcessChecker:   fakeProcChecker{},
	}

	plan, err := PlanApp(context.Background(), opts, "com.example.tool")
	if err != nil {
		t.Fatalf("PlanApp failed: %v", err)
	}
	if plan.BrewCaskToken != "tool-app" {
		t.Fatalf("expected brew cask token tool-app, got %q", plan.BrewCaskToken)
	}
	if len(plan.PkgReceipts) != 1 || plan.PkgReceipts[0] != "com.example.tool.pkg" {
		t.Fatalf("unexpected pkg receipts: %+v", plan.PkgReceipts)
	}

	rep := ExecutePlan(context.Background(), opts, plan, nil)
	if rep.BrewAction != "uninstalled" {
		t.Fatalf("expected brew uninstalled, got %q", rep.BrewAction)
	}
	if len(rep.BootoutActions) != 1 || !strings.HasPrefix(rep.BootoutActions[0], "bootout:") {
		t.Fatalf("expected launchctl bootout action, got %+v", rep.BootoutActions)
	}
	if len(rep.PkgForgetActions) != 1 {
		t.Fatalf("expected pkg forget action/hint, got %+v", rep.PkgForgetActions)
	}

	// Verify launchctl bootout occurred before brew uninstall.
	calls := runner.recorded()
	bootIdx, brewIdx := -1, -1
	for i, c := range calls {
		if strings.HasPrefix(c, "launchctl bootout") {
			bootIdx = i
		}
		if strings.HasPrefix(c, "brew uninstall --cask tool-app") {
			brewIdx = i
		}
	}
	if bootIdx == -1 || brewIdx == -1 || bootIdx > brewIdx {
		t.Fatalf("expected bootout before brew uninstall, calls=%v", calls)
	}
	// Verify CLI symlink deleted and agent plist trashed.
	if _, err := os.Lstat(cliLink); !os.IsNotExist(err) {
		t.Fatalf("expected cli symlink removed")
	}
	if _, err := os.Stat(filepath.Join(home, ".Trash", "com.example.tool.agent.plist")); err != nil {
		t.Fatalf("expected LaunchAgent plist trashed: %v", err)
	}
}

func TestScanAndExecuteOrphans(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	appDir := filepath.Join(tmp, "Applications")
	sysAppDir := filepath.Join(tmp, "SysApps")

	makeApp(t, appDir, "InstalledApp.app")
	makeApp(t, sysAppDir, "Notes.app")

	// Should be preserved: installed app, system app, com.apple.*, OrphanIgnoreNames.
	keepInstalled := filepath.Join(home, "Library", "Application Support", "InstalledApp")
	keepApple := filepath.Join(home, "Library", "Preferences", "com.apple.Finder.plist")
	keepIgnored := filepath.Join(home, "Library", "Application Support", "Google")
	writeFile(t, filepath.Join(keepInstalled, "data"), 1024)
	writeFile(t, keepApple, 256)
	writeFile(t, filepath.Join(keepIgnored, "x"), 512)

	// Genuinely orphaned residuals.
	orphanSup := filepath.Join(home, "Library", "Application Support", "GhostLegacyApp")
	orphanCache := filepath.Join(home, "Library", "Caches", "com.ghost.legacy")
	orphanPlist := filepath.Join(home, "Library", "Preferences", "com.ghost.legacy.plist")
	writeFile(t, filepath.Join(orphanSup, "big.bin"), 16384)
	writeFile(t, filepath.Join(orphanCache, "c.bin"), 4096)
	writeFile(t, orphanPlist, 256)

	runner := &fakeRunner{
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			joined := strings.Join(args, " ")
			if name == "plutil" {
				if strings.Contains(joined, "InstalledApp.app") {
					return macos.CmdResult{Stdout: plistJSON("com.example.installed", "InstalledApp", "InstalledApp")}, nil
				}
				if strings.Contains(joined, "Notes.app") {
					return macos.CmdResult{Stdout: plistJSON("com.apple.Notes", "Notes", "Notes")}, nil
				}
			}
			return macos.CmdResult{}, nil
		},
	}

	opts := Options{
		HomeDir:       home,
		AppDirs:       []string{appDir},
		SystemAppDirs: []string{sysAppDir},
		Config:        config.DefaultConfig(),
		Runner:        runner,
		Gate: &safety.Gate{
			HomeDir:  home,
			TrashDir: filepath.Join(home, ".Trash"),
			Now:      time.Now,
		},
	}

	rep := ScanOrphans(context.Background(), opts)
	if rep.ScannedApps != 2 {
		t.Fatalf("expected 2 scanned apps, got %d", rep.ScannedApps)
	}
	if len(rep.Orphans) != 3 {
		t.Fatalf("expected 3 orphans, got %d: %+v", len(rep.Orphans), rep.Orphans)
	}
	if rep.Orphans[0].Path != orphanSup {
		t.Fatalf("expected largest orphan first (%s), got %+v", orphanSup, rep.Orphans)
	}
	for _, o := range rep.Orphans {
		if o.Selected {
			t.Fatalf("orphans must default to Selected=false: %+v", o)
		}
	}

	// Execute only orphanSup & orphanCache; leave orphanPlist intact.
	selected := map[string]bool{
		orphanSup:   true,
		orphanCache: true,
	}
	after := ExecuteOrphans(context.Background(), opts, rep, selected)
	if len(after.Mutations) != 2 || after.TotalReclaimedBytes == 0 {
		t.Fatalf("unexpected ExecuteOrphans report: %+v", after)
	}
	if _, err := os.Stat(filepath.Join(home, ".Trash", "GhostLegacyApp")); err != nil {
		t.Fatalf("expected orphan support dir in Trash: %v", err)
	}
	if _, err := os.Stat(orphanCache); !os.IsNotExist(err) {
		t.Fatalf("expected orphan cache deleted directly")
	}
	if _, err := os.Stat(orphanPlist); err != nil {
		t.Fatalf("unselected orphan plist must remain intact: %v", err)
	}
}

func TestRejectSystemAppUninstall(t *testing.T) {
	_, err := PlanApp(context.Background(), Options{
		HomeDir: t.TempDir(),
		Runner:  &fakeRunner{},
	}, "/System/Applications/Safari.app")
	if err == nil || !strings.Contains(err.Error(), "SIP") {
		t.Fatalf("expected SIP rejection error, got %v", err)
	}
}
