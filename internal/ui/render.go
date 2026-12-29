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

func padRightWidth(s string, width int) string {
	w := lipgloss.Width(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

func badge(status types.Status) string {
	switch status {
	case types.StatusPass:
		return passBadge.Render("[通过]")
	case types.StatusWarn:
		return warnBadge.Render("[警告]")
	case types.StatusFail:
		return failBadge.Render("[失败]")
	default:
		return skipBadge.Render("[跳过]")
	}
}

func actionStatusBadge(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "dry_run":
		return padRightWidth("[预览]", 12)
	case "deleted":
		return padRightWidth("[已删除]", 12)
	case "trashed":
		return padRightWidth("[已移废纸篓]", 12)
	case "skipped":
		return padRightWidth("[已跳过]", 12)
	case "error":
		return padRightWidth("[错误]", 12)
	case "pending":
		return padRightWidth("[待处理]", 12)
	case "applied":
		return padRightWidth("[已修复]", 12)
	case "ok":
		return padRightWidth("[完成]", 12)
	default:
		return padRightWidth("["+strings.ToUpper(status)+"]", 12)
	}
}

func domainTitle(domain string) string {
	switch strings.ToLower(strings.TrimSpace(domain)) {
	case "telemetry":
		return "遥测与隐私"
	case "timemachine":
		return "Time Machine 备份"
	case "spotlight":
		return "Spotlight 索引"
	case "power":
		return "电源管理"
	case "write_pim":
		return "写入保护与 PIM"
	case "misc":
		return "系统杂项"
	default:
		return strings.ToUpper(domain)
	}
}

func domainLabel(domain string) string {
	switch strings.ToLower(strings.TrimSpace(domain)) {
	case "user":
		return "用户"
	case "system":
		return "系统"
	default:
		return domain
	}
}

func section(w io.Writer, title string) {
	fmt.Fprintf(w, "\n%s\n", headerStyle.Render("── "+title+" ──"))
}

// RenderSpace writes a readable terminal summary of a disk space analysis report.
func RenderSpace(w io.Writer, r space.Report) {
	fmt.Fprintf(w, "%s\n", headerStyle.Render("macdr space — APFS 存储与 SSD 健康"))

	section(w, "APFS 卷容量")
	fmt.Fprintf(w, "  %s%s\n", padRightWidth("挂载点:", 16), r.APFS.MountPoint)
	fmt.Fprintf(w, "  %s%s\n", padRightWidth("总容量:", 16), types.FormatBytesDecimal(r.APFS.TotalBytes))
	fmt.Fprintf(w, "  %s%s\n", padRightWidth("已用 (系统):", 16), types.FormatBytesDecimal(r.APFS.SystemUsedBytes))
	fmt.Fprintf(w, "  %s%s\n", padRightWidth("可用 (系统):", 16), types.FormatBytesDecimal(r.APFS.SystemAvailableBytes))
	fmt.Fprintf(w, "  %s%s\n", padRightWidth("空闲 (df):", 16), types.FormatBytesDecimal(r.APFS.DFPhysicalFreeBytes))
	fmt.Fprintf(w, "  %s%s\n", padRightWidth("可清除空间:", 16), types.FormatBytesDecimal(r.APFS.PurgeableBytes))

	section(w, "交换分区与挂载卷")
	enc := "否"
	if r.Swap.Encrypted {
		enc = "是"
	}
	fmt.Fprintf(w, "  %s总计 %s | 已用 %s | 空闲 %s（加密: %s）\n",
		padRightWidth("交换分区:", 16),
		types.FormatBytesDecimal(r.Swap.TotalBytes),
		types.FormatBytesDecimal(r.Swap.UsedBytes),
		types.FormatBytesDecimal(r.Swap.FreeBytes),
		enc)
	for _, v := range r.Volumes {
		fmt.Fprintf(w, "  %-26s 总计 %10s | 已用 %10s | 可用 %10s (%s)\n",
			v.MountPoint,
			types.FormatBytesDecimal(v.TotalBytes),
			types.FormatBytesDecimal(v.UsedBytes),
			types.FormatBytesDecimal(v.AvailBytes),
			v.Capacity)
	}

	section(w, "SSD SMART 健康")
	if !r.SMART.Available {
		fmt.Fprintf(w, "  %s %s\n", skipBadge.Render("[跳过]"), r.SMART.ErrorMessage)
	} else {
		st := types.StatusPass
		if !r.SMART.Passed || r.SMART.MediaErrors > 0 {
			st = types.StatusFail
		}
		fmt.Fprintf(w, "  %s %s (%s) — %s\n", badge(st), r.SMART.ModelName, r.SMART.Device, r.SMART.OverallHealth)
		fmt.Fprintf(w, "  损耗: %d%% | 备用块: %d%% | 温度: %d°C | 通电: %d 小时 | 介质错误: %d\n",
			r.SMART.PercentageUsed, r.SMART.AvailableSparePct, r.SMART.TemperatureC, r.SMART.PowerOnHours, r.SMART.MediaErrors)
		fmt.Fprintf(w, "  累计写入: %s | 累计读取: %s\n",
			types.FormatBytesDecimal(r.SMART.WrittenBytes), types.FormatBytesDecimal(r.SMART.ReadBytes))
	}

	section(w, "本地 APFS 快照")
	snapStatus := types.StatusPass
	if r.SnapshotWarning {
		snapStatus = types.StatusWarn
	}
	fmt.Fprintf(w, "  %s %d 个本地 Time Machine 快照\n", badge(snapStatus), r.Snapshots.Count)
	if r.Snapshots.Count > 0 {
		fmt.Fprintf(w, "  最早: %s\n  最新: %s\n", r.Snapshots.Oldest, r.Snapshots.Newest)
	}
	if r.SnapshotThinHint != "" {
		fmt.Fprintf(w, "  提示: %s\n", dimStyle.Render(r.SnapshotThinHint))
	}

	if len(r.Watchlist) > 0 {
		section(w, "关注路径")
		for _, e := range r.Watchlist {
			if !e.Exists {
				fmt.Fprintf(w, "  %10s  %s %s\n", "-", e.Path, dimStyle.Render("(不存在)"))
				continue
			}
			fmt.Fprintf(w, "  %10s  %s\n", e.Human, e.Path)
		}
	}

	if len(r.OversizedLogs) > 0 {
		section(w, "超大 Gemini 任务日志")
		for _, e := range r.OversizedLogs {
			fmt.Fprintf(w, "  %10s  %s\n", e.Human, e.Path)
		}
	}

	if len(r.TopDirs) > 0 {
		section(w, "大目录排行")
		for i, e := range r.TopDirs {
			fmt.Fprintf(w, "  %2d. %10s  %s\n", i+1, e.Human, e.Path)
		}
	}
}

// RenderDoctor writes a readable terminal summary of the 6-domain baseline report.
func RenderDoctor(w io.Writer, r doctor.Report) {
	fmt.Fprintf(w, "%s\n", headerStyle.Render("macdr doctor — 工作站基线体检"))
	fmt.Fprintf(w, "  汇总: %s %d  %s %d  %s %d  %s %d\n",
		passBadge.Render("通过"), r.Counts[types.StatusPass],
		warnBadge.Render("警告"), r.Counts[types.StatusWarn],
		failBadge.Render("失败"), r.Counts[types.StatusFail],
		skipBadge.Render("跳过"), r.Counts[types.StatusSkip])

	currentDomain := ""
	for _, c := range r.Checks {
		if c.Domain != currentDomain {
			currentDomain = c.Domain
			section(w, domainTitle(currentDomain))
		}
		fmt.Fprintf(w, "  %s %s — %s\n", badge(c.Status), c.Name, c.Summary)
		for _, ev := range c.Evidence {
			fmt.Fprintf(w, "         %s %s\n", dimStyle.Render("·"), ev)
		}
		if c.Status != types.StatusPass && c.FixHint != "" {
			tag := "提示"
			if c.Fixable {
				tag = "修复 (" + c.FixID + ")"
			}
			fmt.Fprintf(w, "         %s %s\n", dimStyle.Render(tag+":"), c.FixHint)
		}
	}

	if len(r.FixResults) > 0 {
		section(w, "修复结果")
		for _, fr := range r.FixResults {
			fmt.Fprintf(w, "  %s %s (%s): %s\n", actionStatusBadge(fr.Status), fr.FixID, fr.CheckID, fr.Message)
			if fr.Preview != "" {
				fmt.Fprintf(w, "         %s %s\n", dimStyle.Render("命令:"), fr.Preview)
			}
		}
	}
}

// RenderClean writes a readable terminal summary of a cleanup report.
func RenderClean(w io.Writer, r clean.Report, dryRun bool) {
	title := "macdr clean — 工作站分级清理"
	if dryRun {
		title += " (仅预览)"
	}
	fmt.Fprintf(w, "%s\n", headerStyle.Render(title))

	if r.BeforeAPFS != nil {
		section(w, "APFS 可用空间")
		fmt.Fprintf(w, "  清理前 — 空闲(df): %s | 可用(系统): %s\n",
			types.FormatBytesDecimal(r.BeforeAPFS.DFPhysicalFreeBytes),
			types.FormatBytesDecimal(r.BeforeAPFS.SystemAvailableBytes))
		if r.AfterAPFS != nil {
			fmt.Fprintf(w, "  清理后 — 空闲(df): %s | 可用(系统): %s\n",
				types.FormatBytesDecimal(r.AfterAPFS.DFPhysicalFreeBytes),
				types.FormatBytesDecimal(r.AfterAPFS.SystemAvailableBytes))
		}
	}

	if len(r.PackageManagers) > 0 {
		section(w, "第一层：包管理器")
		for _, pm := range r.PackageManagers {
			fmt.Fprintf(w, "  %s %-6s  %s\n", actionStatusBadge(pm.Status), pm.Tool, pm.Command)
			if pm.Message != "" {
				fmt.Fprintf(w, "              %s\n", dimStyle.Render(pm.Message))
			}
		}
	}

	if len(r.Mutations) > 0 {
		section(w, "第二层：AI 与桌面缓存")
		for _, m := range r.Mutations {
			fmt.Fprintf(w, "  %s %10s  %s (%s)\n",
				actionStatusBadge(string(m.Status)),
				types.FormatBytesDecimal(m.Bytes),
				m.Path,
				m.Category)
			if m.Message != "" {
				fmt.Fprintf(w, "              %s\n", dimStyle.Render(m.Message))
			}
		}
	}

	if len(r.ProjectArtifacts) > 0 {
		section(w, "第三层：陈旧项目构建产物")
		for _, pa := range r.ProjectArtifacts {
			status := "pending"
			if pa.Result != nil {
				status = string(pa.Result.Status)
			}
			fmt.Fprintf(w, "  %s %10s  %s (闲置 %d 天)\n",
				actionStatusBadge(status),
				types.FormatBytesDecimal(pa.Bytes),
				pa.ArtifactPath,
				pa.InactiveDays)
		}
	}

	label := "总计已释放"
	if dryRun {
		label = "预计可释放 (仅预览)"
	}
	fmt.Fprintf(w, "\n  %s: %s\n", headerStyle.Render(label), types.FormatBytesDecimal(r.TotalReclaimedBytes))

	if len(r.Advisories) > 0 {
		section(w, "只读建议（绝不自动删除）")
		for _, a := range r.Advisories {
			fmt.Fprintf(w, "  %10s  %s — %s\n", types.FormatBytesDecimal(a.Bytes), a.Name, a.Path)
			fmt.Fprintf(w, "              %s\n", dimStyle.Render(a.Hint))
		}
	}

	if len(r.SmartAlerts) > 0 {
		section(w, "智能提醒")
		for _, a := range r.SmartAlerts {
			fmt.Fprintf(w, "  %s %s — %s\n", badge(a.Level), a.Title, a.Message)
			if a.Hint != "" {
				fmt.Fprintf(w, "         %s %s\n", dimStyle.Render("提示:"), a.Hint)
			}
		}
	}
}

// RenderConfig prints active configuration location and key baseline fields.
func RenderConfig(w io.Writer, cfg config.Config, path string) {
	fmt.Fprintf(w, "%s\n", headerStyle.Render("macdr 配置详情"))
	fmt.Fprintf(w, "  %s%s\n", padRightWidth("配置文件:", 22), path)
	fmt.Fprintf(w, "  %s%d 天\n", padRightWidth("项目闲置阈值:", 22), cfg.StaleProjectDays)
	fmt.Fprintf(w, "  %s%d 个\n", padRightWidth("快照警告阈值:", 22), cfg.SnapshotWarnThreshold)
	fmt.Fprintf(w, "  %s%d MB\n", padRightWidth("日志体积阈值:", 22), cfg.OversizedLogMB)
	fmt.Fprintf(w, "  %s%s\n", padRightWidth("项目扫描根目录:", 22), strings.Join(cfg.ProjectRoots, ", "))
	fmt.Fprintf(w, "  %s%s\n", padRightWidth("遥测拦截域名:", 22), strings.Join(cfg.TelemetryBlockedHosts, ", "))
	fmt.Fprintf(w, "  %s%s\n", padRightWidth("遥测放行域名:", 22), strings.Join(cfg.TelemetryMustAllowHosts, ", "))
	fmt.Fprintf(w, "  %s%d 项\n", padRightWidth("TM 必须排除路径:", 22), len(cfg.TimeMachineRequiredExclusions))
	fmt.Fprintf(w, "  %s%d 项\n", padRightWidth("Spotlight 建议排除:", 22), len(cfg.SpotlightRecommended))
	fmt.Fprintf(w, "  %s%d 项\n", padRightWidth("关注路径:", 22), len(cfg.WatchlistPaths))
	fmt.Fprintf(w, "  %s%d 项\n", padRightWidth("共享依赖保护规则:", 22), len(cfg.SharedGuards))
}

func modeBadge(mode safety.DeleteMode, purge, sudo, isBrew bool) string {
	var tags []string
	if isBrew {
		tags = append(tags, "BREW")
	} else if purge || mode == safety.ModeDirect {
		tags = append(tags, "直删")
	} else {
		tags = append(tags, "废纸篓")
	}
	if sudo {
		tags = append(tags, "SUDO")
	}
	raw := "[" + strings.Join(tags, "][") + "]"
	switch {
	case isBrew:
		return padRightWidth(headerStyle.Render(raw), 16)
	case purge || mode == safety.ModeDirect:
		return padRightWidth(warnBadge.Render(raw), 16)
	default:
		return padRightWidth(passBadge.Render(raw), 16)
	}
}

// RenderUninstallPlan writes a clear summary of a 5-signal app uninstallation plan.
func RenderUninstallPlan(w io.Writer, plan uninstall.Plan, purge bool) {
	title := fmt.Sprintf("macdr 应用卸载 — %s", plan.App.Name)
	if purge {
		title += " (彻底删除：不可恢复)"
	} else {
		title += " (废纸篓优先)"
	}
	fmt.Fprintf(w, "%s\n", headerStyle.Render(title))

	section(w, "应用信息")
	fmt.Fprintf(w, "  %s%s\n", padRightWidth("路径:", 12), plan.App.Path)
	if plan.App.BundleID != "" {
		fmt.Fprintf(w, "  %s%s\n", padRightWidth("BundleID:", 12), plan.App.BundleID)
	}
	if plan.App.Version != "" {
		fmt.Fprintf(w, "  %s%s\n", padRightWidth("版本:", 12), plan.App.Version)
	}
	if plan.TeamID != "" {
		sib := "无"
		if len(plan.TeamSiblings) > 0 {
			sib = strings.Join(plan.TeamSiblings, ", ")
		}
		fmt.Fprintf(w, "  %s%s (同团队应用: %s)\n", padRightWidth("TeamID:", 12), plan.TeamID, sib)
	}
	if plan.BrewCaskToken != "" {
		fmt.Fprintf(w, "  %s%s\n", padRightWidth("Brew Cask:", 12), plan.BrewCaskToken)
	}
	if plan.RunningProcess {
		fmt.Fprintf(w, "  %s 检测到应用正在运行（清理前将尝试优雅退出）\n", warnBadge.Render("[警告]"))
	}

	section(w, "已发现关联项")
	if len(plan.Artifacts) == 0 {
		fmt.Fprintf(w, "  %s\n", dimStyle.Render("未发现关联项。"))
	}
	for _, a := range plan.Artifacts {
		isBrew := a.Kind == "app" && plan.BrewCaskToken != ""
		fmt.Fprintf(w, "  %s %10s  %s\n", modeBadge(a.Mode, purge, a.RequiresSudo, isBrew), types.FormatBytesDecimal(a.Bytes), a.Path)
		if a.Reason != "" {
			fmt.Fprintf(w, "                              %s\n", dimStyle.Render(a.Kind+" — "+a.Reason))
		}
	}

	if len(plan.Protected) > 0 {
		section(w, "受保护项（已锁定，绝不删除）")
		for _, p := range plan.Protected {
			fmt.Fprintf(w, "  %s %s\n", failBadge.Render("[已保护]"), p.Path)
			fmt.Fprintf(w, "            %s\n", dimStyle.Render(p.GuardSource+": "+p.Reason))
		}
	}

	if len(plan.PkgReceipts) > 0 {
		section(w, "安装包收据 (pkgutil)")
		for _, id := range plan.PkgReceipts {
			fmt.Fprintf(w, "  · %s\n", id)
		}
	}

	fmt.Fprintf(w, "\n  %s: %s\n", headerStyle.Render("预计可释放"), types.FormatBytesDecimal(plan.TotalBytes))
}

// RenderUninstallExec writes the execution or dry-run outcome of an uninstall plan.
func RenderUninstallExec(w io.Writer, rep uninstall.ExecReport) {
	title := fmt.Sprintf("macdr 应用卸载结果 — %s", rep.App.Name)
	if rep.DryRun {
		title += " (仅预览)"
	}
	fmt.Fprintf(w, "%s\n", headerStyle.Render(title))

	if rep.BrewAction != "" {
		section(w, "Homebrew Cask")
		fmt.Fprintf(w, "  %s\n", rep.BrewAction)
	}
	if len(rep.BootoutActions) > 0 {
		section(w, "LaunchAgents 卸载")
		for _, b := range rep.BootoutActions {
			fmt.Fprintf(w, "  · %s\n", b)
		}
	}
	if len(rep.Mutations) > 0 {
		section(w, "文件变更")
		for _, m := range rep.Mutations {
			fmt.Fprintf(w, "  %s %10s  %s\n", actionStatusBadge(string(m.Status)), types.FormatBytesDecimal(m.Bytes), m.Path)
			if m.Message != "" {
				fmt.Fprintf(w, "              %s\n", dimStyle.Render(m.Message))
			}
		}
	}
	if len(rep.Protected) > 0 {
		section(w, "已保留受保护项")
		for _, p := range rep.Protected {
			fmt.Fprintf(w, "  %s %s (%s)\n", failBadge.Render("[已保护]"), p.Path, p.GuardSource)
		}
	}
	if len(rep.PkgForgetActions) > 0 {
		section(w, "安装包收据")
		for _, p := range rep.PkgForgetActions {
			fmt.Fprintf(w, "  · %s\n", p)
		}
	}
	if len(rep.Warnings) > 0 {
		section(w, "警告")
		for _, warn := range rep.Warnings {
			fmt.Fprintf(w, "  %s %s\n", warnBadge.Render("[警告]"), warn)
		}
	}

	label := "总计已释放"
	if rep.DryRun {
		label = "预计可释放 (仅预览)"
	}
	fmt.Fprintf(w, "\n  %s: %s\n", headerStyle.Render(label), types.FormatBytesDecimal(rep.TotalReclaimedBytes))
}

// RenderOrphans writes a summary of scanned and optionally cleaned orphaned app residuals.
func RenderOrphans(w io.Writer, rep uninstall.OrphanReport, dryRun bool) {
	title := "macdr 孤儿残留扫描"
	if dryRun {
		title += " (仅预览)"
	}
	fmt.Fprintf(w, "%s\n", headerStyle.Render(title))
	fmt.Fprintf(w, "  已扫描应用: %d | 发现孤儿: %d | 总计: %s\n",
		rep.ScannedApps, len(rep.Orphans), types.FormatBytesDecimal(rep.TotalBytes))

	if len(rep.Orphans) > 0 {
		section(w, "孤儿残留项")
		for _, o := range rep.Orphans {
			fmt.Fprintf(w, "  %s %s %10s  %s\n", padRightWidth(domainLabel(o.Domain), 6), modeBadge(o.Mode, false, o.RequiresSudo, false), types.FormatBytesDecimal(o.Bytes), o.Path)
		}
	}

	if len(rep.Mutations) > 0 {
		section(w, "清理结果")
		for _, m := range rep.Mutations {
			fmt.Fprintf(w, "  %s %10s  %s\n", actionStatusBadge(string(m.Status)), types.FormatBytesDecimal(m.Bytes), m.Path)
			if m.Message != "" {
				fmt.Fprintf(w, "              %s\n", dimStyle.Render(m.Message))
			}
		}
		label := "总计已释放"
		if dryRun {
			label = "预计可释放 (仅预览)"
		}
		fmt.Fprintf(w, "\n  %s: %s\n", headerStyle.Render(label), types.FormatBytesDecimal(rep.TotalReclaimedBytes))
	}
}
