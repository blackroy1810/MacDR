package ui

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"macdr/internal/macos"
	"macdr/internal/safety"
	"macdr/internal/types"
	"macdr/internal/uninstall"
)

func TestRenderUninstallAndOrphans(t *testing.T) {
	var buf bytes.Buffer
	plan := uninstall.Plan{
		App:           macos.AppBundle{Name: "DemoApp", Path: "/Applications/DemoApp.app", BundleID: "com.example.demo", Version: "2.0"},
		BrewCaskToken: "demo-app",
		PkgReceipts:   []string{"com.example.demo.pkg"},
		TeamID:        "TEAM1",
		TeamSiblings:  []string{"SiblingApp"},
		Artifacts: []uninstall.Artifact{
			{Path: "/Applications/DemoApp.app", Kind: "app", Domain: "system", Mode: safety.ModeTrash, Bytes: 100_000_000, Selected: true},
			{Path: filepath.Join(t.TempDir(), "Library/Caches/com.example.demo"), Kind: "cache", Domain: "user", Mode: safety.ModeDirect, Bytes: 5_000_000, Selected: true},
		},
		Protected: []uninstall.ProtectedItem{
			{Path: "/Library/Audio/Apple Loops", GuardSource: "shared_guard", Reason: "shared with Logic Pro"},
		},
		TotalBytes: 105_000_000,
	}
	RenderUninstallPlan(&buf, plan, false)
	out := buf.String()
	for _, want := range []string{"DemoApp", "BREW", "直删", "已保护", "Apple Loops", "com.example.demo.pkg"} {
		if !strings.Contains(out, want) {
			t.Errorf("RenderUninstallPlan missing %q in:\n%s", want, out)
		}
	}

	buf.Reset()
	RenderUninstallExec(&buf, uninstall.ExecReport{
		App:                 plan.App,
		DryRun:              true,
		BrewAction:          "dry_run: brew uninstall --cask demo-app",
		BootoutActions:      []string{"dry_run: launchctl bootout gui/501 test.plist"},
		TotalReclaimedBytes: 105_000_000,
	})
	if !strings.Contains(buf.String(), "brew uninstall --cask demo-app") {
		t.Errorf("RenderUninstallExec missing brew action")
	}

	buf.Reset()
	RenderOrphans(&buf, uninstall.OrphanReport{
		ScannedApps: 42,
		Orphans:     []uninstall.Artifact{{Path: "/tmp/ghost", Domain: "user", Mode: safety.ModeTrash, Bytes: 2_000_000}},
		TotalBytes:  2_000_000,
	}, true)
	if !strings.Contains(buf.String(), "已扫描应用: 42") || !strings.Contains(buf.String(), "/tmp/ghost") {
		t.Errorf("RenderOrphans missing expected output:\n%s", buf.String())
	}
}

func TestWriteJSONValidAndNoANSI(t *testing.T) {
	env := types.NewEnvelope("doctor", true, map[string]any{
		"status": "PASS",
		"note":   "plain text with <tag> & symbols",
	})
	var buf bytes.Buffer
	if err := WriteJSON(&buf, env); err != nil {
		t.Fatalf("WriteJSON failed: %v", err)
	}
	raw := buf.String()
	if strings.Contains(raw, "\x1b[") {
		t.Fatalf("JSON output contains ANSI escape sequence: %q", raw)
	}
	if !json.Valid([]byte(raw)) {
		t.Fatalf("JSON output is invalid: %s", raw)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if decoded["schema_version"] != types.SchemaVersion {
		t.Fatalf("unexpected schema_version: %v", decoded["schema_version"])
	}
	if decoded["command"] != "doctor" || decoded["dry_run"] != true {
		t.Fatalf("unexpected envelope metadata: %+v", decoded)
	}
}
