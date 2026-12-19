package doctor

import (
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
)

type recordingRunner struct {
	mu    sync.Mutex
	bins  map[string]string
	calls []string
	fn    func(name string, args ...string) (macos.CmdResult, error)
}

func (r *recordingRunner) LookPath(name string) (string, error) {
	if p, ok := r.bins[name]; ok {
		return p, nil
	}
	return "", errors.New("not found")
}

func (r *recordingRunner) Run(_ context.Context, name string, args ...string) (macos.CmdResult, error) {
	r.mu.Lock()
	r.calls = append(r.calls, name+" "+strings.Join(args, " "))
	r.mu.Unlock()
	if r.fn != nil {
		return r.fn(name, args...)
	}
	return macos.CmdResult{}, nil
}

func (r *recordingRunner) recordedCalls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.calls))
	copy(out, r.calls)
	return out
}

func findCheck(t *testing.T, rep Report, id string) CheckResult {
	t.Helper()
	for _, c := range rep.Checks {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("check %q not found in report", id)
	return CheckResult{}
}

func TestDoctorAllDomainsCleanPass(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	usersRoot := filepath.Join(tmp, "users")
	diagDir := filepath.Join(tmp, "diag")
	_ = os.MkdirAll(home, 0o755)
	_ = os.MkdirAll(usersRoot, 0o755)
	_ = os.MkdirAll(diagDir, 0o755)

	hostsPath := filepath.Join(tmp, "hosts")
	_ = os.WriteFile(hostsPath, []byte("0.0.0.0 play.googleapis.com\n:: play.googleapis.com\n"), 0o644)

	tmPath := filepath.Join(tmp, "tm.plist")
	spotPath := filepath.Join(tmp, "spot.plist")
	cacheDir := filepath.Join(home, ".cache")
	_ = os.MkdirAll(cacheDir, 0o755)
	goDir := filepath.Join(home, "go")
	_ = os.MkdirAll(goDir, 0o755)

	cfg := config.Config{
		SnapshotWarnThreshold:         3,
		TelemetryBlockedHosts:         []string{"play.googleapis.com"},
		TelemetryMustAllowHosts:       []string{"oauth2.googleapis.com"},
		TimeMachineRequiredExclusions: []string{"~/.cache"},
		SpotlightRecommended:          []string{"~/go"},
	}

	r := &recordingRunner{
		bins: map[string]string{"sqlite3": "/usr/bin/sqlite3"},
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			joined := strings.Join(args, " ")
			switch name {
			case "dscacheutil":
				return macos.CmdResult{Stdout: "name: play.googleapis.com\nip_address: 0.0.0.0\nipv6_address: ::\n"}, nil
			case "plutil":
				if strings.Contains(joined, tmPath) {
					return macos.CmdResult{Stdout: `{"AutoBackup": false, "SkipPaths": ["` + cacheDir + `"]}`}, nil
				}
				if strings.Contains(joined, spotPath) {
					return macos.CmdResult{Stdout: `{"Exclusions": ["` + goDir + `"]}`}, nil
				}
			case "pmset":
				if strings.Contains(joined, "custom") {
					return macos.CmdResult{Stdout: "Battery Power:\n powernap 1\nAC Power:\n powernap 0\n womp 0\n"}, nil
				}
				return macos.CmdResult{Stdout: "Assertion status system-wide:\n   PreventUserIdleSystemSleep    0\n   BackgroundTask                 0\n"}, nil
			case "defaults":
				if strings.Contains(joined, "AutoBackup") {
					return macos.CmdResult{Stdout: "0\n"}, nil
				}
				if strings.Contains(joined, "AttentionPrefBundleIDs") {
					return macos.CmdResult{Stdout: "{\n}\n"}, nil
				}
				return macos.CmdResult{Stdout: "0\n"}, nil
			case "tmutil":
				if len(args) > 0 && args[0] == "isexcluded" {
					return macos.CmdResult{Stdout: "[Excluded]  " + cacheDir + "\n"}, nil
				}
				return macos.CmdResult{Stdout: "com.apple.TimeMachine.2026-12-19-100000.local\n"}, nil
			case "pgrep":
				return macos.CmdResult{ExitCode: 1}, errors.New("exit 1")
			}
			return macos.CmdResult{}, nil
		},
	}

	rep := Run(context.Background(), Options{
		Runner:             r,
		Config:             cfg,
		HomeDir:            home,
		UsersRoot:          usersRoot,
		HostsPath:          hostsPath,
		TMPLISTPath:        tmPath,
		SpotlightPlistPath: spotPath,
		DiagDir:            diagDir,
		Now:                func() time.Time { return time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC) },
	})

	for _, id := range []string{"telemetry", "timemachine.config", "timemachine.snapshots", "spotlight", "power", "write_pim.diag", "write_pim.abcdi", "misc.badge", "misc.adb"} {
		c := findCheck(t, rep, id)
		if c.Status != "PASS" {
			t.Errorf("check %s expected PASS, got %s (%s: %v)", id, c.Status, c.Summary, c.Evidence)
		}
	}
	if acc := findCheck(t, rep, "write_pim.accounts"); acc.Status != "SKIP" {
		t.Errorf("missing Accounts4.sqlite expected SKIP, got %s", acc.Status)
	}
}

func TestDoctorDetectsIssuesAndDegradesGracefully(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	usersRoot := filepath.Join(tmp, "users")
	otherUser := filepath.Join(usersRoot, "other")
	diagDir := filepath.Join(tmp, "diag")
	_ = os.MkdirAll(filepath.Join(otherUser, ".gemini", "antigravity-browser-profile"), 0o755)
	_ = os.MkdirAll(filepath.Join(home, ".cache"), 0o755)
	_ = os.MkdirAll(diagDir, 0o755)

	// Recent matching .diag file + old one (ignored).
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	recentDiag := filepath.Join(diagDir, "spotlightknowledged_2026-12-18.diag")
	oldDiag := filepath.Join(diagDir, "AddressBook_2026-12-01.diag")
	_ = os.WriteFile(recentDiag, []byte("diag"), 0o644)
	_ = os.WriteFile(oldDiag, []byte("old"), 0o644)
	_ = os.Chtimes(recentDiag, now.Add(-24*time.Hour), now.Add(-24*time.Hour))
	_ = os.Chtimes(oldDiag, now.Add(-15*24*time.Hour), now.Add(-15*24*time.Hour))

	// AddressBook .abcdi active leak (>=2 files modified within 7d) + frozen old source (>7d).
	metaDir := filepath.Join(home, "Library", "Application Support", "AddressBook", "Sources", "SRC-1", "Metadata")
	_ = os.MkdirAll(metaDir, 0o755)
	aFile := filepath.Join(metaDir, "a.abcdi")
	bFile := filepath.Join(metaDir, "b.abcdi")
	_ = os.WriteFile(aFile, []byte("1"), 0o644)
	_ = os.WriteFile(bFile, []byte("2"), 0o644)
	_ = os.Chtimes(aFile, now.Add(-1*time.Hour), now.Add(-1*time.Hour))
	_ = os.Chtimes(bFile, now.Add(-1*time.Hour), now.Add(-1*time.Hour))

	frozenDir := filepath.Join(home, "Library", "Application Support", "AddressBook", "Sources", "SRC-FROZEN", "Metadata")
	_ = os.MkdirAll(frozenDir, 0o755)
	for _, fn := range []string{"old1.abcdi", "old2.abcdi"} {
		fp := filepath.Join(frozenDir, fn)
		_ = os.WriteFile(fp, []byte("old"), 0o644)
		_ = os.Chtimes(fp, now.Add(-30*24*time.Hour), now.Add(-30*24*time.Hour))
	}

	// Accounts4.sqlite readable fake file.
	accDB := filepath.Join(home, "Library", "Accounts", "Accounts4.sqlite")
	_ = os.MkdirAll(filepath.Dir(accDB), 0o755)
	_ = os.WriteFile(accDB, []byte("sqlite"), 0o644)

	// Hosts file missing :: and blocking must-allow host!
	hostsPath := filepath.Join(tmp, "hosts")
	_ = os.WriteFile(hostsPath, []byte("0.0.0.0 play.googleapis.com\n0.0.0.0 oauth2.googleapis.com\n"), 0o644)

	tmPath := filepath.Join(tmp, "tm.plist")
	spotPath := filepath.Join(tmp, "spot.plist")

	cfg := config.Config{
		SnapshotWarnThreshold:         2,
		TelemetryBlockedHosts:         []string{"play.googleapis.com"},
		TelemetryMustAllowHosts:       []string{"oauth2.googleapis.com"},
		TimeMachineRequiredExclusions: []string{"~/.cache"},
		SpotlightRecommended:          []string{"~/go"},
	}

	r := &recordingRunner{
		bins: map[string]string{"sqlite3": "/usr/bin/sqlite3"},
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			joined := strings.Join(args, " ")
			switch name {
			case "dscacheutil":
				return macos.CmdResult{Stdout: "ip_address: 0.0.0.0\n"}, nil
			case "plutil":
				if strings.Contains(joined, tmPath) {
					return macos.CmdResult{Stdout: `{"AutoBackup": true, "SkipPaths": []}`}, nil
				}
				if strings.Contains(joined, spotPath) {
					return macos.CmdResult{Stderr: "Permission denied"}, errors.New("exit 1")
				}
			case "tmutil":
				if len(args) > 0 && args[0] == "isexcluded" {
					var lines []string
					for _, p := range args[1:] {
						lines = append(lines, "[Included]  "+p)
					}
					return macos.CmdResult{Stdout: strings.Join(lines, "\n") + "\n"}, nil
				}
				return macos.CmdResult{Stdout: "com.apple.TimeMachine.1.local\ncom.apple.TimeMachine.2.local\n"}, nil
			case "pmset":
				if strings.Contains(joined, "custom") {
					return macos.CmdResult{Stdout: "AC Power:\n powernap 1\n womp 1\n"}, nil
				}
				return macos.CmdResult{Stdout: "Listed by owning process:\n   pid 42(caffeinate): [0x001] PreventUserIdleSystemSleep named: \"test\"\n"}, nil
			case "sqlite3":
				return macos.CmdResult{Stdout: "2\n"}, nil
			case "defaults":
				if strings.Contains(joined, "AttentionPrefBundleIDs") {
					if !strings.Contains(joined, "com.apple.systempreferences.plist") {
						t.Errorf("defaults read missing .plist suffix: %s", joined)
					}
					return macos.CmdResult{Stdout: "{\n \"com.apple.preferences.softwareupdate\" = 1;\n}\n"}, nil
				}
				return macos.CmdResult{Stdout: "1\n"}, nil
			case "pgrep":
				return macos.CmdResult{Stdout: "999\n"}, nil
			case "adb":
				if len(args) > 0 && args[0] == "kill-server" {
					return macos.CmdResult{}, nil
				}
				return macos.CmdResult{Stderr: "cannot connect to daemon: No route to host"}, errors.New("exit 1")
			}
			return macos.CmdResult{}, nil
		},
	}

	opts := Options{
		Runner:             r,
		Config:             cfg,
		HomeDir:            home,
		UsersRoot:          usersRoot,
		HostsPath:          hostsPath,
		TMPLISTPath:        tmPath,
		SpotlightPlistPath: spotPath,
		DiagDir:            diagDir,
		Now:                func() time.Time { return now },
	}
	rep := Run(context.Background(), opts)

	if c := findCheck(t, rep, "telemetry"); c.Status != "FAIL" || c.Fixable {
		t.Errorf("telemetry must-allow blocked should be FAIL and non-auto-fixable, got %+v", c)
	}
	if c := findCheck(t, rep, "timemachine.config"); c.Status != "WARN" || !c.Fixable || !strings.Contains(c.FixPreview, "antigravity-browser-profile") {
		t.Errorf("expected TM WARN with other user's gemini exclusion, got %+v", c)
	}
	if c := findCheck(t, rep, "timemachine.snapshots"); c.Status != "WARN" || !c.Fixable {
		t.Errorf("expected snapshot WARN, got %+v", c)
	}
	if c := findCheck(t, rep, "spotlight"); c.Status != "SKIP" || !strings.Contains(c.FixHint, "搜索隐私") {
		t.Errorf("expected graceful spotlight SKIP, got %+v", c)
	}
	if c := findCheck(t, rep, "power"); c.Status != "WARN" || !c.Fixable {
		t.Errorf("expected power WARN fixable, got %+v", c)
	}
	if c := findCheck(t, rep, "write_pim.diag"); c.Status != "WARN" || len(c.Evidence) != 1 {
		t.Errorf("expected 1 recent diag warning, got %+v", c)
	}
	if c := findCheck(t, rep, "write_pim.abcdi"); c.Status != "WARN" {
		t.Errorf("expected abcdi leak WARN, got %+v", c)
	}
	if c := findCheck(t, rep, "write_pim.accounts"); c.Status != "WARN" || c.Fixable {
		t.Errorf("expected non-fixable Accounts4.sqlite WARN, got %+v", c)
	}
	if c := findCheck(t, rep, "misc.badge"); c.Status != "WARN" || !c.Fixable {
		t.Errorf("expected badge WARN fixable, got %+v", c)
	}
	if c := findCheck(t, rep, "misc.adb"); c.Status != "WARN" || !c.Fixable {
		t.Errorf("expected adb WARN fixable, got %+v", c)
	}

	// Verify dry-run ApplyFixes runs ZERO mutating commands.
	callsBefore := len(r.recordedCalls())
	dryRes := ApplyFixes(context.Background(), opts, &rep, true, nil)
	if len(r.recordedCalls()) != callsBefore {
		t.Fatalf("dry-run executed commands: %v", r.recordedCalls()[callsBefore:])
	}
	if len(dryRes) == 0 {
		t.Fatal("expected dry-run fix results")
	}
	for _, fr := range dryRes {
		if fr.Status != "dry_run" {
			t.Errorf("expected dry_run status, got %+v", fr)
		}
	}

	// Verify HITL confirmation selectively skips/applies.
	liveRes := ApplyFixes(context.Background(), opts, &rep, false, func(c CheckResult) bool {
		return c.FixID == "fix_power" || c.FixID == "fix_adb"
	})
	var appliedCount, skippedCount int
	for _, fr := range liveRes {
		switch fr.Status {
		case "applied":
			appliedCount++
		case "skipped":
			skippedCount++
		default:
			t.Errorf("unexpected fix status: %+v", fr)
		}
	}
	if appliedCount != 2 || skippedCount == 0 {
		t.Errorf("expected 2 applied and >0 skipped, got applied=%d skipped=%d", appliedCount, skippedCount)
	}
}

func TestAccounts4PermissionDeniedGracefulSkip(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses chmod 000")
	}
	home := t.TempDir()
	accDB := filepath.Join(home, "Library", "Accounts", "Accounts4.sqlite")
	_ = os.MkdirAll(filepath.Dir(accDB), 0o755)
	_ = os.WriteFile(accDB, []byte("x"), 0o000)
	t.Cleanup(func() { _ = os.Chmod(accDB, 0o644) })

	c := checkWritePIMAccounts(context.Background(), Options{
		HomeDir: home,
		Runner:  &recordingRunner{},
	})
	if c.Status != "SKIP" || len(c.Evidence) == 0 || !strings.Contains(c.Evidence[0], "Full Disk Access") {
		t.Fatalf("expected graceful FDA SKIP, got %+v", c)
	}
}
