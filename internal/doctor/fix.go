package doctor

import (
	"context"
	"fmt"
	"strings"

	"macdr/internal/types"
)

// ApplyFixes previews (when dryRun=true) or applies confirmed remediations for fixable WARN/FAIL checks.
// It strictly executes zero mutating commands when dryRun is true.
func ApplyFixes(ctx context.Context, opts Options, report *Report, dryRun bool, confirmFn func(CheckResult) bool) []FixResult {
	o := opts.withDefaults()
	var results []FixResult

	for _, c := range report.Checks {
		if !c.Fixable || c.FixID == "" {
			continue
		}
		if c.Status != types.StatusWarn && c.Status != types.StatusFail {
			continue
		}

		if dryRun {
			results = append(results, FixResult{
				FixID:   c.FixID,
				CheckID: c.ID,
				Status:  "dry_run",
				Preview: c.FixPreview,
				Message: "dry-run: no command executed",
			})
			continue
		}

		if confirmFn != nil && !confirmFn(c) {
			results = append(results, FixResult{
				FixID:   c.FixID,
				CheckID: c.ID,
				Status:  "skipped",
				Preview: c.FixPreview,
				Message: "skipped by user",
			})
			continue
		}

		results = append(results, executeFix(ctx, o, c))
	}

	report.FixResults = results
	return results
}

// FixNeedsSudo reports whether applying fixID requires administrator (sudo) privileges.
func FixNeedsSudo(fixID string) bool {
	switch fixID {
	case "fix_telemetry", "fix_tm_exclusions", "fix_tm_snapshots", "fix_power":
		return true
	default:
		return false
	}
}

func executeFix(ctx context.Context, o Options, c CheckResult) FixResult {
	fr := FixResult{
		FixID:   c.FixID,
		CheckID: c.ID,
		Preview: c.FixPreview,
	}

	switch c.FixID {
	case "fix_telemetry":
		missingHosts, _, _, err := telemetryMissingHosts(ctx, o)
		if err != nil {
			fr.Status = "error"
			fr.Message = err.Error()
			return fr
		}
		if len(missingHosts) > 0 {
			var lines []string
			for _, h := range missingHosts {
				lines = append(lines, fmt.Sprintf("0.0.0.0 %s", h), fmt.Sprintf(":: %s", h))
			}
			script := fmt.Sprintf("printf '%%s\\n' %s | tee -a %s >/dev/null",
				joinShellQuoted(lines), shellQuote(o.HostsPath))
			if res, err := o.Runner.Run(ctx, "sudo", "-n", "sh", "-c", script); err != nil {
				fr.Status = "error"
				fr.Message = formatCmdErr(res.Stderr, err)
				return fr
			}
		}
		if res, err := o.Runner.Run(ctx, "sudo", "-n", "dscacheutil", "-flushcache"); err != nil {
			fr.Status = "error"
			fr.Message = formatCmdErr(res.Stderr, err)
			return fr
		}
		if res, err := o.Runner.Run(ctx, "sudo", "-n", "killall", "-HUP", "mDNSResponder"); err != nil {
			fr.Status = "error"
			fr.Message = formatCmdErr(res.Stderr, err)
			return fr
		}
		fr.Status = "applied"
		fr.Message = "updated telemetry hosts and flushed DNS cache"
		return fr

	case "fix_tm_exclusions":
		_, missing, err := collectTMStatus(ctx, o)
		if err != nil {
			fr.Status = "error"
			fr.Message = err.Error()
			return fr
		}
		if len(missing) == 0 {
			fr.Status = "skipped"
			fr.Message = "no missing exclusions remain"
			return fr
		}
		for _, m := range missing {
			if res, err := o.Runner.Run(ctx, "sudo", "-n", "tmutil", "addexclusion", "-p", m); err != nil {
				fr.Status = "error"
				fr.Message = formatCmdErr(res.Stderr, err)
				return fr
			}
		}
		fr.Status = "applied"
		fr.Message = fmt.Sprintf("added %d Time Machine exclusion(s)", len(missing))
		return fr

	case "fix_tm_snapshots":
		if res, err := o.Runner.Run(ctx, "sudo", "-n", "tmutil", "thinlocalsnapshots", "/System/Volumes/Data", "50000000000", "4"); err != nil {
			fr.Status = "error"
			fr.Message = formatCmdErr(res.Stderr, err)
			return fr
		}
		fr.Status = "applied"
		fr.Message = "thinned local APFS snapshots"
		return fr

	case "fix_power":
		if res, err := o.Runner.Run(ctx, "sudo", "-n", "pmset", "-c", "womp", "0", "powernap", "0"); err != nil {
			fr.Status = "error"
			fr.Message = formatCmdErr(res.Stderr, err)
			return fr
		}
		fr.Status = "applied"
		fr.Message = "set AC Power womp=0 powernap=0"
		return fr

	case "fix_clearbadge":
		cmds := [][]string{
			{"defaults", "write", "com.apple.systempreferences.plist", "AttentionPrefBundleIDs", "-dict"},
			{"defaults", "write", "com.apple.systempreferences.plist", "ThirdPartyCount", "-int", "0"},
			{"killall", "Dock"},
		}
		for _, argv := range cmds {
			if res, err := o.Runner.Run(ctx, argv[0], argv[1:]...); err != nil {
				fr.Status = "error"
				fr.Message = formatCmdErr(res.Stderr, err)
				return fr
			}
		}
		fr.Status = "applied"
		fr.Message = "cleared System Settings red badge and restarted Dock"
		return fr

	case "fix_adb":
		if res, err := o.Runner.Run(ctx, "adb", "kill-server"); err != nil {
			fr.Status = "error"
			fr.Message = formatCmdErr(res.Stderr, err)
			return fr
		}
		fr.Status = "applied"
		fr.Message = "stopped adb server"
		return fr

	default:
		fr.Status = "error"
		fr.Message = fmt.Sprintf("unknown fix ID: %s", c.FixID)
		return fr
	}
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func joinShellQuoted(items []string) string {
	quoted := make([]string, len(items))
	for i, s := range items {
		quoted[i] = shellQuote(s)
	}
	return strings.Join(quoted, " ")
}

func formatCmdErr(stderr string, err error) string {
	s := strings.TrimSpace(stderr)
	if s != "" {
		return fmt.Sprintf("%v: %s", err, s)
	}
	return err.Error()
}
