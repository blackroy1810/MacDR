package macos

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// VolumeMetrics reconciles macOS APFS storage across all four reporting lenses.
type VolumeMetrics struct {
	MountPoint           string `json:"mount_point"`
	TotalBytes           uint64 `json:"total_bytes"`
	DFPhysicalFreeBytes  uint64 `json:"df_physical_free_bytes"`
	SystemAvailableBytes uint64 `json:"system_available_bytes"`
	SystemUsedBytes      uint64 `json:"system_used_bytes"`
	PurgeableBytes       uint64 `json:"purgeable_bytes"`
}

// ComputeVolumeMetrics derives Used and Purgeable bytes safely without integer underflow.
func ComputeVolumeMetrics(mountPoint string, total, dfFree, importantAvail uint64) VolumeMetrics {
	if importantAvail == 0 {
		importantAvail = dfFree
	}
	var sysUsed uint64
	if total > importantAvail {
		sysUsed = total - importantAvail
	}
	var purgeable uint64
	if importantAvail > dfFree {
		purgeable = importantAvail - dfFree
	}
	return VolumeMetrics{
		MountPoint:           mountPoint,
		TotalBytes:           total,
		DFPhysicalFreeBytes:  dfFree,
		SystemAvailableBytes: importantAvail,
		SystemUsedBytes:      sysUsed,
		PurgeableBytes:       purgeable,
	}
}

// SwapUsage represents macOS virtual memory swap totals from `sysctl vm.swapusage`.
type SwapUsage struct {
	TotalBytes uint64 `json:"total_bytes"`
	UsedBytes  uint64 `json:"used_bytes"`
	FreeBytes  uint64 `json:"free_bytes"`
	Encrypted  bool   `json:"encrypted"`
	Raw        string `json:"raw,omitempty"`
}

// MountedVolume describes a deduped filesystem entry from `df -k`.
type MountedVolume struct {
	Filesystem string `json:"filesystem"`
	MountPoint string `json:"mount_point"`
	TotalBytes uint64 `json:"total_bytes"`
	UsedBytes  uint64 `json:"used_bytes"`
	AvailBytes uint64 `json:"avail_bytes"`
	Capacity   string `json:"capacity"`
}

// VolumeStatsProvider abstracts macOS volume, swap, and mount queries for testing.
type VolumeStatsProvider interface {
	GetAPFSMetrics(ctx context.Context, mountPath string) (VolumeMetrics, error)
	GetSwapUsage(ctx context.Context) (SwapUsage, error)
	GetMountedVolumes(ctx context.Context) ([]MountedVolume, error)
}

// NativeVolumeProvider implements VolumeStatsProvider using cgo Foundation + sysctl/df.
type NativeVolumeProvider struct {
	Runner Runner
}

// GetAPFSMetrics returns APFS four-metric storage accounting via macOS Foundation.
func (p NativeVolumeProvider) GetAPFSMetrics(_ context.Context, mountPath string) (VolumeMetrics, error) {
	if mountPath == "" {
		mountPath = "/System/Volumes/Data"
	}
	return queryAPFSCapacityNative(mountPath)
}

// GetSwapUsage queries `sysctl -n vm.swapusage`.
func (p NativeVolumeProvider) GetSwapUsage(ctx context.Context) (SwapUsage, error) {
	r := p.runner()
	res, err := r.Run(ctx, "sysctl", "-n", "vm.swapusage")
	if err != nil {
		return SwapUsage{}, fmt.Errorf("sysctl vm.swapusage: %w", err)
	}
	return ParseSwapUsage(res.Stdout)
}

// GetMountedVolumes queries deduped Data, VM, and external /Volumes/* entries via `df -k`.
func (p NativeVolumeProvider) GetMountedVolumes(ctx context.Context) ([]MountedVolume, error) {
	r := p.runner()
	targets := []string{"/System/Volumes/Data", "/System/Volumes/VM"}
	if entries, err := os.ReadDir("/Volumes"); err == nil {
		for _, e := range entries {
			targets = append(targets, filepath.Join("/Volumes", e.Name()))
		}
	}
	args := append([]string{"-k"}, targets...)
	res, err := r.Run(ctx, "df", args...)
	if err != nil && strings.TrimSpace(res.Stdout) == "" {
		return nil, fmt.Errorf("df -k: %w", err)
	}
	return ParseDFKilobytes(res.Stdout), nil
}

func (p NativeVolumeProvider) runner() Runner {
	if p.Runner != nil {
		return p.Runner
	}
	return ExecRunner{}
}

var swapFieldRe = regexp.MustCompile(`(total|used|free)\s*=\s*([0-9]+(?:\.[0-9]+)?)([KMGT])`)

// ParseSwapUsage parses `sysctl -n vm.swapusage` output into byte counts.
func ParseSwapUsage(raw string) (SwapUsage, error) {
	s := SwapUsage{
		Raw:       strings.TrimSpace(raw),
		Encrypted: strings.Contains(raw, "(encrypted)"),
	}
	matches := swapFieldRe.FindAllStringSubmatch(raw, -1)
	if len(matches) == 0 {
		return s, fmt.Errorf("unrecognized swapusage output: %q", strings.TrimSpace(raw))
	}
	for _, m := range matches {
		val, err := strconv.ParseFloat(m[2], 64)
		if err != nil {
			continue
		}
		var mult float64 = 1
		switch m[3] {
		case "K":
			mult = 1024
		case "M":
			mult = 1024 * 1024
		case "G":
			mult = 1024 * 1024 * 1024
		case "T":
			mult = 1024 * 1024 * 1024 * 1024
		}
		b := uint64(val * mult)
		switch m[1] {
		case "total":
			s.TotalBytes = b
		case "used":
			s.UsedBytes = b
		case "free":
			s.FreeBytes = b
		}
	}
	return s, nil
}

// ParseDFKilobytes parses macOS `df -k` output and deduplicates by Filesystem column.
func ParseDFKilobytes(stdout string) []MountedVolume {
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	seen := make(map[string]bool)
	var out []MountedVolume
	for i, line := range lines {
		if i == 0 || strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 9 {
			continue
		}
		fs := fields[0]
		if seen[fs] {
			continue
		}
		seen[fs] = true
		totKB, _ := strconv.ParseUint(fields[1], 10, 64)
		usedKB, _ := strconv.ParseUint(fields[2], 10, 64)
		availKB, _ := strconv.ParseUint(fields[3], 10, 64)
		capPct := fields[4]
		// macOS df -k columns: Filesystem 1024-blocks Used Available Capacity iused ifree %iused Mounted on
		mount := strings.Join(fields[8:], " ")
		out = append(out, MountedVolume{
			Filesystem: fs,
			MountPoint: mount,
			TotalBytes: totKB * 1024,
			UsedBytes:  usedKB * 1024,
			AvailBytes: availKB * 1024,
			Capacity:   capPct,
		})
	}
	return out
}

// SMARTInfo summarizes Apple NVMe SSD health and wear metrics from `smartctl`.
type SMARTInfo struct {
	Available         bool   `json:"available"`
	Device            string `json:"device"`
	ModelName         string `json:"model_name,omitempty"`
	OverallHealth     string `json:"overall_health"`
	Passed            bool   `json:"passed"`
	PercentageUsed    int    `json:"percentage_used"`
	AvailableSparePct int    `json:"available_spare_pct"`
	TemperatureC      int    `json:"temperature_c"`
	PowerOnHours      uint64 `json:"power_on_hours"`
	DataUnitsWritten  uint64 `json:"data_units_written"`
	DataUnitsRead     uint64 `json:"data_units_read"`
	WrittenBytes      uint64 `json:"written_bytes"`
	ReadBytes         uint64 `json:"read_bytes"`
	MediaErrors       uint64 `json:"media_errors"`
	ErrorMessage      string `json:"error_message,omitempty"`
}

// QuerySMART runs `smartctl -a -j <device>` (falling back to plain text if JSON parsing fails).
func QuerySMART(ctx context.Context, r Runner, device string) SMARTInfo {
	if device == "" {
		device = "/dev/disk0"
	}
	info := SMARTInfo{Device: device}
	if _, err := r.LookPath("smartctl"); err != nil {
		info.ErrorMessage = "smartctl not installed (install via: brew install smartmontools)"
		return info
	}

	res, err := r.Run(ctx, "smartctl", "-a", "-j", device)
	if strings.TrimSpace(res.Stdout) != "" {
		if parsed, perr := ParseSMARTJSON([]byte(res.Stdout), device); perr == nil {
			return parsed
		}
	}

	// Fallback to plain-text output
	resTxt, errTxt := r.Run(ctx, "smartctl", "-a", device)
	if strings.TrimSpace(resTxt.Stdout) != "" {
		if parsed, perr := ParseSMARTText(resTxt.Stdout, device); perr == nil {
			return parsed
		}
	}

	if err != nil {
		info.ErrorMessage = fmt.Sprintf("unable to read SMART from %s: %v", device, err)
	} else if errTxt != nil {
		info.ErrorMessage = fmt.Sprintf("unable to read SMART from %s: %v", device, errTxt)
	} else {
		info.ErrorMessage = fmt.Sprintf("empty SMART output from %s", device)
	}
	return info
}

// ParseSMARTJSON parses `smartctl -a -j` NVMe JSON output.
func ParseSMARTJSON(data []byte, device string) (SMARTInfo, error) {
	var raw struct {
		ModelName   string `json:"model_name"`
		SmartStatus struct {
			Passed bool `json:"passed"`
		} `json:"smart_status"`
		Temperature struct {
			Current int `json:"current"`
		} `json:"temperature"`
		PowerOnTime struct {
			Hours uint64 `json:"hours"`
		} `json:"power_on_time"`
		NVMeLog struct {
			PercentageUsed   int    `json:"percentage_used"`
			AvailableSpare   int    `json:"available_spare"`
			Temperature      int    `json:"temperature"`
			PowerOnHours     uint64 `json:"power_on_hours"`
			DataUnitsWritten uint64 `json:"data_units_written"`
			DataUnitsRead    uint64 `json:"data_units_read"`
			MediaErrors      uint64 `json:"media_errors"`
		} `json:"nvme_smart_health_information_log"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return SMARTInfo{}, err
	}
	if raw.ModelName == "" && raw.NVMeLog.DataUnitsWritten == 0 && raw.NVMeLog.AvailableSpare == 0 && !raw.SmartStatus.Passed {
		return SMARTInfo{}, fmt.Errorf("missing NVMe SMART fields")
	}

	temp := raw.Temperature.Current
	if temp == 0 {
		temp = raw.NVMeLog.Temperature
	}
	hours := raw.PowerOnTime.Hours
	if hours == 0 {
		hours = raw.NVMeLog.PowerOnHours
	}
	health := "FAILED"
	if raw.SmartStatus.Passed {
		health = "PASSED"
	}
	// NVMe Data Unit = 1000 * 512 bytes = 512,000 bytes.
	const nvmeUnitBytes = 512_000
	return SMARTInfo{
		Available:         true,
		Device:            device,
		ModelName:         raw.ModelName,
		OverallHealth:     health,
		Passed:            raw.SmartStatus.Passed,
		PercentageUsed:    raw.NVMeLog.PercentageUsed,
		AvailableSparePct: raw.NVMeLog.AvailableSpare,
		TemperatureC:      temp,
		PowerOnHours:      hours,
		DataUnitsWritten:  raw.NVMeLog.DataUnitsWritten,
		DataUnitsRead:     raw.NVMeLog.DataUnitsRead,
		WrittenBytes:      raw.NVMeLog.DataUnitsWritten * nvmeUnitBytes,
		ReadBytes:         raw.NVMeLog.DataUnitsRead * nvmeUnitBytes,
		MediaErrors:       raw.NVMeLog.MediaErrors,
	}, nil
}

var numRe = regexp.MustCompile(`[0-9,]+`)

// ParseSMARTText parses plain-text `smartctl -a /dev/disk0` output as a fallback.
func ParseSMARTText(stdout string, device string) (SMARTInfo, error) {
	info := SMARTInfo{Device: device}
	for _, line := range strings.Split(stdout, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		switch {
		case key == "Model Number":
			info.ModelName = val
		case strings.Contains(key, "SMART overall-health"):
			info.OverallHealth = val
			info.Passed = strings.EqualFold(val, "PASSED")
		case key == "Percentage Used":
			info.PercentageUsed = parseLeadingInt(val)
		case key == "Available Spare":
			info.AvailableSparePct = parseLeadingInt(val)
		case key == "Temperature":
			info.TemperatureC = parseLeadingInt(val)
		case key == "Power On Hours":
			info.PowerOnHours = parseLeadingUint64(val)
		case key == "Data Units Written":
			info.DataUnitsWritten = parseLeadingUint64(val)
			info.WrittenBytes = info.DataUnitsWritten * 512_000
		case key == "Data Units Read":
			info.DataUnitsRead = parseLeadingUint64(val)
			info.ReadBytes = info.DataUnitsRead * 512_000
		case key == "Media and Data Integrity Errors":
			info.MediaErrors = parseLeadingUint64(val)
		}
	}
	if info.OverallHealth == "" {
		return SMARTInfo{}, fmt.Errorf("SMART health line not found")
	}
	info.Available = true
	return info, nil
}

func parseLeadingInt(s string) int {
	return int(parseLeadingUint64(s))
}

func parseLeadingUint64(s string) uint64 {
	m := numRe.FindString(s)
	if m == "" {
		return 0
	}
	n, _ := strconv.ParseUint(strings.ReplaceAll(m, ",", ""), 10, 64)
	return n
}

// SnapshotReport summarizes local APFS Time Machine snapshots.
type SnapshotReport struct {
	Count  int      `json:"count"`
	Names  []string `json:"names,omitempty"`
	Oldest string   `json:"oldest,omitempty"`
	Newest string   `json:"newest,omitempty"`
}

// QueryLocalSnapshots lists local APFS Time Machine snapshots on mountPoint.
func QueryLocalSnapshots(ctx context.Context, r Runner, mountPoint string) (SnapshotReport, error) {
	if mountPoint == "" {
		mountPoint = "/System/Volumes/Data"
	}
	res, err := r.Run(ctx, "tmutil", "listlocalsnapshots", mountPoint)
	if err != nil && strings.TrimSpace(res.Stdout) == "" {
		return SnapshotReport{}, err
	}
	return ParseLocalSnapshots(res.Stdout), nil
}

// ParseLocalSnapshots extracts sorted `com.apple.TimeMachine.*` snapshot identifiers.
func ParseLocalSnapshots(stdout string) SnapshotReport {
	var names []string
	for _, line := range strings.Split(stdout, "\n") {
		s := strings.TrimSpace(line)
		if strings.Contains(s, "com.apple.TimeMachine.") {
			names = append(names, s)
		}
	}
	sort.Strings(names)
	rep := SnapshotReport{Count: len(names), Names: names}
	if len(names) > 0 {
		rep.Oldest = names[0]
		rep.Newest = names[len(names)-1]
	}
	return rep
}

// DSCacheHost holds IPv4 and IPv6 addresses returned by `dscacheutil -q host -a name <host>`.
type DSCacheHost struct {
	Host string   `json:"host"`
	IPv4 []string `json:"ipv4,omitempty"`
	IPv6 []string `json:"ipv6,omitempty"`
}

// QueryDSCacheHost queries macOS Directory Service host resolution (matching native apps & Go binaries).
func QueryDSCacheHost(ctx context.Context, r Runner, host string) (DSCacheHost, error) {
	res, err := r.Run(ctx, "dscacheutil", "-q", "host", "-a", "name", host)
	if err != nil {
		return DSCacheHost{Host: host}, err
	}
	parsed := ParseDSCacheHost(res.Stdout)
	parsed.Host = host
	return parsed, nil
}

// ParseDSCacheHost parses `dscacheutil -q host` key-value lines.
func ParseDSCacheHost(stdout string) DSCacheHost {
	var out DSCacheHost
	for _, line := range strings.Split(stdout, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		switch key {
		case "ip_address":
			out.IPv4 = append(out.IPv4, val)
		case "ipv6_address":
			out.IPv6 = append(out.IPv6, val)
		}
	}
	return out
}

// ReadPlistJSON converts a binary or XML macOS plist to JSON via `plutil`.
func ReadPlistJSON(ctx context.Context, r Runner, plistPath string) ([]byte, error) {
	res, err := r.Run(ctx, "plutil", "-convert", "json", "-o", "-", plistPath)
	if err != nil {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("plutil %s: %s", plistPath, msg)
	}
	return []byte(res.Stdout), nil
}

// ListUserHomes returns non-system user home directories under usersRoot (default `/Users`) without hardcoding PII.
func ListUserHomes(usersRoot string) ([]string, error) {
	if usersRoot == "" {
		usersRoot = "/Users"
	}
	entries, err := os.ReadDir(usersRoot)
	if err != nil {
		return nil, err
	}
	var homes []string
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || strings.HasPrefix(name, ".") || name == "Shared" || name == "Guest" {
			continue
		}
		homes = append(homes, filepath.Join(usersRoot, name))
	}
	sort.Strings(homes)
	return homes, nil
}
