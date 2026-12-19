package space

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"macdr/internal/config"
	"macdr/internal/macos"
)

type fakeVolumeProvider struct {
	apfs macos.VolumeMetrics
	swap macos.SwapUsage
	vols []macos.MountedVolume
}

func (f fakeVolumeProvider) GetAPFSMetrics(_ context.Context, _ string) (macos.VolumeMetrics, error) {
	return f.apfs, nil
}

func (f fakeVolumeProvider) GetSwapUsage(_ context.Context) (macos.SwapUsage, error) {
	return f.swap, nil
}

func (f fakeVolumeProvider) GetMountedVolumes(_ context.Context) ([]macos.MountedVolume, error) {
	return f.vols, nil
}

type fakeRunner struct {
	bins map[string]string
	fn   func(name string, args ...string) (macos.CmdResult, error)
}

func (f fakeRunner) LookPath(name string) (string, error) {
	if p, ok := f.bins[name]; ok {
		return p, nil
	}
	return "", errors.New("not found")
}

func (f fakeRunner) Run(_ context.Context, name string, args ...string) (macos.CmdResult, error) {
	if f.fn != nil {
		return f.fn(name, args...)
	}
	return macos.CmdResult{}, errors.New("unexpected command")
}

func writeSizedFile(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("a"), size), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestAnalyzeFullReport(t *testing.T) {
	home := t.TempDir()

	// Watchlist: one existing, one missing.
	watchExist := filepath.Join(home, "Downloads", "big.bin")
	writeSizedFile(t, watchExist, 64*1024)

	// Depth-2 directories under HomeDir + Application Support depth-1.
	writeSizedFile(t, filepath.Join(home, "work", "alpha", "f.bin"), 100*1024)
	writeSizedFile(t, filepath.Join(home, "work", "beta", "f.bin"), 300*1024)
	writeSizedFile(t, filepath.Join(home, "Library", "Application Support", "HugeApp", "data.bin"), 500*1024)

	// Oversized log (threshold set to 1 MB for fast test).
	bigLog := filepath.Join(home, ".gemini", "antigravity", "brain", "abc", ".system_generated", "tasks", "task-1.log")
	smallLog := filepath.Join(home, ".gemini", "antigravity", "brain", "abc", ".system_generated", "tasks", "task-2.log")
	writeSizedFile(t, bigLog, 1_100_000)
	writeSizedFile(t, smallLog, 100_000)

	cfg := config.Config{
		SnapshotWarnThreshold: 3,
		OversizedLogMB:        1,
		WatchlistPaths: []string{
			"~/Downloads",
			"~/does-not-exist",
		},
	}

	apfs := macos.ComputeVolumeMetrics("/System/Volumes/Data", 1_000_000_000_000, 400_000_000_000, 450_000_000_000)
	vols := fakeVolumeProvider{
		apfs: apfs,
		swap: macos.SwapUsage{TotalBytes: 2 * 1024 * 1024 * 1024, UsedBytes: 512 * 1024 * 1024, Encrypted: true},
		vols: []macos.MountedVolume{{Filesystem: "/dev/disk3s5", MountPoint: "/System/Volumes/Data", TotalBytes: apfs.TotalBytes}},
	}
	runner := fakeRunner{
		bins: map[string]string{
			"smartctl": "/opt/homebrew/bin/smartctl",
			"tmutil":   "/usr/bin/tmutil",
		},
		fn: func(name string, args ...string) (macos.CmdResult, error) {
			switch name {
			case "smartctl":
				return macos.CmdResult{Stdout: `{
					"model_name": "APPLE SSD AP1024Z",
					"smart_status": {"passed": true},
					"temperature": {"current": 36},
					"nvme_smart_health_information_log": {
						"percentage_used": 2,
						"available_spare": 100,
						"power_on_hours": 1200,
						"data_units_written": 100000
					}
				}`}, nil
			case "tmutil":
				return macos.CmdResult{Stdout: strings.Join([]string{
					"Snapshots for disk /System/Volumes/Data:",
					"com.apple.TimeMachine.2026-12-17-100000.local",
					"com.apple.TimeMachine.2026-12-18-100000.local",
					"com.apple.TimeMachine.2026-12-19-100000.local",
				}, "\n")}, nil
			default:
				return macos.CmdResult{}, errors.New("unexpected")
			}
		},
	}

	rep, err := Analyze(context.Background(), Options{
		HomeDir: home,
		TopN:    3,
		Config:  cfg,
		Volumes: vols,
		Runner:  runner,
	})
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}

	if rep.APFS.PurgeableBytes != 50_000_000_000 {
		t.Fatalf("unexpected purgeable bytes: %d", rep.APFS.PurgeableBytes)
	}
	if !rep.SMART.Available || !rep.SMART.Passed || rep.SMART.PercentageUsed != 2 {
		t.Fatalf("unexpected SMART: %+v", rep.SMART)
	}
	if rep.Snapshots.Count != 3 || !rep.SnapshotWarning {
		t.Fatalf("expected snapshot warning for count=3, got %+v", rep.Snapshots)
	}
	if !strings.Contains(rep.SnapshotThinHint, "tmutil thinlocalsnapshots") {
		t.Fatalf("missing snapshot thin hint: %q", rep.SnapshotThinHint)
	}
	if len(rep.Watchlist) != 2 || !rep.Watchlist[0].Exists || rep.Watchlist[1].Exists {
		t.Fatalf("unexpected watchlist: %+v", rep.Watchlist)
	}
	if len(rep.OversizedLogs) != 1 || rep.OversizedLogs[0].Path != bigLog {
		t.Fatalf("expected only bigLog in oversized logs, got %+v", rep.OversizedLogs)
	}
	if len(rep.TopDirs) != 3 {
		t.Fatalf("expected TopN=3, got %d (%+v)", len(rep.TopDirs), rep.TopDirs)
	}
	// Ensure descending order and HugeApp included.
	if rep.TopDirs[0].Bytes < rep.TopDirs[1].Bytes || rep.TopDirs[1].Bytes < rep.TopDirs[2].Bytes {
		t.Fatalf("TopDirs not sorted descending: %+v", rep.TopDirs)
	}
	if !strings.HasSuffix(rep.TopDirs[0].Path, "HugeApp") && !strings.HasSuffix(rep.TopDirs[0].Path, filepath.Join(".gemini", "antigravity")) {
		t.Fatalf("unexpected top dir: %s", rep.TopDirs[0].Path)
	}
}

func TestAnalyzeScanPathDepth1(t *testing.T) {
	scanDir := t.TempDir()
	writeSizedFile(t, filepath.Join(scanDir, "small.bin"), 4*1024)
	writeSizedFile(t, filepath.Join(scanDir, "large", "data.bin"), 256*1024)
	writeSizedFile(t, filepath.Join(scanDir, "medium.bin"), 64*1024)

	rep, err := Analyze(context.Background(), Options{
		ScanPath: scanDir,
		TopN:     2,
		Volumes:  fakeVolumeProvider{},
		Runner:   fakeRunner{},
		Config:   config.DefaultConfig(),
	})
	if err != nil {
		t.Fatalf("Analyze ScanPath failed: %v", err)
	}
	if len(rep.TopDirs) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(rep.TopDirs))
	}
	if filepath.Base(rep.TopDirs[0].Path) != "large" || filepath.Base(rep.TopDirs[1].Path) != "medium.bin" {
		t.Fatalf("unexpected ScanPath sort order: %+v", rep.TopDirs)
	}
}
