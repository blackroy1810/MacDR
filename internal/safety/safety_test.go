package safety

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type stubProcessChecker struct {
	running map[string]bool
}

func (s stubProcessChecker) IsRunning(name string) (bool, error) {
	return s.running[name], nil
}

func newTestGate(t *testing.T, dryRun bool) (*Gate, string) {
	t.Helper()
	home := t.TempDir()
	g := &Gate{
		DryRun:         dryRun,
		HomeDir:        home,
		TrashDir:       filepath.Join(home, ".Trash"),
		ProcessChecker: stubProcessChecker{running: map[string]bool{}},
		Now:            func() time.Time { return time.Date(2026, 12, 19, 23, 45, 0, 0, time.UTC) },
	}
	return g, home
}

func TestValidatePathBlocksSystemAndCriticalUserPaths(t *testing.T) {
	g, home := newTestGate(t, true)

	blocked := []string{
		"",
		"relative/path",
		filepath.Join(home, "Caches", "..", "Documents"),
		"/",
		"/System",
		"/System/Library/CoreServices",
		"/usr/bin/env",
		"/bin/zsh",
		"/sbin/mount",
		"/private/var/db/dslocal",
		"/Applications",
		"/Applications/Utilities",
		"/Library/Application Support",
		home,
		filepath.Join(home, "Applications"),
		filepath.Join(home, "Library"),
		filepath.Join(home, "Library", "Caches"),
		filepath.Join(home, "Library", "WebKit"),
		filepath.Join(home, "Library", "Keychains", "login.keychain-db"),
		filepath.Join(home, "Library", "Mobile Documents", "com~apple~CloudDocs"),
		filepath.Join(home, "Library", "Accounts", "Accounts4.sqlite"),
		filepath.Join(home, "Library", "CloudStorage", "GoogleDrive-test"),
		filepath.Join(home, "Documents"),
		filepath.Join(home, ".ssh", "id_ed25519"),
	}
	for _, p := range blocked {
		if _, err := g.ValidatePath(p); err == nil {
			t.Errorf("expected ValidatePath(%q) to be blocked, but it succeeded", p)
		}
	}

	allowed := []string{
		filepath.Join(home, "Library", "Caches", "com.example.cache"),
		filepath.Join(home, "Documents", "exercises", "demo", "node_modules"),
	}
	for _, p := range allowed {
		if _, err := g.ValidatePath(p); err != nil {
			t.Errorf("expected ValidatePath(%q) to succeed, got error: %v", p, err)
		}
	}
}

func TestDryRunNeverMutatesFilesystem(t *testing.T) {
	g, home := newTestGate(t, true)
	target := filepath.Join(home, "Library", "Caches", "demo-cache")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(target, "blob.bin")
	if err := os.WriteFile(f, make([]byte, 8192), 0o644); err != nil {
		t.Fatal(err)
	}

	res := g.Execute(MutationItem{Path: target, Mode: ModeDirect, Category: "cache"})
	if res.Status != ActionDryRun {
		t.Fatalf("expected ActionDryRun, got %s (%s)", res.Status, res.Message)
	}
	if res.Bytes == 0 {
		t.Fatalf("expected non-zero measured bytes in dry-run")
	}
	if _, err := os.Stat(f); err != nil {
		t.Fatalf("dry-run mutated target file: %v", err)
	}
}

func TestDirectDeleteAndProcessGate(t *testing.T) {
	g, home := newTestGate(t, false)
	g.ProcessChecker = stubProcessChecker{running: map[string]bool{"Claude": true}}

	claudeCache := filepath.Join(home, "Library", "Application Support", "Claude", "Cache")
	if err := os.MkdirAll(claudeCache, 0o755); err != nil {
		t.Fatal(err)
	}

	// Should skip while Claude is running
	res := g.Execute(MutationItem{
		Path:                  claudeCache,
		Mode:                  ModeDirect,
		Category:              "ai-cache",
		RequireProcessStopped: "Claude",
	})
	if res.Status != ActionSkipped {
		t.Fatalf("expected ActionSkipped while running, got %s (%s)", res.Status, res.Message)
	}
	if _, err := os.Stat(claudeCache); err != nil {
		t.Fatalf("cache should still exist after skip: %v", err)
	}

	// Stop process -> should delete permanently
	g.ProcessChecker = stubProcessChecker{running: map[string]bool{"Claude": false}}
	res2 := g.Execute(MutationItem{
		Path:                  claudeCache,
		Mode:                  ModeDirect,
		Category:              "ai-cache",
		RequireProcessStopped: "Claude",
	})
	if res2.Status != ActionDeleted {
		t.Fatalf("expected ActionDeleted, got %s (%s)", res2.Status, res2.Message)
	}
	if _, err := os.Stat(claudeCache); !os.IsNotExist(err) {
		t.Fatalf("expected cache directory deleted")
	}
}

func TestTrashCollisionHandling(t *testing.T) {
	g, home := newTestGate(t, false)
	if err := os.MkdirAll(g.TrashDir, 0o700); err != nil {
		t.Fatal(err)
	}
	existing := filepath.Join(g.TrashDir, "Sample.app")
	if err := os.MkdirAll(existing, 0o755); err != nil {
		t.Fatal(err)
	}

	src := filepath.Join(home, "Apps", "Sample.app")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "marker.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	res := g.Execute(MutationItem{Path: src, Mode: ModeTrash, Category: "app"})
	if res.Status != ActionTrashed {
		t.Fatalf("expected ActionTrashed, got %s (%s)", res.Status, res.Message)
	}
	if res.Destination == existing || !strings.Contains(filepath.Base(res.Destination), "Sample-20261219-234500.app") {
		t.Fatalf("unexpected collision-safe destination: %q", res.Destination)
	}
	if _, err := os.Stat(existing); err != nil {
		t.Fatalf("existing trash item should not be overwritten: %v", err)
	}
	if _, err := os.Stat(filepath.Join(res.Destination, "marker.txt")); err != nil {
		t.Fatalf("trashed item content missing: %v", err)
	}
}

func TestSymlinkIsUnlinkedWithoutDeletingTarget(t *testing.T) {
	g, home := newTestGate(t, false)
	realDir := filepath.Join(home, "ImportantProject")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	realFile := filepath.Join(realDir, "precious.txt")
	if err := os.WriteFile(realFile, []byte("do not delete"), 0o644); err != nil {
		t.Fatal(err)
	}

	linkDir := filepath.Join(home, "Library", "Caches")
	if err := os.MkdirAll(linkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(linkDir, "sneaky-link")
	if err := os.Symlink(realDir, linkPath); err != nil {
		t.Fatal(err)
	}

	res := g.Execute(MutationItem{Path: linkPath, Mode: ModeDirect, Category: "cache"})
	if res.Status != ActionDeleted {
		t.Fatalf("expected symlink unlinked, got %s (%s)", res.Status, res.Message)
	}
	if _, err := os.Lstat(linkPath); !os.IsNotExist(err) {
		t.Fatalf("expected symlink removed")
	}
	if _, err := os.Stat(realFile); err != nil {
		t.Fatalf("real target behind symlink must remain intact: %v", err)
	}
}

func TestValidatePathBlocksSharedStructuralDirs(t *testing.T) {
	g, _ := newTestGate(t, true)
	blocked := []string{
		"/Library/Audio",
		"/Library/Audio/Plug-Ins/Components",
		"/usr/local/bin",
		"/opt/homebrew",
		"/Library/Frameworks",
	}
	for _, p := range blocked {
		if _, err := g.ValidatePath(p); err == nil {
			t.Errorf("expected structural dir %q to be blocked", p)
		}
	}
}

func TestNonHomeDirectoryRequiresMatchingOwnerTokens(t *testing.T) {
	// Use separate temp dirs so target is strictly outside g.HomeDir.
	home := t.TempDir()
	sysRoot := t.TempDir()

	sharedDir := filepath.Join(sysRoot, "Library", "SharedStuff")
	ownedDir := filepath.Join(sysRoot, "Library", "Application Support", "BarApp")
	if err := os.MkdirAll(sharedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(ownedDir, 0o755); err != nil {
		t.Fatal(err)
	}

	dryGate := &Gate{
		DryRun:         true,
		HomeDir:        home,
		TrashDir:       filepath.Join(home, ".Trash"),
		ProcessChecker: stubProcessChecker{},
		Now:            time.Now,
	}

	// Rejected without OwnerTokens even in DryRun.
	res1 := dryGate.Execute(MutationItem{Path: sharedDir, Mode: ModeTrash, Category: "pkg_file"})
	if res1.Status != ActionError || !strings.Contains(res1.Message, "OwnerTokens") {
		t.Fatalf("expected non-home dir without OwnerTokens rejected in dry-run, got %+v", res1)
	}

	// Rejected when OwnerTokens do not match basename.
	res2 := dryGate.Execute(MutationItem{
		Path:        sharedDir,
		Mode:        ModeTrash,
		Category:    "pkg_file",
		OwnerTokens: []string{"com.foo.bar", "BarApp"},
	})
	if res2.Status != ActionError || !strings.Contains(res2.Message, "OwnerTokens") {
		t.Fatalf("expected unowned non-home dir rejected in dry-run, got %+v", res2)
	}

	// Allowed when OwnerTokens match basename.
	res3 := dryGate.Execute(MutationItem{
		Path:        ownedDir,
		Mode:        ModeTrash,
		Category:    "pkg_file",
		OwnerTokens: []string{"com.foo.bar", "BarApp"},
	})
	if res3.Status != ActionDryRun {
		t.Fatalf("expected owned non-home dir allowed in dry-run, got %+v", res3)
	}

	// Safe child under Application Support/<OwnedApp>/<SafeChild> is allowed.
	gbSafeChild := filepath.Join(sysRoot, "Library", "Application Support", "GarageBand", "Learn to Play")
	if err := os.MkdirAll(gbSafeChild, 0o755); err != nil {
		t.Fatal(err)
	}
	res4 := dryGate.Execute(MutationItem{
		Path:        gbSafeChild,
		Mode:        ModeTrash,
		Category:    "support",
		OwnerTokens: []string{"GarageBand"},
	})
	if res4.Status != ActionDryRun {
		t.Fatalf("expected Application Support/GarageBand/Learn to Play allowed, got %+v", res4)
	}

	// 3-char token "Pro" must NOT match "Logic Pro" via segment/prefix matching.
	logicDir := filepath.Join(sysRoot, "Library", "Application Support", "Logic Pro")
	fooDir := filepath.Join(sysRoot, "Library", "Application Support", "Foo")
	if err := os.MkdirAll(logicDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(fooDir, 0o755); err != nil {
		t.Fatal(err)
	}
	res5 := dryGate.Execute(MutationItem{
		Path:        logicDir,
		Mode:        ModeTrash,
		Category:    "support",
		OwnerTokens: []string{"Pro"},
	})
	if res5.Status != ActionError {
		t.Fatalf("expected 3-char token 'Pro' rejected for 'Logic Pro', got %+v", res5)
	}
	res6 := dryGate.Execute(MutationItem{
		Path:        fooDir,
		Mode:        ModeTrash,
		Category:    "support",
		OwnerTokens: []string{"Foo"},
	})
	if res6.Status != ActionDryRun {
		t.Fatalf("expected exact 3-char token 'Foo' allowed for 'Foo', got %+v", res6)
	}
}

func TestGateSudoExecutionGuardsAndDryRun(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("must run as non-root to test sudo delegation")
	}
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	trash := filepath.Join(home, ".Trash")
	sysRoot := filepath.Join(tmp, "sys")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sysRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	appDir := filepath.Join(sysRoot, "DemoApp.app")
	if err := os.MkdirAll(filepath.Join(appDir, "Contents"), 0o755); err != nil {
		t.Fatal(err)
	}
	cacheDir := filepath.Join(sysRoot, "DemoApp-Cache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	symPath := filepath.Join(sysRoot, "demo-link")
	if err := os.Symlink(cacheDir, symPath); err != nil {
		t.Fatal(err)
	}
	unownedDir := filepath.Join(sysRoot, "SharedVendor")
	if err := os.MkdirAll(unownedDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var calls [][]string
	sudoSpy := func(args ...string) error {
		cp := make([]string, len(args))
		copy(cp, args)
		calls = append(calls, cp)
		return nil
	}

	// DryRun with AllowSudo=true must NEVER call SudoRunner.
	dryGate := &Gate{
		DryRun:         true,
		HomeDir:        home,
		TrashDir:       trash,
		AllowSudo:      true,
		SudoRunner:     sudoSpy,
		ProcessChecker: stubProcessChecker{},
		Now:            time.Now,
	}
	resDry := dryGate.Execute(MutationItem{Path: appDir, Mode: ModeTrash, Category: "app", RequiresSudo: true})
	if resDry.Status != ActionDryRun || len(calls) != 0 {
		t.Fatalf("dry-run must not invoke sudo: res=%+v calls=%v", resDry, calls)
	}

	liveGate := &Gate{
		DryRun:         false,
		HomeDir:        home,
		TrashDir:       trash,
		AllowSudo:      true,
		SudoRunner:     sudoSpy,
		ProcessChecker: stubProcessChecker{},
		Now:            time.Now,
	}

	// Blocked system path rejected before sudo.
	resBlocked := liveGate.Execute(MutationItem{Path: "/etc/hosts", Mode: ModeDirect, Category: "file", RequiresSudo: true})
	if resBlocked.Status != ActionError || len(calls) != 0 {
		t.Fatalf("blocked path must reject before sudo: res=%+v calls=%v", resBlocked, calls)
	}

	// Unowned non-home directory rejected before sudo.
	resUnowned := liveGate.Execute(MutationItem{
		Path:         unownedDir,
		Mode:         ModeTrash,
		Category:     "pkg_file",
		OwnerTokens:  []string{"DemoApp"},
		RequiresSudo: true,
	})
	if resUnowned.Status != ActionError || len(calls) != 0 {
		t.Fatalf("unowned non-home dir must reject before sudo: res=%+v calls=%v", resUnowned, calls)
	}

	// ModeTrash invokes sudo /bin/mv -- <src> <trashDst>.
	resTrash := liveGate.Execute(MutationItem{Path: appDir, Mode: ModeTrash, Category: "app", RequiresSudo: true})
	if resTrash.Status != ActionTrashed || len(calls) != 1 {
		t.Fatalf("expected sudo trash success: res=%+v calls=%v", resTrash, calls)
	}
	wantTrashDst := filepath.Join(trash, "DemoApp.app")
	if resTrash.Destination != wantTrashDst || strings.Join(calls[0], " ") != "/bin/mv -- "+appDir+" "+wantTrashDst {
		t.Fatalf("unexpected sudo mv args: got=%v dst=%s", calls[0], resTrash.Destination)
	}

	// ModeDirect dir invokes sudo /bin/rm -rf -- <dir>.
	calls = nil
	resDelDir := liveGate.Execute(MutationItem{
		Path:         cacheDir,
		Mode:         ModeDirect,
		Category:     "cache",
		OwnerTokens:  []string{"DemoApp"},
		RequiresSudo: true,
	})
	if resDelDir.Status != ActionDeleted || len(calls) != 1 || strings.Join(calls[0], " ") != "/bin/rm -rf -- "+cacheDir {
		t.Fatalf("unexpected sudo rm -rf args: res=%+v calls=%v", resDelDir, calls)
	}

	// ModeDirect symlink invokes sudo /bin/rm -f -- <link>.
	calls = nil
	resDelSym := liveGate.Execute(MutationItem{Path: symPath, Mode: ModeDirect, Category: "cli_symlink", RequiresSudo: true})
	if resDelSym.Status != ActionDeleted || len(calls) != 1 || strings.Join(calls[0], " ") != "/bin/rm -f -- "+symPath {
		t.Fatalf("unexpected sudo rm -f args: res=%+v calls=%v", resDelSym, calls)
	}
}
