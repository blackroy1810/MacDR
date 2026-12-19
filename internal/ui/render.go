package ui

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"macdr/internal/clean"
	"macdr/internal/config"
	"macdr/internal/doctor"
	"macdr/internal/space"
	"macdr/internal/types"
)

var (
	headerStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("39"))
	dimStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	passBadge   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("42"))
	warnBadge   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("214"))
	failBadge   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("196"))
	skipBadge   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("245"))
)

// WriteJSON emits strictly valid indented JSON with zero ANSI escape sequences.
func WriteJSON(w io.Writer, env types.Envelope) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(env)
}

func badge(status types.Status) string {
	switch status {
	case types.StatusPass:
		return passBadge.Render("[PASS]")
	case types.StatusWarn:
		return warnBadge.Render("[WARN]")
	case types.StatusFail:
		return failBadge.Render("[FAIL]")
	default:
		return skipBadge.Render("[SKIP]")
	}
}

func section(w io.Writer, title string) {
	fmt.Fprintf(w, "\n%s\n", headerStyle.Render("── "+title+" ──"))
}

// RenderSpace writes a readable terminal summary of a disk space analysis report.
func RenderSpace(w io.Writer, r space.Report) {
	fmt.Fprintf(w, "%s\n", headerStyle.Render("macdr space — APFS Storage & SSD Health"))

	section(w, "APFS Volume")
	fmt.Fprintf(w, "  Mount:         %s\n", r.APFS.MountPoint)
	fmt.Fprintf(w, "  Total:         %s\n", types.FormatBytesDecimal(r.APFS.TotalBytes))
	fmt.Fprintf(w, "  Used (sys):    %s\n", types.FormatBytesDecimal(r.APFS.SystemUsedBytes))
	fmt.Fprintf(w, "  Avail (sys):   %s\n", types.FormatBytesDecimal(r.APFS.SystemAvailableBytes))
	fmt.Fprintf(w, "  Free (df):     %s\n", types.FormatBytesDecimal(r.APFS.DFPhysicalFreeBytes))
	fmt.Fprintf(w, "  Purgeable:     %s\n", types.FormatBytesDecimal(r.APFS.PurgeableBytes))

	section(w, "Swap & Mounted Volumes")
	enc := "no"
	if r.Swap.Encrypted {
		enc = "yes"
	}
	fmt.Fprintf(w, "  Swap:          total %s | used %s | free %s (encrypted: %s)\n",
		types.FormatBytesDecimal(r.Swap.TotalBytes),
		types.FormatBytesDecimal(r.Swap.UsedBytes),
		types.FormatBytesDecimal(r.Swap.FreeBytes),
		enc)
	for _, v := range r.Volumes {
		fmt.Fprintf(w, "  %-26s %10s total | %10s used | %10s avail (%s)\n",
			v.MountPoint,
			types.FormatBytesDecimal(v.TotalBytes),
			types.FormatBytesDecimal(v.UsedBytes),
			types.FormatBytesDecimal(v.AvailBytes),
			v.Capacity)
	}

	section(w, "SSD SMART Health")
	if !r.SMART.Available {
		fmt.Fprintf(w, "  %s %s\n", skipBadge.Render("[SKIP]"), r.SMART.ErrorMessage)
	} else {
		st := types.StatusPass
		if !r.SMART.Passed || r.SMART.MediaErrors > 0 {
			st = types.StatusFail
		}
		fmt.Fprintf(w, "  %s %s (%s) — %s\n", badge(st), r.SMART.ModelName, r.SMART.Device, r.SMART.OverallHealth)
		fmt.Fprintf(w, "  Wear: %d%% used | Spare: %d%% | Temp: %d°C | Power-On: %d h | Media Errors: %d\n",
			r.SMART.PercentageUsed, r.SMART.AvailableSparePct, r.SMART.TemperatureC, r.SMART.PowerOnHours, r.SMART.MediaErrors)
		fmt.Fprintf(w, "  Written: %s | Read: %s\n",
			types.FormatBytesDecimal(r.SMART.WrittenBytes), types.FormatBytesDecimal(r.SMART.ReadBytes))
	}

	section(w, "Local APFS Snapshots")
	snapStatus := types.StatusPass
	if r.SnapshotWarning {
		snapStatus = types.StatusWarn
	}
	fmt.Fprintf(w, "  %s %d local Time Machine snapshot(s)\n", badge(snapStatus), r.Snapshots.Count)
	if r.Snapshots.Count > 0 {
		fmt.Fprintf(w, "  Oldest: %s\n  Newest: %s\n", r.Snapshots.Oldest, r.Snapshots.Newest)
	}
	if r.SnapshotThinHint != "" {
		fmt.Fprintf(w, "  Hint:   %s\n", dimStyle.Render(r.SnapshotThinHint))
	}

	if len(r.Watchlist) > 0 {
		section(w, "Watchlist Paths")
		for _, e := range r.Watchlist {
			if !e.Exists {
				fmt.Fprintf(w, "  %10s  %s %s\n", "-", e.Path, dimStyle.Render("(absent)"))
				continue
			}
			fmt.Fprintf(w, "  %10s  %s\n", e.Human, e.Path)
		}
	}

	if len(r.OversizedLogs) > 0 {
		section(w, "Oversized Gemini Task Logs")
		for _, e := range r.OversizedLogs {
			fmt.Fprintf(w, "  %10s  %s\n", e.Human, e.Path)
		}
	}

	if len(r.TopDirs) > 0 {
		section(w, "Top Directories")
		for i, e := range r.TopDirs {
			fmt.Fprintf(w, "  %2d. %10s  %s\n", i+1, e.Human, e.Path)
		}
	}
}

// RenderDoctor writes a readable terminal summary of the 6-domain baseline report.
func RenderDoctor(w io.Writer, r doctor.Report) {
	fmt.Fprintf(w, "%s\n", headerStyle.Render("macdr doctor — Workstation Baseline Audit"))
	fmt.Fprintf(w, "  Summary: %s %d  %s %d  %s %d  %s %d\n",
		passBadge.Render("PASS"), r.Counts[types.StatusPass],
		warnBadge.Render("WARN"), r.Counts[types.StatusWarn],
		failBadge.Render("FAIL"), r.Counts[types.StatusFail],
		skipBadge.Render("SKIP"), r.Counts[types.StatusSkip])

	currentDomain := ""
	for _, c := range r.Checks {
		if c.Domain != currentDomain {
			currentDomain = c.Domain
			section(w, strings.ToUpper(currentDomain))
		}
		fmt.Fprintf(w, "  %s %s — %s\n", badge(c.Status), c.Name, c.Summary)
		for _, ev := range c.Evidence {
			fmt.Fprintf(w, "         %s %s\n", dimStyle.Render("·"), ev)
		}
		if c.Status != types.StatusPass && c.FixHint != "" {
			tag := "Hint"
			if c.Fixable {
				tag = "Fix (" + c.FixID + ")"
			}
			fmt.Fprintf(w, "         %s %s\n", dimStyle.Render(tag+":"), c.FixHint)
		}
	}

	if len(r.FixResults) > 0 {
		section(w, "Fix Results")
		for _, fr := range r.FixResults {
			fmt.Fprintf(w, "  [%s] %s (%s): %s\n", strings.ToUpper(fr.Status), fr.FixID, fr.CheckID, fr.Message)
			if fr.Preview != "" {
				fmt.Fprintf(w, "         %s %s\n", dimStyle.Render("cmd:"), fr.Preview)
			}
		}
	}
}

// RenderClean writes a readable terminal summary of a cleanup report.
func RenderClean(w io.Writer, r clean.Report, dryRun bool) {
	title := "macdr clean — Tiered Workstation Cleanup"
	if dryRun {
		title += " (DRY-RUN)"
	}
	fmt.Fprintf(w, "%s\n", headerStyle.Render(title))

	if r.BeforeAPFS != nil {
		section(w, "APFS Free Space")
		fmt.Fprintf(w, "  Before (df free): %s | Avail (sys): %s\n",
			types.FormatBytesDecimal(r.BeforeAPFS.DFPhysicalFreeBytes),
			types.FormatBytesDecimal(r.BeforeAPFS.SystemAvailableBytes))
		if r.AfterAPFS != nil {
			fmt.Fprintf(w, "  After  (df free): %s | Avail (sys): %s\n",
				types.FormatBytesDecimal(r.AfterAPFS.DFPhysicalFreeBytes),
				types.FormatBytesDecimal(r.AfterAPFS.SystemAvailableBytes))
		}
	}

	if len(r.PackageManagers) > 0 {
		section(w, "Tier 1: Package Managers")
		for _, pm := range r.PackageManagers {
			fmt.Fprintf(w, "  [%-7s] %-6s  %s\n", strings.ToUpper(pm.Status), pm.Tool, pm.Command)
			if pm.Message != "" {
				fmt.Fprintf(w, "            %s\n", dimStyle.Render(pm.Message))
			}
		}
	}

	if len(r.Mutations) > 0 {
		section(w, "Tier 2: AI & Desktop Caches")
		for _, m := range r.Mutations {
			fmt.Fprintf(w, "  [%-7s] %10s  %s (%s)\n",
				strings.ToUpper(string(m.Status)),
				types.FormatBytesDecimal(m.Bytes),
				m.Path,
				m.Category)
			if m.Message != "" {
				fmt.Fprintf(w, "            %s\n", dimStyle.Render(m.Message))
			}
		}
	}

	if len(r.ProjectArtifacts) > 0 {
		section(w, "Tier 3: Stale Project Artifacts")
		for _, pa := range r.ProjectArtifacts {
			status := "PENDING"
			if pa.Result != nil {
				status = strings.ToUpper(string(pa.Result.Status))
			}
			fmt.Fprintf(w, "  [%-7s] %10s  %s (inactive %dd)\n",
				status,
				types.FormatBytesDecimal(pa.Bytes),
				pa.ArtifactPath,
				pa.InactiveDays)
		}
	}

	label := "Total reclaimed"
	if dryRun {
		label = "Total reclaimable (dry-run)"
	}
	fmt.Fprintf(w, "\n  %s: %s\n", headerStyle.Render(label), types.FormatBytesDecimal(r.TotalReclaimedBytes))

	if len(r.Advisories) > 0 {
		section(w, "Read-Only Advisories (Never Auto-Deleted)")
		for _, a := range r.Advisories {
			fmt.Fprintf(w, "  %10s  %s — %s\n", types.FormatBytesDecimal(a.Bytes), a.Name, a.Path)
			fmt.Fprintf(w, "              %s\n", dimStyle.Render(a.Hint))
		}
	}

	if len(r.SmartAlerts) > 0 {
		section(w, "Smart Alerts")
		for _, a := range r.SmartAlerts {
			fmt.Fprintf(w, "  %s %s — %s\n", badge(a.Level), a.Title, a.Message)
			if a.Hint != "" {
				fmt.Fprintf(w, "         %s %s\n", dimStyle.Render("Hint:"), a.Hint)
			}
		}
	}
}

// RenderConfig prints active configuration location and key baseline fields.
func RenderConfig(w io.Writer, cfg config.Config, path string) {
	fmt.Fprintf(w, "%s\n", headerStyle.Render("macdr config"))
	fmt.Fprintf(w, "  Path:                    %s\n", path)
	fmt.Fprintf(w, "  Stale project days:      %d\n", cfg.StaleProjectDays)
	fmt.Fprintf(w, "  Snapshot warn threshold: %d\n", cfg.SnapshotWarnThreshold)
	fmt.Fprintf(w, "  Oversized log MB:        %d\n", cfg.OversizedLogMB)
	fmt.Fprintf(w, "  Project roots:           %s\n", strings.Join(cfg.ProjectRoots, ", "))
	fmt.Fprintf(w, "  Telemetry blocked hosts: %s\n", strings.Join(cfg.TelemetryBlockedHosts, ", "))
	fmt.Fprintf(w, "  Telemetry allow hosts:   %s\n", strings.Join(cfg.TelemetryMustAllowHosts, ", "))
	fmt.Fprintf(w, "  TM required exclusions:  %d entries\n", len(cfg.TimeMachineRequiredExclusions))
	fmt.Fprintf(w, "  Spotlight exclusions:    %d entries\n", len(cfg.SpotlightRecommended))
	fmt.Fprintf(w, "  Watchlist paths:         %d entries\n", len(cfg.WatchlistPaths))
	fmt.Fprintf(w, "  Shared guards:           %d entries\n", len(cfg.SharedGuards))
}
