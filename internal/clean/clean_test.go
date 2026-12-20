package clean

import (
	"bytes"
	"context"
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

type fakeProcChecker struct {
	running map[string]bool
}

func (f fakeProcChecker) IsRunning(name string) (bool, error) {
	return f.running[name], nil
}

type fakeVols struct{}

func (fakeVols) GetAPFSMetrics(_ context.Context, m string) (macos.VolumeMetrics, error) {
	return macos.ComputeVolumeMetrics(m, 1_000_000_000, 500_000_000, 500_000_000), nil
}
func (fakeVols) GetSwapUsage(_ context.Context) (macos.SwapUsage, error) { return macos.SwapUsage{}, nil }
func (fakeVols) GetMountedVolumes(_ context.Context) ([]macos.MountedVolume, error) {
	return nil, nil
}

func writeFileSize(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("z"), size), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestCleanDryRunZeroMutationAndGuards(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	// Tier 2 paths.
	shipIt := filepath.Join(home, "Library", "Caches", "com.todesktop.230313mzl4w4u92.ShipIt", "update.zip")
	codexTmp := filepath.Join(home, ".cache", "codex-runtimes", "codex-runtime-install-123", "tmp.bin")
	bigLog := filepath.Join(home, ".gemini", "antigravity", "brain", "b1", ".system_generated", "tasks", "task-1.log")
	smallLog := filepath.Join(home, ".gemini", "antigravity", "brain", "b1", ".system_generated", "tasks", "task-2.log")
	claudeCache := filepath.Join(home, "Library", "Application Support", "Claude", "Cache", "data")
	claudeVM := filepath.Join(home, "Library", "Application Support", "Claude", "vm_bundles", "vm.img")
	writeFileSize(t, shipIt, 64*1024)
	writeFileSize(t, codexTmp, 32*1024)
	writeFileSize(t, bigLog, 1_100_000)
	writeFileSize(t, smallLog, 10_000)
	writeFileSize(t, claudeCache, 16*1024)
	writeFileSize(t, claudeVM, 128*1024)

	// Tier 3 projects: one stale, one active.
	projRoot := filepath.Join(home, "projects")
	staleProj := filepath.Join(projRoot, "old-app")
	activeProj := filepath.Join(projRoot, "new-app")
	writeFileSize(t, filepath.Join(staleProj, "package.json"), 32)
	writeFileSize(t, filepath.Join(staleProj, "src", "main.go"), 100)
	writeFileSize(t, filepath.Join(staleProj, "node_modules", "pkg", "index.js"), 64*1024)
	writeFileSize(t, filepath.Join(activeProj, "package.json"), 32)
	writeFileSize(t, filepath.Join(activeProj, "src", "main.go"), 100)
	writeFileSize(t, filepath.Join(activeProj, "node_modules", "pkg", "index.js"), 64*1024)

	oldTime := now.Add(-60 * 24 * time.Hour)
	_ = os.Chtimes(staleProj, oldTime, oldTime)
	_ = os.Chtimes(filepath.Join(staleProj, "package.json"), oldTime, oldTime)
	_ = os.Chtimes(filepath.Join(staleProj, "src"), oldTime, oldTime)
	_ = os.Chtimes(filepath.Join(staleProj, "src", "main.go"), oldTime, oldTime)
	_ = os.Chtimes(filepath.Join(activeProj, "src", "main.go"), now.Add(-2*24*time.Hour), now.Add(-2*24*time.Hour))

	runner := &fakeRunner{
		bins: map[string]string{
			"brew":  "/opt/homebrew/bin/brew",
			"conda": "/opt/homebrew/bin/conda",
			"pip3":  "/usr/bin/pip3",
			"npm":   "/opt/homebrew/bin/npm",
			"go":    "/opt/homebrew/bin/go",
			"uv":    "/opt/homebrew/bin/uv",
		},
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			if name == "tmutil" {
				return macos.CmdResult{Stdout: "com.apple.TimeMachine.1.local\ncom.apple.TimeMachine.2.local\ncom.apple.TimeMachine.3.local\n"}, nil
			}
			t.Errorf("dry-run must NOT execute mutating command: %s %v", name, args)
			return macos.CmdResult{}, nil
		},
	}

	gate := &safety.Gate{
		DryRun:         true,
		HomeDir:        home,
		TrashDir:       filepath.Join(home, ".Trash"),
		ProcessChecker: fakeProcChecker{running: map[string]bool{"Claude": true}},
		Now:            func() time.Time { return now },
	}

	cfg := config.Config{
		ProjectRoots:          []string{projRoot},
		StaleProjectDays:      30,
		SnapshotWarnThreshold: 3,
		OversizedLogMB:        1,
	}

	rep, err := Run(context.Background(), Options{
		DryRun:          true,
		IncludeProjects: true,
		IncludeGoCache:  true,
		IncludeUVCache:  true,
		HomeDir:         home,
		Config:          cfg,
		Runner:          runner,
		Volumes:         fakeVols{},
		Gate:            gate,
		Now:             func() time.Time { return now },
		HasRootOwnedFn:  func(_ string) (bool, error) { return true, nil },
	})
	if err != nil {
		t.Fatalf("clean Run dry-run failed: %v", err)
	}

	// Verify npm warned about root-owned files.
	var foundNPMWarn, foundGoDry, foundUVDry bool
	for _, pm := range rep.PackageManagers {
		if pm.Tool == "npm" && pm.Status == "warn" && strings.Contains(pm.Message, "chown") {
			foundNPMWarn = true
		}
		if pm.Tool == "go" && pm.Status == "dry_run" {
			foundGoDry = true
		}
		if pm.Tool == "uv" && pm.Status == "dry_run" {
			foundUVDry = true
		}
	}
	if !foundNPMWarn || !foundGoDry || !foundUVDry {
		t.Fatalf("unexpected package manager results: %+v", rep.PackageManagers)
	}

	// Verify Claude cache was skipped due to running process, and smallLog ignored.
	var foundClaudeSkip, foundBigLog bool
	for _, m := range rep.Mutations {
		if m.Category == "claude_cache" && m.Status == safety.ActionSkipped {
			foundClaudeSkip = true
		}
		if m.Path == bigLog && m.Status == safety.ActionDryRun {
			foundBigLog = true
		}
		if m.Path == smallLog {
			t.Fatalf("smallLog should NOT be targeted: %+v", m)
		}
	}
	if !foundClaudeSkip || !foundBigLog {
		t.Fatalf("expected Claude skip & bigLog dry-run, got mutations=%+v", rep.Mutations)
	}

	// Verify Advisory reported vm_bundles and never deleted it.
	if len(rep.Advisories) != 1 || rep.Advisories[0].Path != filepath.Dir(claudeVM) {
		t.Fatalf("unexpected advisories: %+v", rep.Advisories)
	}
	if _, err := os.Stat(claudeVM); err != nil {
		t.Fatalf("vm_bundles must never be deleted: %v", err)
	}

	// Verify only stale project detected.
	if len(rep.ProjectArtifacts) != 1 || rep.ProjectArtifacts[0].ProjectDir != staleProj {
		t.Fatalf("expected only stale project artifact, got %+v", rep.ProjectArtifacts)
	}
	// Verify file still exists after dry-run.
	if _, err := os.Stat(shipIt); err != nil {
		t.Fatalf("dry-run deleted ShipIt file: %v", err)
	}
	if len(rep.SmartAlerts) < 2 {
		t.Fatalf("expected snapshot + vm_bundles smart alerts, got %+v", rep.SmartAlerts)
	}
}

func TestCleanLiveDeletesConfirmedStaleProjectOnly(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	projRoot := filepath.Join(home, "projects")
	staleProj := filepath.Join(projRoot, "old-app")
	nm := filepath.Join(staleProj, "node_modules")
	venv := filepath.Join(staleProj, ".venv")
	writeFileSize(t, filepath.Join(staleProj, "package.json"), 32)
	writeFileSize(t, filepath.Join(staleProj, "main.py"), 100)
	writeFileSize(t, filepath.Join(nm, "a.js"), 16*1024)
	writeFileSize(t, filepath.Join(venv, "pyvenv.cfg"), 16)
	writeFileSize(t, filepath.Join(venv, "lib.py"), 16*1024)

	oldTime := now.Add(-45 * 24 * time.Hour)
	_ = os.Chtimes(staleProj, oldTime, oldTime)
	_ = os.Chtimes(filepath.Join(staleProj, "package.json"), oldTime, oldTime)
	_ = os.Chtimes(filepath.Join(staleProj, "main.py"), oldTime, oldTime)

	gate := &safety.Gate{
		DryRun:         false,
		HomeDir:        home,
		TrashDir:       filepath.Join(home, ".Trash"),
		ProcessChecker: fakeProcChecker{running: map[string]bool{}},
		Now:            func() time.Time { return now },
	}

	rep, err := Run(context.Background(), Options{
		DryRun:          false,
		IncludeProjects: true,
		HomeDir:         home,
		Config: config.Config{
			ProjectRoots:          []string{projRoot},
			StaleProjectDays:      30,
			SnapshotWarnThreshold: 3,
			OversizedLogMB:        50,
		},
		Runner:         &fakeRunner{},
		Volumes:        fakeVols{},
		Gate:           gate,
		Now:            func() time.Time { return now },
		HasRootOwnedFn: func(_ string) (bool, error) { return false, nil },
		ConfirmFn: func(prompt string) bool {
			return strings.Contains(prompt, "node_modules")
		},
	})
	if err != nil {
		t.Fatalf("clean live run failed: %v", err)
	}
	if len(rep.ProjectArtifacts) != 2 {
		t.Fatalf("expected 2 artifacts, got %d", len(rep.ProjectArtifacts))
	}
	if _, err := os.Stat(nm); !os.IsNotExist(err) {
		t.Fatalf("expected confirmed node_modules to be deleted")
	}
	if _, err := os.Stat(venv); err != nil {
		t.Fatalf("expected unconfirmed .venv to remain intact")
	}
	if rep.TotalReclaimedBytes == 0 {
		t.Fatalf("expected reclaimed bytes > 0")
	}
}

func TestTier3SkipsUnmarkedAndGitTrackedDist(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	oldTime := now.Add(-60 * 24 * time.Hour)

	projRoot := filepath.Join(home, "projects")
	unmarkedProj := filepath.Join(projRoot, "no-marker")
	trackedProj := filepath.Join(projRoot, "git-tracked")
	cleanProj := filepath.Join(projRoot, "clean-js")

	// Unmarked stale dir with dist/ but no package.json.
	writeFileSize(t, filepath.Join(unmarkedProj, "dist", "bundle.js"), 4096)
	_ = os.Chtimes(unmarkedProj, oldTime, oldTime)

	// Git-tracked dist/ with package.json.
	writeFileSize(t, filepath.Join(trackedProj, "package.json"), 32)
	writeFileSize(t, filepath.Join(trackedProj, ".git", "HEAD"), 32)
	writeFileSize(t, filepath.Join(trackedProj, "dist", "bundle.js"), 4096)
	_ = os.Chtimes(trackedProj, oldTime, oldTime)
	_ = os.Chtimes(filepath.Join(trackedProj, "package.json"), oldTime, oldTime)
	_ = os.Chtimes(filepath.Join(trackedProj, ".git", "HEAD"), oldTime, oldTime)

	// Legitimate stale JS project with untracked dist/.
	writeFileSize(t, filepath.Join(cleanProj, "package.json"), 32)
	writeFileSize(t, filepath.Join(cleanProj, "dist", "app.js"), 4096)
	_ = os.Chtimes(cleanProj, oldTime, oldTime)
	_ = os.Chtimes(filepath.Join(cleanProj, "package.json"), oldTime, oldTime)

	runner := &fakeRunner{
		bins: map[string]string{"git": "/usr/bin/git"},
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			if name == "git" && strings.Contains(strings.Join(args, " "), trackedProj) {
				return macos.CmdResult{Stdout: "dist/bundle.js\n"}, nil
			}
			return macos.CmdResult{}, nil
		},
	}

	gate := &safety.Gate{
		DryRun:         false,
		HomeDir:        home,
		TrashDir:       filepath.Join(home, ".Trash"),
		ProcessChecker: fakeProcChecker{},
		Now:            func() time.Time { return now },
	}

	rep, err := Run(context.Background(), Options{
		DryRun:          false,
		IncludeProjects: true,
		Yes:             true,
		HomeDir:         home,
		Config: config.Config{
			ProjectRoots:     []string{projRoot},
			StaleProjectDays: 30,
		},
		Runner:         runner,
		Volumes:        fakeVols{},
		Gate:           gate,
		Now:            func() time.Time { return now },
		HasRootOwnedFn: func(_ string) (bool, error) { return false, nil },
	})
	if err != nil {
		t.Fatalf("clean Run failed: %v", err)
	}
	if len(rep.ProjectArtifacts) != 1 || rep.ProjectArtifacts[0].ProjectDir != cleanProj {
		t.Fatalf("expected only cleanProj/dist targeted, got %+v", rep.ProjectArtifacts)
	}
	if _, err := os.Stat(filepath.Join(unmarkedProj, "dist", "bundle.js")); err != nil {
		t.Fatalf("unmarked dist/bundle.js must NOT be deleted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(trackedProj, "dist", "bundle.js")); err != nil {
		t.Fatalf("git-tracked dist/bundle.js must NOT be deleted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cleanProj, "dist")); !os.IsNotExist(err) {
		t.Fatalf("expected cleanProj/dist deleted")
	}

	// Verify git ls-files error and missing git both fail closed when .git exists.
	errProj := filepath.Join(projRoot, "git-err")
	writeFileSize(t, filepath.Join(errProj, "package.json"), 32)
	writeFileSize(t, filepath.Join(errProj, ".git", "HEAD"), 32)
	writeFileSize(t, filepath.Join(errProj, "dist", "out.js"), 4096)
	_ = os.Chtimes(errProj, oldTime, oldTime)
	_ = os.Chtimes(filepath.Join(errProj, "package.json"), oldTime, oldTime)
	_ = os.Chtimes(filepath.Join(errProj, ".git", "HEAD"), oldTime, oldTime)

	errRunner := &fakeRunner{
		bins: map[string]string{"git": "/usr/bin/git"},
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			if name == "git" {
				return macos.CmdResult{}, errors.New("git failed")
			}
			return macos.CmdResult{}, nil
		},
	}
	if _, err := Run(context.Background(), Options{
		DryRun:          false,
		IncludeProjects: true,
		Yes:             true,
		HomeDir:         home,
		Config: config.Config{
			ProjectRoots:     []string{projRoot},
			StaleProjectDays: 30,
		},
		Runner:         errRunner,
		Volumes:        fakeVols{},
		Gate:           gate,
		Now:            func() time.Time { return now },
		HasRootOwnedFn: func(_ string) (bool, error) { return false, nil },
	}); err != nil {
		t.Fatalf("clean Run with git error failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(errProj, "dist", "out.js")); err != nil {
		t.Fatalf("git ls-files error must fail closed and keep dist/out.js: %v", err)
	}

	noGitRunner := &fakeRunner{bins: map[string]string{}}
	if _, err := Run(context.Background(), Options{
		DryRun:          false,
		IncludeProjects: true,
		Yes:             true,
		HomeDir:         home,
		Config: config.Config{
			ProjectRoots:     []string{projRoot},
			StaleProjectDays: 30,
		},
		Runner:         noGitRunner,
		Volumes:        fakeVols{},
		Gate:           gate,
		Now:            func() time.Time { return now },
		HasRootOwnedFn: func(_ string) (bool, error) { return false, nil },
	}); err != nil {
		t.Fatalf("clean Run without git failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(errProj, "dist", "out.js")); err != nil {
		t.Fatalf("missing git binary with .git present must fail closed and keep dist/out.js: %v", err)
	}
}
