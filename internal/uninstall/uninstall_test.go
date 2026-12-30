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
	mu      sync.Mutex
	running map[string]bool
}

func (f *fakeProcChecker) IsRunning(name string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running[name], nil
}

func (f *fakeProcChecker) setRunning(name string, v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.running == nil {
		f.running = make(map[string]bool)
	}
	f.running[name] = v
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

	proc := &fakeProcChecker{running: map[string]bool{"DemoApp": true}}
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
			case "osascript":
				proc.setRunning("DemoApp", false)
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
		SystemLibraryDir: sysLib,
		Config:           config.DefaultConfig(),
		Runner:           runner,
		ProcessChecker:   proc,
		QuitWaitTimeout:  200 * time.Millisecond,
		QuitPollInterval: 10 * time.Millisecond,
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

	// 3. Purge mode deletes user-domain .app directly, while forcing system-domain .app to Trash-first.
	userAppDir := filepath.Join(home, "Applications")
	appPath2 := makeApp(t, userAppDir, "PurgeApp.app")
	sysAppPath := makeApp(t, appDir, "SysPurgeApp.app")
	runner2 := &fakeRunner{
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			joined := strings.Join(args, " ")
			if name == "plutil" {
				if strings.Contains(joined, "SysPurgeApp.app") {
					return macos.CmdResult{Stdout: plistJSON("com.example.syspurge", "SysPurgeApp", "SysPurgeApp")}, nil
				}
				return macos.CmdResult{Stdout: plistJSON("com.example.purge", "PurgeApp", "PurgeApp")}, nil
			}
			return macos.CmdResult{}, nil
		},
	}
	optsPurge := Options{
		HomeDir:          home,
		AppDirs:          []string{appDir, userAppDir},
		SystemAppDirs:    []string{filepath.Join(tmp, "SysApps")},
		BinDirs:          []string{binDir},
		SystemLibraryDir: sysLib,
		Config:           config.DefaultConfig(),
		Runner:           runner2,
		Purge:            true,
		ProcessChecker:   &fakeProcChecker{},
	}
	plan2, err := PlanApp(context.Background(), optsPurge, "PurgeApp")
	if err != nil {
		t.Fatalf("PlanApp PurgeApp failed: %v", err)
	}
	ExecutePlan(context.Background(), optsPurge, plan2, nil)
	if _, err := os.Stat(appPath2); !os.IsNotExist(err) {
		t.Fatalf("expected user-domain PurgeApp deleted")
	}
	if _, err := os.Stat(filepath.Join(home, ".Trash", "PurgeApp.app")); !os.IsNotExist(err) {
		t.Fatalf("purge mode must delete user-domain app directly, not trash")
	}

	planSys, err := PlanApp(context.Background(), optsPurge, "SysPurgeApp")
	if err != nil {
		t.Fatalf("PlanApp SysPurgeApp failed: %v", err)
	}
	ExecutePlan(context.Background(), optsPurge, planSys, nil)
	if _, err := os.Stat(sysAppPath); !os.IsNotExist(err) {
		t.Fatalf("expected system-domain SysPurgeApp moved out of appDir")
	}
	if _, err := os.Stat(filepath.Join(home, ".Trash", "SysPurgeApp.app")); err != nil {
		t.Fatalf("system-domain artifact must be forced to Trash even when --purge is set: %v", err)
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
		ProcessChecker:   &fakeProcChecker{},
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
		ProcessChecker:   &fakeProcChecker{},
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

	// ExecutePlan dry-run must allow Learn to Play via parent Application Support OwnerTokens match.
	dryOpts := opts
	dryOpts.DryRun = true
	dryRep := ExecutePlan(context.Background(), dryOpts, plan, map[string]bool{safeSibling: true})
	var drySafe *safety.MutationResult
	for i := range dryRep.Mutations {
		if dryRep.Mutations[i].Path == safeSibling {
			drySafe = &dryRep.Mutations[i]
		}
	}
	if drySafe == nil || drySafe.Status != safety.ActionDryRun {
		t.Fatalf("expected dry-run ActionDryRun for safe sibling %s, got %+v", safeSibling, dryRep.Mutations)
	}

	// ExecutePlan live (non-root test clears RequiresSudo on the safe sibling copy) must trash Learn to Play
	// while keeping Instrument Library and Apple Loops untouched.
	livePlan := plan
	livePlan.Artifacts = make([]Artifact, len(plan.Artifacts))
	copy(livePlan.Artifacts, plan.Artifacts)
	for i := range livePlan.Artifacts {
		if livePlan.Artifacts[i].Path == safeSibling {
			livePlan.Artifacts[i].RequiresSudo = false
		}
	}
	liveRep := ExecutePlan(context.Background(), opts, livePlan, map[string]bool{safeSibling: true})
	var liveSafe *safety.MutationResult
	for i := range liveRep.Mutations {
		if liveRep.Mutations[i].Path == safeSibling {
			liveSafe = &liveRep.Mutations[i]
		}
	}
	if liveSafe == nil || liveSafe.Status != safety.ActionTrashed {
		t.Fatalf("expected live ActionTrashed for safe sibling %s, got %+v", safeSibling, liveRep.Mutations)
	}
	if _, err := os.Stat(filepath.Join(home, ".Trash", "Learn to Play")); err != nil {
		t.Fatalf("expected Learn to Play moved to Trash: %v", err)
	}
	if _, err := os.Stat(instLib); err != nil {
		t.Fatalf("Instrument Library must remain untouched: %v", err)
	}
	if _, err := os.Stat(appleLoops); err != nil {
		t.Fatalf("Apple Loops must remain untouched: %v", err)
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
				if strings.Contains(joined, "--only-files --files") {
					rel := strings.TrimPrefix(pkgHelper, "/")
					return macos.CmdResult{Stdout: rel + "\n"}, nil
				}
				if strings.Contains(joined, "--only-dirs --files") {
					return macos.CmdResult{Stdout: "Library\nLibrary/Audio\nusr\nusr/local\nusr/local/bin\n"}, nil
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
		ProcessChecker:   &fakeProcChecker{},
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
	foundPkgHelper := false
	for _, a := range plan.Artifacts {
		for _, bad := range []string{"/Library", "/Library/Audio", "/usr", "/usr/local", "/usr/local/bin"} {
			if a.Path == bad {
				t.Fatalf("shared BOM ancestor leaked into plan.Artifacts: %+v", a)
			}
		}
		if a.Kind == "pkg_file" && a.Selected {
			t.Fatalf("pkg_file must default to Selected=false: %+v", a)
		}
		if a.Path == pkgHelper && a.Kind == "pkg_file" {
			foundPkgHelper = true
		}
	}
	if !foundPkgHelper {
		t.Fatalf("expected leaf pkg_file %s in plan.Artifacts: %+v", pkgHelper, plan.Artifacts)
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
		HomeDir:          home,
		AppDirs:          []string{appDir},
		SystemAppDirs:    []string{sysAppDir},
		SystemLibraryDir: filepath.Join(tmp, "SysLib"),
		Config:           config.DefaultConfig(),
		Runner:           runner,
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
	if _, err := os.Stat(filepath.Join(home, ".Trash", "com.ghost.legacy")); err != nil {
		t.Fatalf("expected orphan cache moved to Trash by default: %v", err)
	}
	if _, err := os.Stat(orphanCache); !os.IsNotExist(err) {
		t.Fatalf("expected orphan cache moved out of Caches")
	}
	if _, err := os.Stat(orphanPlist); err != nil {
		t.Fatalf("unselected orphan plist must remain intact: %v", err)
	}
}

func TestSiblingPrefixCollisionChromeVsCanary(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	appDir := filepath.Join(tmp, "Applications")

	makeApp(t, appDir, "Google Chrome.app")
	canaryApp := makeApp(t, appDir, "Google Chrome Canary.app")

	chromePref := filepath.Join(home, "Library", "Preferences", "com.google.Chrome.plist")
	canaryPref := filepath.Join(home, "Library", "Preferences", "com.google.Chrome.canary.plist")
	canaryCache := filepath.Join(home, "Library", "Caches", "com.google.Chrome.canary")
	canaryAgent := filepath.Join(home, "Library", "LaunchAgents", "com.google.Chrome.canary.agent.plist")
	canaryDashAgent := filepath.Join(home, "Library", "LaunchAgents", "com.google.Chrome.canary-helper.plist")
	canaryPkgHelper := filepath.Join(tmp, "Library", "Google", "CanaryHelper")
	canaryInsideFile := filepath.Join(canaryApp, "Contents", "Info.plist")
	chromeAgent := filepath.Join(home, "Library", "LaunchAgents", "com.google.Chrome.keystone.plist")
	writeFile(t, chromePref, 128)
	writeFile(t, canaryPref, 128)
	writeFile(t, filepath.Join(canaryCache, "c.bin"), 256)
	writeFile(t, canaryAgent, 128)
	writeFile(t, canaryDashAgent, 128)
	writeFile(t, canaryPkgHelper, 256)
	writeFile(t, chromeAgent, 128)

	runner := &fakeRunner{
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			joined := strings.Join(args, " ")
			switch name {
			case "plutil":
				if strings.Contains(joined, "Google Chrome Canary.app") {
					return macos.CmdResult{Stdout: plistJSON("com.google.Chrome.canary", "Google Chrome Canary", "Google Chrome Canary")}, nil
				}
				if strings.Contains(joined, "Google Chrome.app") {
					return macos.CmdResult{Stdout: plistJSON("com.google.Chrome", "Google Chrome", "Google Chrome")}, nil
				}
				if strings.Contains(joined, "keystone.plist") {
					return macos.CmdResult{Stdout: `{"Label":"com.google.Chrome.keystone"}`}, nil
				}
			case "pkgutil":
				if joined == "--pkgs" {
					return macos.CmdResult{Stdout: "com.google.Chrome.canary.pkg\n"}, nil
				}
				if strings.Contains(joined, "--pkg-info") {
					return macos.CmdResult{Stdout: "volume: /\nlocation: \n"}, nil
				}
				if strings.Contains(joined, "--only-files --files") {
					return macos.CmdResult{Stdout: strings.TrimPrefix(canaryInsideFile, "/") + "\n" + strings.TrimPrefix(canaryPkgHelper, "/") + "\n"}, nil
				}
				if strings.Contains(joined, "--only-dirs --files") {
					return macos.CmdResult{Stdout: "Library\nLibrary/Google\n"}, nil
				}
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
		ProcessChecker:   &fakeProcChecker{},
	}

	plan, err := PlanApp(context.Background(), opts, "com.google.Chrome")
	if err != nil {
		t.Fatalf("PlanApp failed: %v", err)
	}
	if len(plan.PkgReceipts) != 0 {
		t.Fatalf("Chrome plan must NOT adopt Canary pkgutil receipt: %+v", plan.PkgReceipts)
	}
	foundChromePref := false
	foundChromeAgent := false
	for _, a := range plan.Artifacts {
		if a.Path == canaryPref || a.Path == canaryCache || a.Path == canaryAgent ||
			a.Path == canaryDashAgent || a.Path == canaryPkgHelper || a.Path == canaryInsideFile {
			t.Fatalf("Canary artifact leaked into Chrome uninstall plan: %+v", a)
		}
		if a.Path == chromePref {
			foundChromePref = true
		}
		if a.Path == chromeAgent {
			foundChromeAgent = true
		}
	}
	if !foundChromePref || !foundChromeAgent {
		t.Fatalf("expected Chrome's own pref and agent in plan, got %+v", plan.Artifacts)
	}
}

func TestTeamIDCodesignFailureFailsClosed(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	appDir := filepath.Join(tmp, "Applications")

	makeApp(t, appDir, "AppA.app")
	makeApp(t, appDir, "AppB.app")
	gcPath := filepath.Join(home, "Library", "Group Containers", "TEAM999.group.demo")
	writeFile(t, filepath.Join(gcPath, "db"), 4096)

	runner := &fakeRunner{
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			joined := strings.Join(args, " ")
			switch name {
			case "plutil":
				if strings.Contains(joined, "AppA.app") {
					return macos.CmdResult{Stdout: plistJSON("com.demo.a", "AppA", "AppA")}, nil
				}
				if strings.Contains(joined, "AppB.app") {
					return macos.CmdResult{Stdout: plistJSON("com.demo.b", "AppB", "AppB")}, nil
				}
			case "codesign":
				if strings.Contains(joined, "AppA.app") {
					return macos.CmdResult{Stderr: "TeamIdentifier=TEAM999\n"}, nil
				}
				return macos.CmdResult{Stderr: "codesign timed out"}, errors.New("exit 1")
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
		ProcessChecker:   &fakeProcChecker{},
	}

	plan, err := PlanApp(context.Background(), opts, "AppA")
	if err != nil {
		t.Fatalf("PlanApp failed: %v", err)
	}
	for _, a := range plan.Artifacts {
		if a.Path == gcPath {
			t.Fatalf("Group Container must NOT be in Artifacts when sibling codesign failed")
		}
	}
	foundUncertain := false
	for _, p := range plan.Protected {
		if p.Path == gcPath && p.GuardSource == "team_id_uncertain" {
			foundUncertain = true
		}
	}
	if !foundUncertain {
		t.Fatalf("expected team_id_uncertain protection for %s, got %+v", gcPath, plan.Protected)
	}
}

func TestNestedSubfolderAppNotFlaggedAsOrphan(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	appDir := filepath.Join(tmp, "Applications")

	makeApp(t, filepath.Join(appDir, "Python 3.14"), "IDLE.app")
	idlePref := filepath.Join(home, "Library", "Preferences", "org.python.IDLE.plist")
	idleSup := filepath.Join(home, "Library", "Application Support", "IDLE")
	writeFile(t, idlePref, 128)
	writeFile(t, filepath.Join(idleSup, "recent.txt"), 128)

	runner := &fakeRunner{
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			if name == "plutil" && strings.Contains(strings.Join(args, " "), "IDLE.app") {
				return macos.CmdResult{Stdout: plistJSON("org.python.IDLE", "IDLE", "Python")}, nil
			}
			return macos.CmdResult{}, nil
		},
	}

	rep := ScanOrphans(context.Background(), Options{
		HomeDir:          home,
		AppDirs:          []string{appDir},
		SystemAppDirs:    []string{filepath.Join(tmp, "SysApps")},
		SystemLibraryDir: filepath.Join(tmp, "SysLib"),
		Config:           config.DefaultConfig(),
		Runner:           runner,
	})
	if rep.ScannedApps != 1 {
		t.Fatalf("expected nested IDLE.app to be scanned, got ScannedApps=%d", rep.ScannedApps)
	}
	for _, o := range rep.Orphans {
		if o.Path == idlePref || o.Path == idleSup {
			t.Fatalf("nested app artifact falsely flagged as orphan: %+v", o)
		}
	}
}

func TestQuitTimeoutSkipsDataArtifacts(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	appDir := filepath.Join(tmp, "Applications")

	makeApp(t, appDir, "StubbornApp.app")
	supPath := filepath.Join(home, "Library", "Application Support", "StubbornApp")
	writeFile(t, filepath.Join(supPath, "state.db"), 2048)

	runner := &fakeRunner{
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			if name == "plutil" {
				return macos.CmdResult{Stdout: plistJSON("com.example.stubborn", "StubbornApp", "StubbornApp")}, nil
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
		ProcessChecker:   &fakeProcChecker{running: map[string]bool{"StubbornApp": true}},
		QuitWaitTimeout:  10 * time.Millisecond,
		QuitPollInterval: 2 * time.Millisecond,
	}

	plan, err := PlanApp(context.Background(), opts, "StubbornApp")
	if err != nil {
		t.Fatalf("PlanApp failed: %v", err)
	}
	rep := ExecutePlan(context.Background(), opts, plan, nil)
	if _, err := os.Stat(supPath); err != nil {
		t.Fatalf("Application Support must remain untouched when app does not quit: %v", err)
	}
	foundSkip := false
	for _, m := range rep.Mutations {
		if m.Path == supPath && m.Status == safety.ActionSkipped && strings.Contains(m.Message, "quit timeout") {
			foundSkip = true
		}
	}
	if !foundSkip {
		t.Fatalf("expected skip mutation for %s due to quit timeout, got %+v", supPath, rep.Mutations)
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

func TestResolveDuplicateAppNamesReportsBothPaths(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	userApps := filepath.Join(home, "Applications")

	outerApp := makeApp(t, filepath.Join(userApps, "CrossOver"), "Loxone Config.app")
	innerApp := makeApp(t, filepath.Join(userApps, "CrossOver", "Loxone", "LoxoneConfig"), "Loxone Config.app")

	runner := &fakeRunner{
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			if name == "plutil" {
				joined := strings.Join(args, " ")
				if strings.Contains(joined, innerApp) {
					return macos.CmdResult{Stdout: plistJSON("com.codeweavers.helper.inner", "Loxone Config", "Menu Helper")}, nil
				}
				return macos.CmdResult{Stdout: plistJSON("com.codeweavers.helper.outer", "Loxone Config", "Menu Helper")}, nil
			}
			return macos.CmdResult{}, nil
		},
	}

	opts := Options{
		HomeDir:          home,
		AppDirs:          []string{userApps},
		SystemAppDirs:    []string{filepath.Join(tmp, "SysApps")},
		SystemLibraryDir: filepath.Join(tmp, "Library"),
		Config:           config.DefaultConfig(),
		Runner:           runner,
		ProcessChecker:   &fakeProcChecker{},
	}

	_, err := PlanApp(context.Background(), opts, "Loxone Config")
	if err == nil {
		t.Fatalf("expected ambiguity error for duplicate name")
	}
	if !strings.Contains(err.Error(), outerApp) || !strings.Contains(err.Error(), innerApp) {
		t.Fatalf("expected both paths in ambiguity error, got: %v", err)
	}

	plan, err := PlanApp(context.Background(), opts, innerApp)
	if err != nil {
		t.Fatalf("expected exact path resolution to succeed, got: %v", err)
	}
	if filepath.Clean(plan.App.Path) != filepath.Clean(innerApp) {
		t.Fatalf("resolved wrong app: got %q want %q", plan.App.Path, innerApp)
	}
}

func TestEmptyWrapperDirCleanup(t *testing.T) {
	t.Run("nested empty with DS_Store trashes top wrapper dir", func(t *testing.T) {
		tmp := t.TempDir()
		home := filepath.Join(tmp, "home")
		userApps := filepath.Join(home, "Applications")
		wrapper := filepath.Join(userApps, "CrossOver")
		appPath := makeApp(t, filepath.Join(wrapper, "Loxone", "LoxoneConfig"), "Web.app")
		writeFile(t, filepath.Join(wrapper, ".DS_Store"), 16)

		opts := Options{
			HomeDir:          home,
			AppDirs:          []string{userApps},
			SystemAppDirs:    []string{filepath.Join(tmp, "SysApps")},
			SystemLibraryDir: filepath.Join(tmp, "Library"),
			Config:           config.DefaultConfig(),
			Runner:           &fakeRunner{},
			ProcessChecker:   &fakeProcChecker{},
		}
		plan, err := PlanApp(context.Background(), opts, appPath)
		if err != nil {
			t.Fatalf("PlanApp failed: %v", err)
		}

		// Dry-run must report empty_wrapper_dir without touching disk.
		dryOpts := opts
		dryOpts.DryRun = true
		dryRep := ExecutePlan(context.Background(), dryOpts, plan, nil)
		foundDry := false
		for _, m := range dryRep.Mutations {
			if m.Category == "empty_wrapper_dir" && m.Path == wrapper && m.Status == safety.ActionDryRun {
				foundDry = true
			}
		}
		if !foundDry {
			t.Fatalf("expected dry-run empty_wrapper_dir for %s, got %+v", wrapper, dryRep.Mutations)
		}
		if _, err := os.Stat(wrapper); err != nil {
			t.Fatalf("dry-run must not remove wrapper dir: %v", err)
		}

		// Live execution moves CrossOver wrapper dir to Trash and leaves ~/Applications intact.
		rep := ExecutePlan(context.Background(), opts, plan, nil)
		foundTrash := false
		for _, m := range rep.Mutations {
			if m.Category == "empty_wrapper_dir" && m.Path == wrapper && m.Status == safety.ActionTrashed {
				foundTrash = true
			}
		}
		if !foundTrash {
			t.Fatalf("expected trashed empty_wrapper_dir for %s, got %+v", wrapper, rep.Mutations)
		}
		if _, err := os.Stat(wrapper); !os.IsNotExist(err) {
			t.Fatalf("expected wrapper dir moved to Trash")
		}
		if _, err := os.Stat(userApps); err != nil {
			t.Fatalf("user Applications root must remain intact: %v", err)
		}
	})

	t.Run("sibling file prevents wrapper dir removal", func(t *testing.T) {
		tmp := t.TempDir()
		home := filepath.Join(tmp, "home")
		userApps := filepath.Join(home, "Applications")
		wrapper := filepath.Join(userApps, "Python 3.14")
		appPath := makeApp(t, wrapper, "IDLE.app")
		writeFile(t, filepath.Join(wrapper, "Install Certificates.command"), 64)

		opts := Options{
			HomeDir:          home,
			AppDirs:          []string{userApps},
			SystemAppDirs:    []string{filepath.Join(tmp, "SysApps")},
			SystemLibraryDir: filepath.Join(tmp, "Library"),
			Config:           config.DefaultConfig(),
			Runner:           &fakeRunner{},
			ProcessChecker:   &fakeProcChecker{},
		}
		plan, err := PlanApp(context.Background(), opts, appPath)
		if err != nil {
			t.Fatalf("PlanApp failed: %v", err)
		}
		rep := ExecutePlan(context.Background(), opts, plan, nil)
		for _, m := range rep.Mutations {
			if m.Category == "empty_wrapper_dir" {
				t.Fatalf("must not remove wrapper dir when sibling file exists: %+v", m)
			}
		}
		if _, err := os.Stat(wrapper); err != nil {
			t.Fatalf("wrapper dir must remain intact: %v", err)
		}
	})

	t.Run("direct child of AppDirs never removes root", func(t *testing.T) {
		tmp := t.TempDir()
		home := filepath.Join(tmp, "home")
		userApps := filepath.Join(home, "Applications")
		appPath := makeApp(t, userApps, "Solo.app")

		opts := Options{
			HomeDir:          home,
			AppDirs:          []string{userApps},
			SystemAppDirs:    []string{filepath.Join(tmp, "SysApps")},
			SystemLibraryDir: filepath.Join(tmp, "Library"),
			Config:           config.DefaultConfig(),
			Runner:           &fakeRunner{},
			ProcessChecker:   &fakeProcChecker{},
		}
		plan, err := PlanApp(context.Background(), opts, appPath)
		if err != nil {
			t.Fatalf("PlanApp failed: %v", err)
		}
		rep := ExecutePlan(context.Background(), opts, plan, nil)
		for _, m := range rep.Mutations {
			if m.Category == "empty_wrapper_dir" {
				t.Fatalf("must never remove AppDirs root: %+v", m)
			}
		}
		if _, err := os.Stat(userApps); err != nil {
			t.Fatalf("AppDirs root must remain intact: %v", err)
		}
	})
}

func TestPkgForgetRequiresAppSelected(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	appDir := filepath.Join(tmp, "Applications")
	appPath := makeApp(t, appDir, "PkgApp.app")
	cacheDir := filepath.Join(home, "Library", "Caches", "com.example.pkgapp")
	writeFile(t, filepath.Join(cacheDir, "data.bin"), 256)

	runner := &fakeRunner{
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			joined := strings.Join(args, " ")
			if name == "plutil" {
				return macos.CmdResult{Stdout: plistJSON("com.example.pkgapp", "PkgApp", "PkgApp")}, nil
			}
			if name == "pkgutil" && joined == "--pkgs" {
				return macos.CmdResult{Stdout: "com.example.pkgapp.pkg\n"}, nil
			}
			if name == "pkgutil" && strings.Contains(joined, "--pkg-info") {
				return macos.CmdResult{Stdout: "volume: /\nlocation: \n"}, nil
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
		ProcessChecker:   &fakeProcChecker{},
	}
	plan, err := PlanApp(context.Background(), opts, appPath)
	if err != nil {
		t.Fatalf("PlanApp failed: %v", err)
	}
	if len(plan.PkgReceipts) != 1 {
		t.Fatalf("expected 1 pkg receipt, got %+v", plan.PkgReceipts)
	}

	// Partial selection (cache only, app NOT selected) -> must NOT forget pkg receipts (dry-run or live).
	dryOpts := opts
	dryOpts.DryRun = true
	dryPartial := ExecutePlan(context.Background(), dryOpts, plan, map[string]bool{cacheDir: true})
	if len(dryPartial.PkgForgetActions) != 0 {
		t.Fatalf("expected no PkgForgetActions for partial dry-run, got %+v", dryPartial.PkgForgetActions)
	}
	livePartial := ExecutePlan(context.Background(), opts, plan, map[string]bool{cacheDir: true})
	if len(livePartial.PkgForgetActions) != 0 {
		t.Fatalf("expected no PkgForgetActions for partial live run, got %+v", livePartial.PkgForgetActions)
	}

	// Full selection (includes app) -> PkgForgetActions executes normally.
	full := ExecutePlan(context.Background(), dryOpts, plan, nil)
	if len(full.PkgForgetActions) != 1 {
		t.Fatalf("expected 1 PkgForgetAction when app is selected, got %+v", full.PkgForgetActions)
	}
}

func TestScanOrphansWebKitAndPrefCompanions(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	appDir := filepath.Join(tmp, "Applications")
	sysAppDir := filepath.Join(tmp, "SysApps")

	makeApp(t, appDir, "InstalledApp.app")

	// WebKit entries: system infra, Apple, installed app must be skipped; ghost app detected.
	writeFile(t, filepath.Join(home, "Library", "WebKit", "Databases", "index.db"), 128)
	writeFile(t, filepath.Join(home, "Library", "WebKit", "WebPush", "state"), 128)
	writeFile(t, filepath.Join(home, "Library", "WebKit", "com.apple.TV", "data"), 128)
	writeFile(t, filepath.Join(home, "Library", "WebKit", "com.example.installed", "cache"), 128)
	ghostWebKit := filepath.Join(home, "Library", "WebKit", "com.ghost.legacy")
	writeFile(t, filepath.Join(ghostWebKit, "data"), 512)

	// Preferences companion files.
	ghostLicense := filepath.Join(home, "Library", "Preferences", "com.ghost.legacy.license")
	ghostSHA := filepath.Join(home, "Library", "Preferences", "com.ghost.legacy.sha256")
	writeFile(t, ghostLicense, 64)
	writeFile(t, ghostSHA, 64)
	// Must be skipped: installed app, Apple, non-reverse-DNS, unsupported ext, directory.
	writeFile(t, filepath.Join(home, "Library", "Preferences", "com.example.installed.license"), 64)
	writeFile(t, filepath.Join(home, "Library", "Preferences", "com.apple.logic.pro.license"), 64)
	writeFile(t, filepath.Join(home, "Library", "Preferences", "notes.license"), 64)
	writeFile(t, filepath.Join(home, "Library", "Preferences", "com.ghost.legacy.bak"), 64)
	if err := os.MkdirAll(filepath.Join(home, "Library", "Preferences", "com.ghost.dir.license"), 0o755); err != nil {
		t.Fatal(err)
	}

	runner := &fakeRunner{
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			if name == "plutil" && strings.Contains(strings.Join(args, " "), "InstalledApp.app") {
				return macos.CmdResult{Stdout: plistJSON("com.example.installed", "InstalledApp", "InstalledApp")}, nil
			}
			return macos.CmdResult{}, nil
		},
	}

	rep := ScanOrphans(context.Background(), Options{
		HomeDir:          home,
		AppDirs:          []string{appDir},
		SystemAppDirs:    []string{sysAppDir},
		SystemLibraryDir: filepath.Join(tmp, "SysLib"),
		Config:           config.DefaultConfig(),
		Runner:           runner,
	})

	want := map[string]bool{
		ghostWebKit:  true,
		ghostLicense: true,
		ghostSHA:     true,
	}
	if len(rep.Orphans) != len(want) {
		t.Fatalf("expected exactly %d orphans, got %d: %+v", len(want), len(rep.Orphans), rep.Orphans)
	}
	for _, o := range rep.Orphans {
		if !want[o.Path] {
			t.Fatalf("unexpected orphan detected: %+v", o)
		}
		if o.Mode != safety.ModeTrash {
			t.Fatalf("expected ModeTrash for %s, got %s", o.Path, o.Mode)
		}
		if o.Selected {
			t.Fatalf("expected Selected=false for %s", o.Path)
		}
	}
}

func TestListInstalledAppsSortedBySizeDesc(t *testing.T) {
	tmp := t.TempDir()
	appDir := filepath.Join(tmp, "Applications")

	smallApp := makeApp(t, appDir, "AlphaSmall.app")
	writeFile(t, filepath.Join(smallApp, "Contents", "data.bin"), 4096)

	largeApp := makeApp(t, appDir, "ZetaLarge.app")
	writeFile(t, filepath.Join(largeApp, "Contents", "data.bin"), 65536)

	tieB := makeApp(t, appDir, "BravoTie.app")
	writeFile(t, filepath.Join(tieB, "Contents", "data.bin"), 16384)

	tieA := makeApp(t, appDir, "CharlieTie.app")
	writeFile(t, filepath.Join(tieA, "Contents", "data.bin"), 16384)

	apps := ListInstalledApps(context.Background(), Options{
		HomeDir:       filepath.Join(tmp, "home"),
		AppDirs:       []string{appDir},
		SystemAppDirs: []string{filepath.Join(tmp, "SysApps")},
		Config:        config.DefaultConfig(),
		Runner:        &fakeRunner{},
	})
	if len(apps) != 4 {
		t.Fatalf("expected 4 apps, got %d", len(apps))
	}
	want := []string{"ZetaLarge", "BravoTie", "CharlieTie", "AlphaSmall"}
	for i, w := range want {
		if apps[i].Name != w {
			t.Fatalf("index %d: got %q (%d B), want %q (all=%+v)", i, apps[i].Name, apps[i].Bytes, w, apps)
		}
	}
}

func TestScanOrphansInputMethodsBaselineAndVendorPrefix(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	appDir := filepath.Join(tmp, "Applications")
	sysAppDir := filepath.Join(tmp, "SysApps")
	sysLib := filepath.Join(tmp, "SysLib")

	// Input Methods (must be indexed read-only for orphans, never listed by ListInstalledApps).
	makeApp(t, filepath.Join(sysLib, "Input Methods"), "CustomIME.app")
	makeApp(t, filepath.Join(home, "Library", "Input Methods"), "UserIME.app")

	// Regular installed apps.
	makeApp(t, appDir, "Microsoft Word.app")
	makeApp(t, appDir, "Dropbox.app")
	makeApp(t, appDir, "Open Tool.app")

	runner := &fakeRunner{
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			joined := strings.Join(args, " ")
			if name != "plutil" {
				return macos.CmdResult{}, nil
			}
			switch {
			case strings.Contains(joined, "CustomIME.app"):
				return macos.CmdResult{Stdout: plistJSON("com.example.customime", "CustomIME", "CustomIME")}, nil
			case strings.Contains(joined, "UserIME.app"):
				return macos.CmdResult{Stdout: plistJSON("com.example.userime", "UserIME", "UserIME")}, nil
			case strings.Contains(joined, "Microsoft Word.app"):
				return macos.CmdResult{Stdout: plistJSON("com.microsoft.Word", "Microsoft Word", "Microsoft Word")}, nil
			case strings.Contains(joined, "Dropbox.app"):
				return macos.CmdResult{Stdout: plistJSON("com.getdropbox.dropbox", "Dropbox", "Dropbox")}, nil
			case strings.Contains(joined, "Open Tool.app"):
				return macos.CmdResult{Stdout: plistJSON("com.example.opentool", "Open Tool", "OpenTool")}, nil
			}
			return macos.CmdResult{}, nil
		},
	}

	// Empty OrphanIgnoreNames verifies built-in baseline cannot be erased by config.
	opts := Options{
		HomeDir:          home,
		AppDirs:          []string{appDir},
		SystemAppDirs:    []string{sysAppDir},
		SystemLibraryDir: sysLib,
		Config:           config.Config{},
		Runner:           runner,
	}

	listed := ListInstalledApps(context.Background(), opts)
	if len(listed) != 3 {
		t.Fatalf("ListInstalledApps must exclude Input Methods; got %d apps: %+v", len(listed), listed)
	}
	for _, a := range listed {
		if a.Name == "CustomIME" || a.Name == "UserIME" {
			t.Fatalf("Input Method leaked into ListInstalledApps: %+v", a)
		}
	}

	// Must be skipped.
	writeFile(t, filepath.Join(home, "Library", "Caches", "CustomIME", "cache"), 64)
	writeFile(t, filepath.Join(home, "Library", "Application Support", "UserIME", "data"), 64)
	writeFile(t, filepath.Join(home, "Library", "Application Support", "iCloud", "data"), 64)
	writeFile(t, filepath.Join(home, "Library", "Application Support", "ContextStoreAgent", "db"), 64)
	writeFile(t, filepath.Join(home, "Library", "Application Support", "go", "telemetry"), 64)
	writeFile(t, filepath.Join(home, "Library", "Application Support", "Microsoft", "shared"), 64)
	writeFile(t, filepath.Join(home, "Library", "Caches", "Microsoft AutoUpdate", "state"), 64)
	writeFile(t, filepath.Join(home, "Library", "Caches", "DropboxUpdater", "state"), 64)
	writeFile(t, filepath.Join(home, "Library", "Caches", "DropboxUpdateClient", "state"), 64)
	writeFile(t, filepath.Join(home, "Library", "Caches", "com.dropbox.DropboxUpdater", "state"), 64)

	// Must still be detected (zero false negatives).
	wantOrphans := map[string]bool{
		filepath.Join(home, "Library", "Application Support", "Microsoft Edge"): true,
		filepath.Join(home, "Library", "Caches", "OldGhostUpdater"):             true,
		filepath.Join(home, "Library", "Caches", "com.ghost.go.tool"):           true,
		filepath.Join(home, "Library", "Application Support", "Open"):           true,
	}
	for p := range wantOrphans {
		writeFile(t, filepath.Join(p, "data"), 128)
	}

	rep := ScanOrphans(context.Background(), opts)
	if len(rep.Orphans) != len(wantOrphans) {
		t.Fatalf("expected exactly %d orphans, got %d: %+v", len(wantOrphans), len(rep.Orphans), rep.Orphans)
	}
	for _, o := range rep.Orphans {
		if !wantOrphans[o.Path] {
			t.Fatalf("unexpected orphan detected: %+v", o)
		}
	}
}

func TestExecutePlanWithSudoAuthenticated(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("must run as non-root to test SudoAuthenticated delegation")
	}
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	appDir := filepath.Join(tmp, "Applications")
	sysLib := filepath.Join(tmp, "SysLib")
	appPath := makeApp(t, appDir, "PrivApp.app")
	daemonPlist := filepath.Join(sysLib, "LaunchDaemons", "com.example.priv.daemon.plist")
	writeFile(t, daemonPlist, 64)

	plan := Plan{
		App: macos.AppBundle{
			Name:     "PrivApp",
			BundleID: "com.example.priv",
			Path:     appPath,
		},
		PkgReceipts: []string{"com.example.priv.pkg"},
		Artifacts: []Artifact{
			{
				Path:         appPath,
				Kind:         "app",
				Domain:       "system",
				Mode:         safety.ModeTrash,
				Selected:     true,
				RequiresSudo: true,
			},
			{
				Path:         daemonPlist,
				Kind:         "launch_daemon",
				Domain:       "system",
				Mode:         safety.ModeTrash,
				Selected:     true,
				RequiresSudo: true,
			},
		},
	}

	var sudoCalls [][]string
	var runnerCalls []string
	runner := &fakeRunner{
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			runnerCalls = append(runnerCalls, name+" "+strings.Join(args, " "))
			return macos.CmdResult{}, nil
		},
	}
	baseOpts := Options{
		HomeDir:          home,
		AppDirs:          []string{appDir},
		SystemAppDirs:    []string{filepath.Join(tmp, "SysApps")},
		SystemLibraryDir: sysLib,
		Config:           config.DefaultConfig(),
		Runner:           runner,
		Gate: &safety.Gate{
			HomeDir:  home,
			TrashDir: filepath.Join(home, ".Trash"),
			Now:      time.Now,
			SudoRunner: func(args ...string) error {
				cp := make([]string, len(args))
				copy(cp, args)
				sudoCalls = append(sudoCalls, cp)
				return nil
			},
		},
	}

	needed := SelectionNeedsSudo(baseOpts, plan, nil)
	if len(needed) != 3 {
		t.Fatalf("expected 3 sudo items (app, daemon, pkgutil), got %+v", needed)
	}

	// Without SudoAuthenticated: privileged items skipped and pkgutil is withheld (app not removed).
	unauthed := ExecutePlan(context.Background(), baseOpts, plan, nil)
	if len(sudoCalls) != 0 || len(runnerCalls) != 0 {
		t.Fatalf("expected zero sudo/runner calls when unauthenticated: sudo=%v runner=%v", sudoCalls, runnerCalls)
	}
	if len(unauthed.PkgForgetActions) != 0 {
		t.Fatalf("expected no pkgutil action when privileged app was skipped, got %+v", unauthed.PkgForgetActions)
	}
	if len(unauthed.Warnings) == 0 || !strings.Contains(unauthed.Warnings[0], "requires sudo") {
		t.Fatalf("expected sudo warning when unauthenticated, got %+v", unauthed.Warnings)
	}

	// With SudoAuthenticated: Gate uses SudoRunner for app + daemon, runner executes sudo -n bootout & pkgutil.
	authedOpts := baseOpts
	authedOpts.SudoAuthenticated = true
	authed := ExecutePlan(context.Background(), authedOpts, plan, nil)
	if len(sudoCalls) != 2 {
		t.Fatalf("expected 2 Gate sudo calls (app + daemon), got %v", sudoCalls)
	}
	for _, call := range sudoCalls {
		if len(call) < 4 || call[0] != "/bin/mv" || call[1] != "--" {
			t.Fatalf("expected /bin/mv -- <src> <dst>, got %v", call)
		}
	}
	wantBootout := "sudo -n launchctl bootout system " + daemonPlist
	wantPkg := "sudo -n pkgutil --forget com.example.priv.pkg"
	gotBootout, gotPkg := false, false
	for _, rc := range runnerCalls {
		if rc == wantBootout {
			gotBootout = true
		}
		if rc == wantPkg {
			gotPkg = true
		}
	}
	if !gotBootout || !gotPkg {
		t.Fatalf("expected runner calls %q and %q, got %v", wantBootout, wantPkg, runnerCalls)
	}
	if len(authed.PkgForgetActions) != 1 || !strings.HasPrefix(authed.PkgForgetActions[0], "forgot: ") {
		t.Fatalf("expected forgot pkgutil action when authenticated, got %+v", authed.PkgForgetActions)
	}
}

func TestPlanAppDetectsNonWritableParentRequiresSudo(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("must run as non-root to test read-only parent detection")
	}
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	appDir := filepath.Join(tmp, "Applications")
	roParent := filepath.Join(appDir, "ReadOnlyDir")
	roApp := makeApp(t, roParent, "LockedApp.app")
	if err := os.Chmod(roParent, 0o555); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(roParent, 0o755) }()

	writableApp := makeApp(t, appDir, "WritableApp.app")

	opts := Options{
		HomeDir:          home,
		AppDirs:          []string{appDir},
		SystemAppDirs:    []string{filepath.Join(tmp, "SysApps")},
		SystemLibraryDir: filepath.Join(tmp, "SysLib"),
		Config:           config.DefaultConfig(),
		Runner:           &fakeRunner{},
	}

	lockedPlan, err := PlanApp(context.Background(), opts, roApp)
	if err != nil {
		t.Fatalf("PlanApp locked failed: %v", err)
	}
	var lockedArt *Artifact
	for i := range lockedPlan.Artifacts {
		if lockedPlan.Artifacts[i].Kind == "app" {
			lockedArt = &lockedPlan.Artifacts[i]
			break
		}
	}
	if lockedArt == nil || !lockedArt.RequiresSudo {
		t.Fatalf("expected LockedApp.app artifact RequiresSudo=true, got %+v", lockedArt)
	}
	if needed := SelectionNeedsSudo(opts, lockedPlan, nil); len(needed) == 0 || needed[0] != roApp {
		t.Fatalf("expected SelectionNeedsSudo to include %s, got %+v", roApp, needed)
	}

	writablePlan, err := PlanApp(context.Background(), opts, writableApp)
	if err != nil {
		t.Fatalf("PlanApp writable failed: %v", err)
	}
	for _, art := range writablePlan.Artifacts {
		if art.Kind == "app" && art.RequiresSudo {
			t.Fatalf("expected WritableApp.app artifact RequiresSudo=false, got %+v", art)
		}
	}
}
