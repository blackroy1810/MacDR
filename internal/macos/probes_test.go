package macos

import (
	"os"
	"path/filepath"
	"testing"
)

func TestComputeVolumeMetrics(t *testing.T) {
	m := ComputeVolumeMetrics("/System/Volumes/Data", 500_000_000_000, 120_000_000_000, 165_000_000_000)
	if m.SystemUsedBytes != 335_000_000_000 {
		t.Fatalf("SystemUsedBytes = %d, want 335000000000", m.SystemUsedBytes)
	}
	if m.PurgeableBytes != 45_000_000_000 {
		t.Fatalf("PurgeableBytes = %d, want 45000000000", m.PurgeableBytes)
	}

	// Underflow guard when dfFree > importantAvail
	m2 := ComputeVolumeMetrics("/System/Volumes/Data", 500, 200, 150)
	if m2.PurgeableBytes != 0 {
		t.Fatalf("expected PurgeableBytes=0 on underflow guard, got %d", m2.PurgeableBytes)
	}
}

func TestParseSwapUsage(t *testing.T) {
	raw := "total = 2048.00M  used = 1024.50M  free = 1023.50M  (encrypted)\n"
	sw, err := ParseSwapUsage(raw)
	if err != nil {
		t.Fatalf("ParseSwapUsage failed: %v", err)
	}
	if !sw.Encrypted || sw.TotalBytes != 2048*1024*1024 {
		t.Fatalf("unexpected swap parsed: %#v", sw)
	}
	if sw.UsedBytes == 0 || sw.FreeBytes == 0 {
		t.Fatalf("expected non-zero used/free swap: %#v", sw)
	}
}

func TestParseDFKilobytesDedupesFilesystem(t *testing.T) {
	raw := `Filesystem     1024-blocks      Used Available Capacity iused      ifree %iused  Mounted on
/dev/disk3s5     482797652 250000000 180000000    59% 2500000 1800000000    0%   /System/Volumes/Data
/dev/disk3s6     482797652   1048576 180000000     1%       1 1800000000    0%   /System/Volumes/VM
/dev/disk3s5     482797652 250000000 180000000    59% 2500000 1800000000    0%   /Volumes/Macintosh HD
/dev/disk6s2     488281250 150000000 338281250    31%  500000 3382812500    0%   /Volumes/time machine
`
	vols := ParseDFKilobytes(raw)
	if len(vols) != 3 {
		t.Fatalf("expected 3 deduped volumes, got %d: %#v", len(vols), vols)
	}
	if vols[2].MountPoint != "/Volumes/time machine" {
		t.Fatalf("expected space-preserving mountpoint, got %q", vols[2].MountPoint)
	}
}

func TestParseSMARTJSONAndText(t *testing.T) {
	js := []byte(`{
		"model_name": "APPLE SSD AP0512Z",
		"smart_status": {"passed": true},
		"temperature": {"current": 34},
		"power_on_time": {"hours": 1234},
		"nvme_smart_health_information_log": {
			"percentage_used": 3,
			"available_spare": 100,
			"data_units_written": 50000000,
			"data_units_read": 80000000,
			"media_errors": 0
		}
	}`)
	s, err := ParseSMARTJSON(js, "/dev/disk0")
	if err != nil {
		t.Fatalf("ParseSMARTJSON failed: %v", err)
	}
	if !s.Available || !s.Passed || s.PercentageUsed != 3 || s.TemperatureC != 34 || s.WrittenBytes != 50000000*512_000 {
		t.Fatalf("unexpected SMART JSON result: %#v", s)
	}

	txt := `Model Number: APPLE SSD AP0512Z
SMART overall-health self-assessment test result: PASSED
Temperature:                        35 Celsius
Available Spare:                    100%
Percentage Used:                    4%
Data Units Read:                    80,000,000 [40.9 TB]
Data Units Written:                 50,000,000 [25.6 TB]
Power On Hours:                     1,250
Media and Data Integrity Errors:    0
`
	s2, err := ParseSMARTText(txt, "/dev/disk0")
	if err != nil {
		t.Fatalf("ParseSMARTText failed: %v", err)
	}
	if !s2.Passed || s2.PercentageUsed != 4 || s2.PowerOnHours != 1250 || s2.TemperatureC != 35 {
		t.Fatalf("unexpected SMART text result: %#v", s2)
	}
}

func TestParseLocalSnapshotsAndDSCacheHost(t *testing.T) {
	snaps := ParseLocalSnapshots(`Snapshots for disk /System/Volumes/Data:
com.apple.TimeMachine.2026-12-19-100000.local
com.apple.TimeMachine.2026-12-18-090000.local
com.apple.TimeMachine.2026-12-19-150000.local
`)
	if snaps.Count != 3 || snaps.Oldest != "com.apple.TimeMachine.2026-12-18-090000.local" || snaps.Newest != "com.apple.TimeMachine.2026-12-19-150000.local" {
		t.Fatalf("unexpected snapshots: %#v", snaps)
	}

	ds := ParseDSCacheHost(`name: play.googleapis.com
ipv6_address: ::

name: play.googleapis.com
ip_address: 0.0.0.0
`)
	if len(ds.IPv4) != 1 || ds.IPv4[0] != "0.0.0.0" || len(ds.IPv6) != 1 || ds.IPv6[0] != "::" {
		t.Fatalf("unexpected dscacheutil parse: %#v", ds)
	}
}

func TestListUserHomesSkipsSystemEntries(t *testing.T) {
	tmp := t.TempDir()
	for _, d := range []string{"alice", "bob", "Shared", "Guest", ".localized"} {
		if err := os.MkdirAll(filepath.Join(tmp, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	homes, err := ListUserHomes(tmp)
	if err != nil {
		t.Fatalf("ListUserHomes failed: %v", err)
	}
	if len(homes) != 2 || filepath.Base(homes[0]) != "alice" || filepath.Base(homes[1]) != "bob" {
		t.Fatalf("unexpected homes: %#v", homes)
	}
}
