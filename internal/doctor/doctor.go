package doctor

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"macdr/internal/config"
	"macdr/internal/macos"
	"macdr/internal/types"
)

const (
	defaultUsersRoot          = "/Users"
	defaultHostsPath          = "/etc/hosts"
	defaultTMPLISTPath        = "/Library/Preferences/com.apple.TimeMachine.plist"
	defaultSpotlightPlistPath = "/System/Volumes/Data/.Spotlight-V100/VolumeConfiguration.plist"
	defaultDiagDir            = "/Library/Logs/DiagnosticReports"
	defaultSnapshotThresh     = 3
	snapshotThinCmd           = "sudo tmutil thinlocalsnapshots /System/Volumes/Data 50000000000 4"
)

var otherUserGeminiExclusions = []string{
	".gemini/antigravity-backup",
	".gemini/antigravity/browser_recordings",
	".gemini/antigravity-ide/browser_recordings",
	".gemini/antigravity-browser-profile",
}

var diagPrefixes = []string{
	"AddressBook",
	"mds_stores",
	"spotlightknowledged",
	"knowledgeconstructiond",
}

// CheckResult describes the outcome of a single baseline diagnostic check.
type CheckResult struct {
	ID         string       `json:"id"`
	Domain     string       `json:"domain"`
	Name       string       `json:"name"`
	Status     types.Status `json:"status"`
	Summary    string       `json:"summary"`
	Evidence   []string     `json:"evidence,omitempty"`
	Fixable    bool         `json:"fixable"`
	FixID      string       `json:"fix_id,omitempty"`
	FixPreview string       `json:"fix_preview,omitempty"`
	FixHint    string       `json:"fix_hint,omitempty"`
}

// FixResult describes the outcome of previewing or applying a remediation.
type FixResult struct {
	FixID   string `json:"fix_id"`
	CheckID string `json:"check_id"`
	Status  string `json:"status"` // dry_run | applied | skipped | error
	Preview string `json:"preview"`
	Message string `json:"message,omitempty"`
}

// Report aggregates baseline checks, status counts, and optional fix results.
type Report struct {
	Checks     []CheckResult        `json:"checks"`
	Counts     map[types.Status]int `json:"counts"`
	FixResults []FixResult          `json:"fix_results,omitempty"`
}

// Options configures doctor baseline checks and allows full dependency injection for tests.
type Options struct {
	Runner             macos.Runner
	Config             config.Config
	HomeDir            string
	UsersRoot          string
	HostsPath          string
	TMPLISTPath        string
	SpotlightPlistPath string
	DiagDir            string
	Now                func() time.Time
}

func (o *Options) withDefaults() Options {
	out := *o
	if out.Runner == nil {
		out.Runner = macos.ExecRunner{}
	}
	if out.HomeDir == "" {
		if h, err := config.ResolveUserHome(); err == nil {
			out.HomeDir = filepath.Clean(h)
		}
	} else {
		out.HomeDir = filepath.Clean(out.HomeDir)
	}
	if out.UsersRoot == "" {
		out.UsersRoot = defaultUsersRoot
	}
	if out.HostsPath == "" {
		out.HostsPath = defaultHostsPath
	}
	if out.TMPLISTPath == "" {
		out.TMPLISTPath = defaultTMPLISTPath
	}
	if out.SpotlightPlistPath == "" {
		out.SpotlightPlistPath = defaultSpotlightPlistPath
	}
	if out.DiagDir == "" {
		out.DiagDir = defaultDiagDir
	}
	if out.Now == nil {
		out.Now = time.Now
	}
	return out
}

// Run executes all 6 read-only workstation baseline diagnostic domains.
func Run(ctx context.Context, opts Options) Report {
	o := opts.withDefaults()
	checks := []CheckResult{
		checkTelemetry(ctx, o),
		checkTimeMachineConfig(ctx, o),
		checkTimeMachineSnapshots(ctx, o),
		checkSpotlight(ctx, o),
		checkPower(ctx, o),
		checkWritePIMDiag(o),
		checkWritePIMABCDI(o),
		checkWritePIMAccounts(ctx, o),
		checkMiscBadge(ctx, o),
		checkMiscADB(ctx, o),
	}
	counts := map[types.Status]int{
		types.StatusPass: 0,
		types.StatusWarn: 0,
		types.StatusFail: 0,
		types.StatusSkip: 0,
	}
	for _, c := range checks {
		counts[c.Status]++
	}
	return Report{Checks: checks, Counts: counts}
}

func expandWithHome(home, p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" {
		if home != "" {
			return filepath.Clean(home)
		}
		return config.ExpandPath(p)
	}
	if strings.HasPrefix(p, "~/") && home != "" {
		return filepath.Clean(filepath.Join(home, p[2:]))
	}
	return config.ExpandPath(p)
}

func parseHostsFile(path string) (map[string]map[string]bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	hosts := make(map[string]map[string]bool)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = line[:idx]
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		ip := fields[0]
		for _, h := range fields[1:] {
			hl := strings.ToLower(h)
			if hosts[hl] == nil {
				hosts[hl] = make(map[string]bool)
			}
			hosts[hl][ip] = true
		}
	}
	return hosts, scanner.Err()
}

func telemetryMissingHosts(ctx context.Context, o Options) (missingHostsFile []string, missingDNS []string, allowBlocked []string, err error) {
	hostsMap, err := parseHostsFile(o.HostsPath)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, h := range o.Config.TelemetryBlockedHosts {
		hl := strings.ToLower(strings.TrimSpace(h))
		if hl == "" {
			continue
		}
		ips := hostsMap[hl]
		if !ips["0.0.0.0"] || !ips["::"] {
			missingHostsFile = append(missingHostsFile, hl)
		}
		ds, derr := macos.QueryDSCacheHost(ctx, o.Runner, hl)
		hasV4 := derr == nil && contains(ds.IPv4, "0.0.0.0")
		hasV6 := derr == nil && contains(ds.IPv6, "::")
		if !hasV4 || !hasV6 {
			missingDNS = append(missingDNS, hl)
		}
	}
	for _, h := range o.Config.TelemetryMustAllowHosts {
		hl := strings.ToLower(strings.TrimSpace(h))
		if hl == "" {
			continue
		}
		ips := hostsMap[hl]
		if ips["0.0.0.0"] || ips["::"] || ips["127.0.0.1"] || ips["::1"] {
			allowBlocked = append(allowBlocked, hl)
		}
	}
	return missingHostsFile, missingDNS, allowBlocked, nil
}

func checkTelemetry(ctx context.Context, o Options) CheckResult {
	res := CheckResult{
		ID:     "telemetry",
		Domain: "telemetry",
		Name:   "Telemetry Hosts & DNS Resolution",
	}
	missingHosts, missingDNS, allowBlocked, err := telemetryMissingHosts(ctx, o)
	if err != nil {
		res.Status = types.StatusSkip
		res.Summary = fmt.Sprintf("unable to read %s", o.HostsPath)
		res.Evidence = []string{err.Error()}
		return res
	}

	if len(missingHosts) == 0 && len(missingDNS) == 0 && len(allowBlocked) == 0 {
		res.Status = types.StatusPass
		res.Summary = fmt.Sprintf("%d telemetry host(s) blocked (IPv4+IPv6) and %d allowlist host(s) clear",
			len(o.Config.TelemetryBlockedHosts), len(o.Config.TelemetryMustAllowHosts))
		return res
	}

	var ev []string
	for _, h := range allowBlocked {
		ev = append(ev, fmt.Sprintf("must-allow host is blocked in %s: %s", o.HostsPath, h))
	}
	for _, h := range missingHosts {
		ev = append(ev, fmt.Sprintf("missing 0.0.0.0 and/or :: entry in %s for %s", o.HostsPath, h))
	}
	for _, h := range missingDNS {
		ev = append(ev, fmt.Sprintf("dscacheutil does not resolve both 0.0.0.0 and :: for %s", h))
	}
	res.Evidence = ev

	if len(allowBlocked) > 0 {
		res.Status = types.StatusFail
		res.Summary = fmt.Sprintf("%d must-allow host(s) erroneously blocked in %s", len(allowBlocked), o.HostsPath)
		res.FixHint = fmt.Sprintf("manually remove %s from %s and flush DNS cache", strings.Join(allowBlocked, ", "), o.HostsPath)
		return res
	}

	res.Status = types.StatusWarn
	res.Summary = "telemetry host blocking or DNS cache is incomplete"
	res.Fixable = true
	res.FixID = "fix_telemetry"
	res.FixPreview = buildTelemetryPreview(o.HostsPath, missingHosts)
	res.FixHint = res.FixPreview
	return res
}

func buildTelemetryPreview(hostsPath string, missingHosts []string) string {
	var parts []string
	for _, h := range missingHosts {
		parts = append(parts, fmt.Sprintf("append '0.0.0.0 %s' and ':: %s' to %s", h, h, hostsPath))
	}
	parts = append(parts, "sudo dscacheutil -flushcache && sudo killall -HUP mDNSResponder")
	return strings.Join(parts, "; ")
}

func isPathExcluded(target string, exclusions []string) bool {
	ct := filepath.Clean(target)
	for _, raw := range exclusions {
		ce := filepath.Clean(raw)
		if ct == ce || strings.HasPrefix(ct, ce+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

func collectTMStatus(ctx context.Context, o Options) (autoBackup bool, missing []string, err error) {
	seen := make(map[string]bool)
	var existing []string
	addIfExists := func(p string) {
		cp := filepath.Clean(p)
		if seen[cp] {
			return
		}
		seen[cp] = true
		if _, statErr := os.Lstat(cp); statErr != nil {
			return
		}
		existing = append(existing, cp)
	}

	for _, raw := range o.Config.TimeMachineRequiredExclusions {
		if exp := expandWithHome(o.HomeDir, raw); exp != "" {
			addIfExists(exp)
		}
	}

	if homes, herr := macos.ListUserHomes(o.UsersRoot); herr == nil {
		curHome := filepath.Clean(o.HomeDir)
		for _, uh := range homes {
			if filepath.Clean(uh) == curHome {
				continue
			}
			for _, rel := range otherUserGeminiExclusions {
				addIfExists(filepath.Join(uh, rel))
			}
		}
	}
	sort.Strings(existing)

	// Primary path: `defaults read <plist> AutoBackup` + `tmutil isexcluded <paths...>`.
	// Unlike `plutil -convert json`, this handles binary NSData/NSDate keys in TimeMachine.plist
	// and inspects both fixed-path (`-p`) and sticky xattr exclusions.
	abOut, abErr := o.Runner.Run(ctx, "defaults", "read", o.TMPLISTPath, "AutoBackup")
	if abErr == nil {
		abVal := strings.TrimSpace(abOut.Stdout)
		if abVal == "0" || abVal == "1" || strings.EqualFold(abVal, "true") || strings.EqualFold(abVal, "false") {
			autoBackup = abVal == "1" || strings.EqualFold(abVal, "true")
			if len(existing) == 0 {
				return autoBackup, nil, nil
			}
			args := append([]string{"isexcluded"}, existing...)
			exOut, exErr := o.Runner.Run(ctx, "tmutil", args...)
			if exErr == nil && strings.Contains(exOut.Stdout, "[") {
				for _, line := range strings.Split(exOut.Stdout, "\n") {
					t := strings.TrimSpace(line)
					if strings.HasPrefix(t, "[Included]") {
						p := strings.TrimSpace(strings.TrimPrefix(t, "[Included]"))
						if p != "" {
							missing = append(missing, filepath.Clean(p))
						}
					}
				}
				sort.Strings(missing)
				return autoBackup, missing, nil
			}
		}
	}

	// Fallback path: `plutil -convert json` (works for pure JSON-compatible plists and mocked runners).
	data, perr := macos.ReadPlistJSON(ctx, o.Runner, o.TMPLISTPath)
	if perr != nil {
		return false, nil, perr
	}
	var plist struct {
		AutoBackup any      `json:"AutoBackup"`
		SkipPaths  []string `json:"SkipPaths"`
	}
	if err := json.Unmarshal(data, &plist); err != nil {
		return false, nil, err
	}
	switch v := plist.AutoBackup.(type) {
	case bool:
		autoBackup = v
	case float64:
		autoBackup = v != 0
	}
	for _, cp := range existing {
		if !isPathExcluded(cp, plist.SkipPaths) {
			missing = append(missing, cp)
		}
	}
	sort.Strings(missing)
	return autoBackup, missing, nil
}

func checkTimeMachineConfig(ctx context.Context, o Options) CheckResult {
	res := CheckResult{
		ID:     "timemachine.config",
		Domain: "timemachine",
		Name:   "Time Machine AutoBackup & Exclusions",
	}
	autoBackup, missing, err := collectTMStatus(ctx, o)
	if err != nil {
		res.Status = types.StatusSkip
		res.Summary = "unable to read Time Machine plist"
		res.Evidence = []string{err.Error()}
		res.FixHint = "grant Full Disk Access or check " + o.TMPLISTPath
		return res
	}

	var ev []string
	if autoBackup {
		ev = append(ev, "AutoBackup is enabled (expected manual mode: false)")
	}
	for _, m := range missing {
		ev = append(ev, "missing exclusion: "+m)
	}

	if !autoBackup && len(missing) == 0 {
		res.Status = types.StatusPass
		res.Summary = "manual backup mode active and all existing required exclusions present"
		return res
	}

	res.Status = types.StatusWarn
	res.Evidence = ev
	if len(missing) > 0 {
		var cmds []string
		for _, m := range missing {
			cmds = append(cmds, fmt.Sprintf("sudo tmutil addexclusion -p %q", m))
		}
		res.Summary = fmt.Sprintf("%d required Time Machine exclusion(s) missing", len(missing))
		if autoBackup {
			res.Summary += "; AutoBackup is enabled"
		}
		res.Fixable = true
		res.FixID = "fix_tm_exclusions"
		res.FixPreview = strings.Join(cmds, " && ")
		res.FixHint = res.FixPreview
		return res
	}

	res.Summary = "Time Machine AutoBackup is enabled (manual mode recommended)"
	res.FixHint = "disable automatic backups in System Settings → General → Time Machine (or: sudo tmutil disable)"
	return res
}

func checkTimeMachineSnapshots(ctx context.Context, o Options) CheckResult {
	res := CheckResult{
		ID:     "timemachine.snapshots",
		Domain: "timemachine",
		Name:   "Local APFS Snapshots",
	}
	snaps, err := macos.QueryLocalSnapshots(ctx, o.Runner, "/System/Volumes/Data")
	if err != nil {
		res.Status = types.StatusSkip
		res.Summary = "unable to query local APFS snapshots"
		res.Evidence = []string{err.Error()}
		return res
	}
	thresh := o.Config.SnapshotWarnThreshold
	if thresh <= 0 {
		thresh = defaultSnapshotThresh
	}
	if snaps.Count >= thresh {
		res.Status = types.StatusWarn
		res.Summary = fmt.Sprintf("%d local APFS snapshots present (threshold: %d)", snaps.Count, thresh)
		res.Evidence = snaps.Names
		res.Fixable = true
		res.FixID = "fix_tm_snapshots"
		res.FixPreview = snapshotThinCmd
		res.FixHint = snapshotThinCmd
		return res
	}
	res.Status = types.StatusPass
	res.Summary = fmt.Sprintf("%d local APFS snapshot(s) (threshold: %d)", snaps.Count, thresh)
	return res
}

func checkSpotlight(ctx context.Context, o Options) CheckResult {
	res := CheckResult{
		ID:     "spotlight",
		Domain: "spotlight",
		Name:   "Spotlight Exclusions",
	}
	data, err := macos.ReadPlistJSON(ctx, o.Runner, o.SpotlightPlistPath)
	if err != nil {
		res.Status = types.StatusSkip
		res.Summary = "Spotlight VolumeConfiguration.plist unreadable (degraded gracefully)"
		res.Evidence = []string{err.Error()}
		res.FixHint = "系统设置 → 聚焦 → 搜索隐私"
		return res
	}
	var plist struct {
		Exclusions []string `json:"Exclusions"`
	}
	if err := json.Unmarshal(data, &plist); err != nil {
		res.Status = types.StatusSkip
		res.Summary = "failed to parse Spotlight configuration JSON"
		res.Evidence = []string{err.Error()}
		res.FixHint = "系统设置 → 聚焦 → 搜索隐私"
		return res
	}

	var missing []string
	for _, raw := range o.Config.SpotlightRecommended {
		p := expandWithHome(o.HomeDir, raw)
		if p == "" {
			continue
		}
		if _, err := os.Lstat(p); err != nil {
			continue
		}
		if !isPathExcluded(p, plist.Exclusions) {
			missing = append(missing, p)
		}
	}
	if len(missing) == 0 {
		res.Status = types.StatusPass
		res.Summary = "all existing recommended Spotlight exclusions are configured"
		return res
	}
	res.Status = types.StatusWarn
	res.Summary = fmt.Sprintf("%d recommended path(s) not excluded from Spotlight", len(missing))
	for _, m := range missing {
		res.Evidence = append(res.Evidence, "not excluded: "+m)
	}
	res.FixHint = "系统设置 → 聚焦 → 搜索隐私"
	return res
}

var pmsetKVRe = regexp.MustCompile(`^\s*([a-zA-Z0-9_]+)\s+([0-9]+)`)

func parsePMSetACPower(stdout string) (powernap int, womp int, foundPowernap bool, foundWomp bool) {
	inAC := false
	for _, line := range strings.Split(stdout, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "AC Power:") {
			inAC = true
			continue
		}
		if inAC && strings.HasSuffix(trim, ":") && !strings.HasPrefix(trim, "AC Power:") {
			inAC = false
			continue
		}
		if !inAC {
			continue
		}
		if m := pmsetKVRe.FindStringSubmatch(line); m != nil {
			val, err := strconv.Atoi(m[2])
			if err != nil {
				continue
			}
			switch m[1] {
			case "powernap":
				powernap = val
				foundPowernap = true
			case "womp":
				womp = val
				foundWomp = true
			}
		}
	}
	return
}

func parsePMSetAssertions(stdout string) []string {
	var flags []string
	inListed := false
	for _, line := range strings.Split(stdout, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" {
			continue
		}
		if strings.HasPrefix(trim, "Listed by owning process:") {
			inListed = true
			continue
		}
		if !inListed {
			if strings.HasPrefix(trim, "PreventUserIdleSystemSleep") {
				fields := strings.Fields(trim)
				if len(fields) >= 2 && fields[1] != "0" {
					flags = append(flags, trim)
				}
			}
			if strings.Contains(trim, "MAGICWAKE") {
				fields := strings.Fields(trim)
				if len(fields) >= 2 && fields[1] != "0" {
					flags = append(flags, trim)
				}
			}
			continue
		}
		if strings.Contains(trim, "MAGICWAKE") || strings.Contains(trim, "PreventUserIdleSystemSleep") {
			flags = append(flags, trim)
		}
	}
	return flags
}

func checkPower(ctx context.Context, o Options) CheckResult {
	res := CheckResult{
		ID:     "power",
		Domain: "power",
		Name:   "Power & Sleep Assertions",
	}
	custom, err := o.Runner.Run(ctx, "pmset", "-g", "custom")
	if err != nil && strings.TrimSpace(custom.Stdout) == "" {
		res.Status = types.StatusSkip
		res.Summary = "unable to run pmset -g custom"
		res.Evidence = []string{err.Error()}
		return res
	}
	powernap, womp, hasPN, hasWomp := parsePMSetACPower(custom.Stdout)
	var ev []string
	needsPowerFix := false
	if hasPN && powernap != 0 {
		ev = append(ev, fmt.Sprintf("AC Power powernap=%d (expected 0)", powernap))
		needsPowerFix = true
	}
	if hasWomp && womp != 0 {
		ev = append(ev, fmt.Sprintf("AC Power womp=%d (expected 0)", womp))
		needsPowerFix = true
	}

	if assertOut, aerr := o.Runner.Run(ctx, "pmset", "-g", "assertions"); aerr == nil || strings.TrimSpace(assertOut.Stdout) != "" {
		for _, f := range parsePMSetAssertions(assertOut.Stdout) {
			ev = append(ev, "assertion: "+f)
		}
	}

	if len(ev) == 0 {
		res.Status = types.StatusPass
		res.Summary = "AC Power baseline clean (powernap=0, womp=0) and no suspicious sleep assertions"
		return res
	}
	res.Status = types.StatusWarn
	res.Evidence = ev
	if needsPowerFix {
		res.Summary = "AC Power sleep settings deviate from baseline"
		res.Fixable = true
		res.FixID = "fix_power"
		res.FixPreview = "sudo pmset -c womp 0 powernap 0"
		res.FixHint = res.FixPreview
		return res
	}
	res.Summary = "active power/wake assertions detected"
	res.FixHint = "inspect owning process from pmset -g assertions"
	return res
}

func checkWritePIMDiag(o Options) CheckResult {
	res := CheckResult{
		ID:     "write_pim.diag",
		Domain: "write_pim",
		Name:   "DiagnosticReports Write Spikes (7d)",
	}
	entries, err := os.ReadDir(o.DiagDir)
	if err != nil {
		if os.IsNotExist(err) {
			res.Status = types.StatusPass
			res.Summary = "no DiagnosticReports directory present"
			return res
		}
		res.Status = types.StatusSkip
		res.Summary = fmt.Sprintf("unable to read %s", o.DiagDir)
		res.Evidence = []string{err.Error()}
		return res
	}
	cutoff := o.Now().Add(-7 * 24 * time.Hour)
	var hits []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".diag") {
			continue
		}
		matched := false
		for _, pfx := range diagPrefixes {
			if strings.HasPrefix(name, pfx) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		fi, err := e.Info()
		if err != nil || fi.ModTime().Before(cutoff) {
			continue
		}
		hits = append(hits, fmt.Sprintf("%s (%s)", name, fi.ModTime().Format("2006-01-02")))
	}
	sort.Strings(hits)
	if len(hits) == 0 {
		res.Status = types.StatusPass
		res.Summary = "no recent AddressBook/Spotlight/Knowledge .diag reports in last 7 days"
		return res
	}
	res.Status = types.StatusWarn
	res.Summary = fmt.Sprintf("%d recent PIM/Spotlight .diag report(s) found", len(hits))
	res.Evidence = hits
	res.FixHint = "inspect matching .diag reports for high disk write rates"
	return res
}

func checkWritePIMABCDI(o Options) CheckResult {
	res := CheckResult{
		ID:     "write_pim.abcdi",
		Domain: "write_pim",
		Name:   "AddressBook ABCDInfo (.abcdi) Leak",
	}
	sourcesDir := filepath.Join(o.HomeDir, "Library", "Application Support", "AddressBook", "Sources")
	if _, err := os.Stat(sourcesDir); err != nil {
		if os.IsNotExist(err) {
			res.Status = types.StatusPass
			res.Summary = "no AddressBook Sources directory present"
			return res
		}
		res.Status = types.StatusSkip
		res.Summary = "unable to inspect AddressBook Sources"
		res.Evidence = []string{err.Error()}
		return res
	}
	matches, _ := filepath.Glob(filepath.Join(sourcesDir, "*", "Metadata", "*.abcdi"))
	type srcStat struct {
		count     int
		newestMod time.Time
	}
	perSource := make(map[string]*srcStat)
	for _, m := range matches {
		rel, err := filepath.Rel(sourcesDir, m)
		if err != nil {
			continue
		}
		seg := strings.Split(rel, string(os.PathSeparator))[0]
		st := perSource[seg]
		if st == nil {
			st = &srcStat{}
			perSource[seg] = st
		}
		st.count++
		if fi, statErr := os.Stat(m); statErr == nil && fi.ModTime().After(st.newestMod) {
			st.newestMod = fi.ModTime()
		}
	}
	cutoff := o.Now().Add(-7 * 24 * time.Hour)
	var activeLeaks, frozenHistorical []string
	for src, st := range perSource {
		if st.count < 2 {
			continue
		}
		if st.newestMod.After(cutoff) {
			activeLeaks = append(activeLeaks, fmt.Sprintf("active source %s: %d .abcdi files (last modified %s)", src, st.count, st.newestMod.Format("2006-01-02")))
		} else {
			frozenHistorical = append(frozenHistorical, fmt.Sprintf("frozen/disabled source %s: %d .abcdi files (last modified %s)", src, st.count, st.newestMod.Format("2006-01-02")))
		}
	}
	sort.Strings(activeLeaks)
	sort.Strings(frozenHistorical)
	if len(activeLeaks) == 0 {
		res.Status = types.StatusPass
		if len(frozenHistorical) > 0 {
			res.Summary = fmt.Sprintf("no active AddressBook .abcdi leak (%d frozen historical source(s) untouched >7d)", len(frozenHistorical))
			res.Evidence = frozenHistorical
		} else {
			res.Summary = "no AddressBook .abcdi leak detected"
		}
		return res
	}
	res.Status = types.StatusWarn
	res.Summary = fmt.Sprintf("%d active AddressBook source(s) leaking .abcdi files in last 7d", len(activeLeaks))
	res.Evidence = append(activeLeaks, frozenHistorical...)
	res.FixHint = "macOS Sequoia ABCDInfo leak: converge to single primary iCloud source or inspect duplicate Metadata/*.abcdi files"
	return res
}

func checkWritePIMAccounts(ctx context.Context, o Options) CheckResult {
	res := CheckResult{
		ID:     "write_pim.accounts",
		Domain: "write_pim",
		Name:   "Accounts4.sqlite Legacy iCloud Domain",
	}
	dbPath := filepath.Join(o.HomeDir, "Library", "Accounts", "Accounts4.sqlite")
	f, err := os.Open(dbPath)
	if err != nil {
		if errors.Is(err, os.ErrPermission) || os.IsPermission(err) {
			res.Status = types.StatusSkip
			res.Summary = "Accounts4.sqlite requires Full Disk Access"
			res.Evidence = []string{"SKIP (requires Full Disk Access)"}
			res.FixHint = "grant terminal Full Disk Access in System Settings → Privacy & Security"
			return res
		}
		res.Status = types.StatusSkip
		res.Summary = "Accounts4.sqlite not accessible"
		res.Evidence = []string{err.Error()}
		return res
	}
	_ = f.Close()

	if _, err := o.Runner.LookPath("sqlite3"); err != nil {
		res.Status = types.StatusSkip
		res.Summary = "sqlite3 not available"
		return res
	}

	query := "SELECT COUNT(*) FROM (SELECT 1 FROM ZACCOUNTPROPERTY WHERE CAST(ZVALUE AS TEXT) LIKE '%icloud.com.cn%' UNION ALL SELECT 1 FROM ZACCOUNT WHERE ZUSERNAME LIKE '%icloud.com.cn%' OR ZACCOUNTDESCRIPTION LIKE '%icloud.com.cn%');"
	uri := fmt.Sprintf("file:%s?mode=ro", dbPath)
	out, err := o.Runner.Run(ctx, "sqlite3", "-readonly", uri, query)
	if err != nil {
		res.Status = types.StatusSkip
		res.Summary = "read-only sqlite3 query failed"
		res.Evidence = []string{strings.TrimSpace(out.Stderr + " " + err.Error())}
		return res
	}
	count, _ := strconv.Atoi(strings.TrimSpace(out.Stdout))
	if count > 0 {
		res.Status = types.StatusWarn
		res.Summary = fmt.Sprintf("found %d legacy icloud.com.cn reference(s) in Accounts4.sqlite (read-only; never auto-fixed)", count)
		res.Evidence = []string{fmt.Sprintf("matching rows: %d", count)}
		res.FixHint = "NEVER edit Accounts4.sqlite directly; sign out/in affected account via System Settings if needed"
		return res
	}
	res.Status = types.StatusPass
	res.Summary = "no icloud.com.cn references found in Accounts4.sqlite"
	return res
}

func isNonEmptyDefaultsDict(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	s = strings.TrimPrefix(s, "{")
	s = strings.TrimSuffix(s, "}")
	return strings.TrimSpace(s) != ""
}

func checkMiscBadge(ctx context.Context, o Options) CheckResult {
	res := CheckResult{
		ID:     "misc.badge",
		Domain: "misc",
		Name:   "System Settings Red Badge",
	}
	attOut, attErr := o.Runner.Run(ctx, "defaults", "read", "com.apple.systempreferences.plist", "AttentionPrefBundleIDs")
	tpOut, tpErr := o.Runner.Run(ctx, "defaults", "read", "com.apple.systempreferences.plist", "ThirdPartyCount")

	var ev []string
	attDirty := attErr == nil && isNonEmptyDefaultsDict(attOut.Stdout)
	if attDirty {
		ev = append(ev, "AttentionPrefBundleIDs non-empty: "+strings.Join(strings.Fields(attOut.Stdout), " "))
	}
	tpCount := 0
	if tpErr == nil {
		tpCount, _ = strconv.Atoi(strings.TrimSpace(tpOut.Stdout))
	}
	if tpCount > 0 {
		ev = append(ev, fmt.Sprintf("ThirdPartyCount=%d", tpCount))
	}

	if !attDirty && tpCount == 0 {
		res.Status = types.StatusPass
		res.Summary = "no stuck System Settings red badge"
		return res
	}

	res.Status = types.StatusWarn
	res.Summary = "System Settings FollowUp red badge active"
	res.Evidence = ev
	res.Fixable = true
	res.FixID = "fix_clearbadge"
	res.FixPreview = "defaults write com.apple.systempreferences.plist AttentionPrefBundleIDs -dict && defaults write com.apple.systempreferences.plist ThirdPartyCount -int 0 && killall Dock"
	res.FixHint = res.FixPreview
	return res
}

func checkMiscADB(ctx context.Context, o Options) CheckResult {
	res := CheckResult{
		ID:     "misc.adb",
		Domain: "misc",
		Name:   "ADB Server Health",
	}
	pgRes, pgErr := o.Runner.Run(ctx, "pgrep", "-x", "adb")
	if pgErr != nil {
		if pgRes.ExitCode == 1 {
			res.Status = types.StatusPass
			res.Summary = "adb server not running"
			return res
		}
		res.Status = types.StatusSkip
		res.Summary = "unable to check adb process"
		res.Evidence = []string{pgErr.Error()}
		return res
	}

	tctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	adbRes, adbErr := o.Runner.Run(tctx, "adb", "devices")
	combined := adbRes.Stdout + "\n" + adbRes.Stderr
	bad := adbErr != nil ||
		errors.Is(tctx.Err(), context.DeadlineExceeded) ||
		strings.Contains(combined, "No route to host") ||
		strings.Contains(combined, "Operation not permitted") ||
		strings.Contains(combined, "cannot connect to daemon")
	if bad {
		res.Status = types.StatusWarn
		res.Summary = "adb server is running but unhealthy or unreachable"
		msg := strings.TrimSpace(combined)
		if adbErr != nil {
			msg = strings.TrimSpace(adbErr.Error() + " " + msg)
		}
		if msg != "" {
			res.Evidence = []string{msg}
		}
		res.Fixable = true
		res.FixID = "fix_adb"
		res.FixPreview = "adb kill-server"
		res.FixHint = "adb kill-server"
		return res
	}
	res.Status = types.StatusPass
	res.Summary = "adb server running and responsive"
	return res
}

func contains(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}
