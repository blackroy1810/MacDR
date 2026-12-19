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
	"macdr/internal/safety"
	"macdr/internal/space"
	"macdr/internal/types"
	"macdr/internal/uninstall"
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

func modeBadge(mode safety.DeleteMode, purge, sudo, isBrew bool) string {
	var tags []string
	if isBrew {
		tags = append(tags, "BREW")
	} else if purge || mode == safety.ModeDirect {
		tags = append(tags, "DIRECT")
	} else {
		tags = append(tags, "TRASH")
	}
	if sudo {
		tags = append(tags, "SUDO")
	}
	raw := "[" + strings.Join(tags, "][") + "]"
	switch {
	case isBrew:
		return headerStyle.Render(raw)
	case purge || mode == safety.ModeDirect:
		return warnBadge.Render(raw)
	default:
		return passBadge.Render(raw)
	}
}

// RenderUninstallPlan writes a clear summary of a 5-signal app uninstallation plan.
func RenderUninstallPlan(w io.Writer, plan uninstall.Plan, purge bool) {
	title := fmt.Sprintf("macdr uninstall — %s", plan.App.Name)
	if purge {
		title += " (PURGE: direct delete)"
	} else {
		title += " (Trash-first)"
	}
	fmt.Fprintf(w, "%s\n", headerStyle.Render(title))

	section(w, "Application Identity")
	fmt.Fprintf(w, "  Path:      %s\n", plan.App.Path)
	if plan.App.BundleID != "" {
		fmt.Fprintf(w, "  BundleID:  %s\n", plan.App.BundleID)
	}
	if plan.App.Version != "" {
		fmt.Fprintf(w, "  Version:   %s\n", plan.App.Version)
	}
	if plan.TeamID != "" {
		sib := "none"
		if len(plan.TeamSiblings) > 0 {
			sib = strings.Join(plan.TeamSiblings, ", ")
		}
		fmt.Fprintf(w, "  TeamID:    %s (siblings: %s)\n", plan.TeamID, sib)
	}
	if plan.BrewCaskToken != "" {
		fmt.Fprintf(w, "  Brew Cask: %s\n", plan.BrewCaskToken)
	}
	if plan.RunningProcess {
		fmt.Fprintf(w, "  %s Process appears to be running (will attempt graceful quit before removal)\n", warnBadge.Render("[WARN]"))
	}

	section(w, "Discovered Artifacts")
	if len(plan.Artifacts) == 0 {
		fmt.Fprintf(w, "  %s\n", dimStyle.Render("No artifacts discovered."))
	}
	for _, a := range plan.Artifacts {
		isBrew := a.Kind == "app" && plan.BrewCaskToken != ""
		fmt.Fprintf(w, "  %-18s %10s  %s\n", modeBadge(a.Mode, purge, a.RequiresSudo, isBrew), types.FormatBytesDecimal(a.Bytes), a.Path)
		if a.Reason != "" {
			fmt.Fprintf(w, "                                %s\n", dimStyle.Render(a.Kind+" — "+a.Reason))
		}
	}

	if len(plan.Protected) > 0 {
		section(w, "Protected Items (Locked & Never Deleted)")
		for _, p := range plan.Protected {
			fmt.Fprintf(w, "  %s %s\n", failBadge.Render("[PROTECTED]"), p.Path)
			fmt.Fprintf(w, "              %s\n", dimStyle.Render(p.GuardSource+": "+p.Reason))
		}
	}

	if len(plan.PkgReceipts) > 0 {
		section(w, "Installer Receipts (pkgutil)")
		for _, id := range plan.PkgReceipts {
			fmt.Fprintf(w, "  · %s\n", id)
		}
	}

	fmt.Fprintf(w, "\n  %s: %s\n", headerStyle.Render("Total reclaimable"), types.FormatBytesDecimal(plan.TotalBytes))
}

// RenderUninstallExec writes the execution or dry-run outcome of an uninstall plan.
func RenderUninstallExec(w io.Writer, rep uninstall.ExecReport) {
	title := fmt.Sprintf("macdr uninstall result — %s", rep.App.Name)
	if rep.DryRun {
		title += " (DRY-RUN)"
	}
	fmt.Fprintf(w, "%s\n", headerStyle.Render(title))

	if rep.BrewAction != "" {
		section(w, "Homebrew Cask")
		fmt.Fprintf(w, "  %s\n", rep.BrewAction)
	}
	if len(rep.BootoutActions) > 0 {
		section(w, "LaunchAgents Bootout")
		for _, b := range rep.BootoutActions {
			fmt.Fprintf(w, "  · %s\n", b)
		}
	}
	if len(rep.Mutations) > 0 {
		section(w, "File Mutations")
		for _, m := range rep.Mutations {
			fmt.Fprintf(w, "  [%-7s] %10s  %s\n", strings.ToUpper(string(m.Status)), types.FormatBytesDecimal(m.Bytes), m.Path)
			if m.Message != "" {
				fmt.Fprintf(w, "            %s\n", dimStyle.Render(m.Message))
			}
		}
	}
	if len(rep.Protected) > 0 {
		section(w, "Protected Items Preserved")
		for _, p := range rep.Protected {
			fmt.Fprintf(w, "  %s %s (%s)\n", failBadge.Render("[PROTECTED]"), p.Path, p.GuardSource)
		}
	}
	if len(rep.PkgForgetActions) > 0 {
		section(w, "Installer Receipts")
		for _, p := range rep.PkgForgetActions {
			fmt.Fprintf(w, "  · %s\n", p)
		}
	}
	if len(rep.Warnings) > 0 {
		section(w, "Warnings")
		for _, warn := range rep.Warnings {
			fmt.Fprintf(w, "  %s %s\n", warnBadge.Render("[WARN]"), warn)
		}
	}

	label := "Total reclaimed"
	if rep.DryRun {
		label = "Total reclaimable (dry-run)"
	}
	fmt.Fprintf(w, "\n  %s: %s\n", headerStyle.Render(label), types.FormatBytesDecimal(rep.TotalReclaimedBytes))
}

// RenderOrphans writes a summary of scanned and optionally cleaned orphaned app residuals.
func RenderOrphans(w io.Writer, rep uninstall.OrphanReport, dryRun bool) {
	title := "macdr uninstall --orphans"
	if dryRun {
		title += " (DRY-RUN)"
	}
	fmt.Fprintf(w, "%s\n", headerStyle.Render(title))
	fmt.Fprintf(w, "  Scanned apps: %d | Orphans found: %d | Total: %s\n",
		rep.ScannedApps, len(rep.Orphans), types.FormatBytesDecimal(rep.TotalBytes))

	if len(rep.Orphans) > 0 {
		section(w, "Orphaned Residuals")
		for _, o := range rep.Orphans {
			fmt.Fprintf(w, "  %-8s %-14s %10s  %s\n", o.Domain, modeBadge(o.Mode, false, o.RequiresSudo, false), types.FormatBytesDecimal(o.Bytes), o.Path)
		}
	}

	if len(rep.Mutations) > 0 {
		section(w, "Cleanup Outcomes")
		for _, m := range rep.Mutations {
			fmt.Fprintf(w, "  [%-7s] %10s  %s\n", strings.ToUpper(string(m.Status)), types.FormatBytesDecimal(m.Bytes), m.Path)
			if m.Message != "" {
				fmt.Fprintf(w, "            %s\n", dimStyle.Render(m.Message))
			}
		}
		label := "Total reclaimed"
		if dryRun {
			label = "Total reclaimable (dry-run)"
		}
		fmt.Fprintf(w, "\n  %s: %s\n", headerStyle.Render(label), types.FormatBytesDecimal(rep.TotalReclaimedBytes))
	}
}
