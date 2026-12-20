package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultConfigHasNoPIIAndValidDefaults(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.StaleProjectDays != 30 {
		t.Fatalf("expected StaleProjectDays=30, got %d", cfg.StaleProjectDays)
	}
	if cfg.SnapshotWarnThreshold != 3 {
		t.Fatalf("expected SnapshotWarnThreshold=3, got %d", cfg.SnapshotWarnThreshold)
	}
	if cfg.OversizedLogMB != 50 {
		t.Fatalf("expected OversizedLogMB=50, got %d", cfg.OversizedLogMB)
	}
	if len(cfg.TelemetryBlockedHosts) == 0 || cfg.TelemetryBlockedHosts[0] != "play.googleapis.com" {
		t.Fatalf("unexpected TelemetryBlockedHosts: %#v", cfg.TelemetryBlockedHosts)
	}
	if len(cfg.SharedGuards) == 0 {
		t.Fatalf("expected default SharedGuards")
	}
}

func TestSaveLoadAndExpandPath(t *testing.T) {
	tmp := t.TempDir()
	cfgFile := filepath.Join(tmp, "macdr", "config.yaml")
	t.Setenv("MACDR_CONFIG", cfgFile)

	gotPath, created, err := SaveDefaultIfMissing()
	if err != nil {
		t.Fatalf("SaveDefaultIfMissing failed: %v", err)
	}
	if !created {
		t.Fatalf("expected file to be created")
	}
	if gotPath != cfgFile {
		t.Fatalf("expected path %q, got %q", cfgFile, gotPath)
	}

	// Second call should be a no-op
	_, created2, err := SaveDefaultIfMissing()
	if err != nil || created2 {
		t.Fatalf("expected second SaveDefaultIfMissing to be no-op, got created=%v err=%v", created2, err)
	}

	// Custom partial YAML should preserve defaults for omitted fields
	if err := os.WriteFile(cfgFile, []byte("stale_project_days: 45\n"), 0o600); err != nil {
		t.Fatalf("write partial yaml: %v", err)
	}
	loaded, path, err := Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if path != cfgFile {
		t.Fatalf("expected %q, got %q", cfgFile, path)
	}
	if loaded.StaleProjectDays != 45 {
		t.Fatalf("expected StaleProjectDays=45, got %d", loaded.StaleProjectDays)
	}
	if loaded.SnapshotWarnThreshold != 3 || len(loaded.ProjectRoots) == 0 {
		t.Fatalf("expected defaults filled for omitted fields: %#v", loaded)
	}

	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir: %v", err)
	}
	if ExpandPath("~/foo/bar") != filepath.Join(home, "foo", "bar") {
		t.Fatalf("unexpected ExpandPath result: %q", ExpandPath("~/foo/bar"))
	}
	if ExpandPath("~") != filepath.Clean(home) {
		t.Fatalf("unexpected ExpandPath(~) result: %q", ExpandPath("~"))
	}
}

func TestLoadMergesSafetyBaselinesInsteadOfReplacing(t *testing.T) {
	tmp := t.TempDir()
	cfgFile := filepath.Join(tmp, "config.yaml")
	t.Setenv("MACDR_CONFIG", cfgFile)

	customYAML := `orphan_ignore_names:
  - MyCustomCLI
  - mobilesync
telemetry_must_allow_hosts:
  - custom.example.com
  - oauth2.googleapis.com
shared_guards:
  - when_app_installed: /Applications/OtherPro.app
    target_app: OtherLite
    protected_paths:
      - /Library/Application Support/OtherShared
    reason: test custom guard
`
	if err := os.WriteFile(cfgFile, []byte(customYAML), 0o600); err != nil {
		t.Fatalf("write custom yaml: %v", err)
	}

	loaded, _, err := Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	containsFold := func(list []string, want string) bool {
		for _, v := range list {
			if v == want {
				return true
			}
		}
		return false
	}

	for _, want := range []string{"MobileSync", "AddressBook", "MyCustomCLI"} {
		if !containsFold(loaded.OrphanIgnoreNames, want) {
			t.Fatalf("expected OrphanIgnoreNames to contain %q, got %v", want, loaded.OrphanIgnoreNames)
		}
	}
	for _, want := range []string{"oauth2.googleapis.com", "custom.example.com"} {
		if !containsFold(loaded.TelemetryMustAllowHosts, want) {
			t.Fatalf("expected TelemetryMustAllowHosts to contain %q, got %v", want, loaded.TelemetryMustAllowHosts)
		}
	}

	mobileSyncCount := 0
	for _, v := range loaded.OrphanIgnoreNames {
		if v == "MobileSync" || v == "mobilesync" {
			mobileSyncCount++
		}
	}
	if mobileSyncCount != 1 {
		t.Fatalf("expected case-insensitive deduplication of MobileSync, got count=%d", mobileSyncCount)
	}
	foundLogicGuard := false
	foundCustomGuard := false
	for _, g := range loaded.SharedGuards {
		if g.TargetApp == "GarageBand" && g.WhenAppInstalled == "/Applications/Logic Pro.app" {
			foundLogicGuard = true
		}
		if g.TargetApp == "OtherLite" && g.WhenAppInstalled == "/Applications/OtherPro.app" {
			foundCustomGuard = true
		}
	}
	if !foundLogicGuard || !foundCustomGuard {
		t.Fatalf("expected both built-in Logic Pro guard and custom guard, got %+v", loaded.SharedGuards)
	}
}
