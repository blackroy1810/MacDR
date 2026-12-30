package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"macdr/internal/config"
	"macdr/internal/macos"
	"macdr/internal/safety"
	"macdr/internal/tui"
	"macdr/internal/types"
	"macdr/internal/ui"
	"macdr/internal/uninstall"
)

func newUninstallCmd(gf *globalFlags) *cobra.Command {
	var (
		orphans     bool
		purge       bool
		yes         bool
		selectPaths []string
	)
	cmd := &cobra.Command{
		Use:   "uninstall [app]",
		Short: "五信号深度应用卸载与孤儿残留扫描",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, _, err := gf.loadConfig()
			if err != nil {
				return err
			}
			gate, err := safety.NewGate(gf.dryRun)
			if err != nil {
				return err
			}
			opts := uninstall.Options{
				DryRun: gf.dryRun,
				Purge:  purge,
				Config: cfg,
				Gate:   gate,
			}
			if orphans {
				_, err := runOrphansFlow(cmd.Context(), gf, opts, yes, selectPaths, false)
				if errors.Is(err, tui.ErrInterrupted) || errors.Is(err, tui.ErrReturnToMenu) || errors.Is(err, tui.ErrCanceled) {
					return nil
				}
				return err
			}
			query := ""
			if len(args) == 1 {
				query = args[0]
			}
			_, err = runUninstallFlow(cmd.Context(), gf, opts, query, yes, selectPaths, false)
			if errors.Is(err, tui.ErrInterrupted) || errors.Is(err, tui.ErrReturnToMenu) || errors.Is(err, tui.ErrCanceled) {
				return nil
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&orphans, "orphans", false, "扫描并按需清理 ~/Library 中已卸载应用的残留文件")
	cmd.Flags().BoolVar(&purge, "purge", false, "彻底删除（而非默认优先移入废纸篓）")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "跳过交互式勾选/确认提示")
	cmd.Flags().StringArrayVar(&selectPaths, "select", nil, "非交互模式下显式指定要移除的关联项/孤儿路径（可重复传入）")
	return cmd
}

func runOrphansFlow(ctx context.Context, gf *globalFlags, opts uninstall.Options, yes bool, selectPaths []string, altScreenReport bool) (bool, error) {
	var rep uninstall.OrphanReport
	if shouldShowLoading(gf) {
		loaded, lerr := tui.RunWithLoading(ctx, "macdr 孤儿残留 — 残留扫描", "正在比对已安装应用并扫描 ~/Library 孤儿残留...", func(lctx context.Context) (uninstall.OrphanReport, error) {
			return uninstall.ScanOrphans(lctx, opts), nil
		})
		if errors.Is(lerr, tui.ErrCanceled) {
			return false, nil
		}
		if lerr != nil {
			return false, lerr
		}
		rep = loaded
	} else {
		rep = uninstall.ScanOrphans(ctx, opts)
	}
	interactive := tui.IsTTY(os.Stdin) && tui.IsTTY(os.Stdout) && !gf.jsonOutput

	if gf.dryRun {
		if gf.jsonOutput {
			return true, ui.WriteJSON(os.Stdout, types.NewEnvelope("uninstall --orphans", true, rep))
		}
		if altScreenReport && interactive {
			var buf bytes.Buffer
			ui.RenderOrphans(&buf, rep, true)
			if err := tui.RunReportViewer("macdr 孤儿残留 — 仅预览", buf.String()); err != nil {
				return false, err
			}
			return true, nil
		}
		ui.RenderOrphans(os.Stdout, rep, true)
		return true, nil
	}

	if yes || len(selectPaths) > 0 {
		if len(selectPaths) == 0 {
			return false, fmt.Errorf("拒绝使用 --yes 盲删全部孤儿项；请先用 --dry-run 预览并显式传入 --select <路径>（或在 TTY 终端交互勾选）")
		}
		available := make(map[string]bool, len(rep.Orphans))
		for _, o := range rep.Orphans {
			available[o.Path] = true
		}
		selected := make(map[string]bool, len(selectPaths))
		for _, raw := range selectPaths {
			exp := config.ExpandPath(raw)
			if !available[exp] {
				return false, fmt.Errorf("--select 指定的路径不在本次扫描到的孤儿列表中: %s", exp)
			}
			selected[exp] = true
		}
		if gf.jsonOutput && !yes {
			return false, fmt.Errorf("使用 --json --select 执行清理时请同时传入 --yes（或 --dry-run）")
		}
		if !yes && !gf.jsonOutput {
			ui.RenderOrphans(os.Stdout, rep, false)
			if !promptConfirm(os.Stdin, os.Stderr, fmt.Sprintf("确认移除所选的 %d 个孤儿残留路径？", len(selected))) {
				fmt.Fprintln(os.Stdout, "已取消，未删除任何文件。")
				return false, nil
			}
		}
		rep = uninstall.ExecuteOrphans(ctx, opts, rep, selected)
		if gf.jsonOutput {
			return true, ui.WriteJSON(os.Stdout, types.NewEnvelope("uninstall --orphans", false, rep))
		}
		ui.RenderOrphans(os.Stdout, rep, false)
		return true, nil
	}

	if gf.jsonOutput {
		return true, ui.WriteJSON(os.Stdout, types.NewEnvelope("uninstall --orphans", false, rep))
	}

	if len(rep.Orphans) == 0 {
		if altScreenReport && interactive {
			var buf bytes.Buffer
			ui.RenderOrphans(&buf, rep, false)
			if err := tui.RunReportViewer("macdr 孤儿残留 — 扫描结果", buf.String()); err != nil {
				return false, err
			}
			return true, nil
		}
		ui.RenderOrphans(os.Stdout, rep, false)
		return true, nil
	}

	if !interactive {
		ui.RenderOrphans(os.Stdout, rep, false)
		fmt.Fprintln(os.Stderr, "未执行任何修改（非交互式终端）。请显式传入 --select <路径> 或在 TTY 终端中交互选择。")
		return true, nil
	}
	items := make([]tui.ChecklistItem, 0, len(rep.Orphans))
	for _, o := range rep.Orphans {
		badge := "TRASH"
		if opts.Purge || o.Mode == safety.ModeDirect {
			badge = "DIRECT"
		}
		items = append(items, tui.ChecklistItem{
			ID:       o.Path,
			Label:    o.Path,
			Detail:   o.Reason,
			Badge:    badge,
			Bytes:    o.Bytes,
			Selected: false, // explicit opt-in for orphans
		})
	}
	updated, confirmed, err := tui.RunChecklist(
		"macdr 孤儿残留 — 选择要清理的残留项",
		"默认全部不勾选。空格勾选，回车确认清理。",
		items,
	)
	if err != nil {
		if errors.Is(err, tui.ErrReturnToMenu) {
			return false, nil
		}
		return false, err
	}
	if !confirmed {
		if !altScreenReport {
			fmt.Fprintln(os.Stdout, "已取消，未删除任何文件。")
		}
		return false, nil
	}
	selected := make(map[string]bool)
	for _, it := range updated {
		if it.Selected {
			selected[it.ID] = true
		}
	}
	if len(selected) == 0 {
		if !altScreenReport {
			fmt.Fprintln(os.Stdout, "未选择任何项目，未删除任何文件。")
		}
		return false, nil
	}
	rep = uninstall.ExecuteOrphans(ctx, opts, rep, selected)
	if altScreenReport && interactive {
		var buf bytes.Buffer
		ui.RenderOrphans(&buf, rep, false)
		if err := tui.RunReportViewer("macdr 孤儿残留 — 清理结果", buf.String()); err != nil {
			return false, err
		}
		return true, nil
	}
	ui.RenderOrphans(os.Stdout, rep, false)
	return true, nil
}

func runUninstallFlow(ctx context.Context, gf *globalFlags, opts uninstall.Options, query string, yes bool, selectPaths []string, altScreenReport bool) (bool, error) {
	interactive := tui.IsTTY(os.Stdin) && tui.IsTTY(os.Stdout) && !gf.jsonOutput

	if query == "" {
		if !interactive {
			return false, fmt.Errorf("缺少应用参数（用法: macdr uninstall <应用名/路径> 或在 TTY 终端中交互选择）")
		}
		apps, lerr := tui.RunWithLoading(ctx, "macdr uninstall — 应用卸载", "正在扫描已安装应用与体积占用...", func(lctx context.Context) ([]macos.AppBundle, error) {
			return uninstall.ListInstalledApps(lctx, opts), nil
		})
		if errors.Is(lerr, tui.ErrCanceled) {
			return false, nil
		}
		if lerr != nil {
			return false, lerr
		}
		if len(apps) == 0 {
			if altScreenReport {
				if err := tui.RunReportViewer("macdr 应用卸载", "未发现已安装应用。"); err != nil {
					return false, err
				}
				return true, nil
			}
			fmt.Fprintln(os.Stdout, "未发现已安装应用。")
			return true, nil
		}
		var pickerState tui.PickerState
		for {
			chosen, nextState, err := tui.RunAppPickerWithState(apps, pickerState)
			pickerState = nextState
			if err != nil {
				return false, err
			}
			if chosen == nil {
				return false, nil
			}
			plan, err := tui.RunWithLoading(ctx, fmt.Sprintf("macdr uninstall — %s", chosen.Name), "正在分析应用关联文件、启动项、安装包收据与共享保护...", func(lctx context.Context) (uninstall.Plan, error) {
				return uninstall.PlanApp(lctx, opts, chosen.Path)
			})
			if errors.Is(err, tui.ErrCanceled) {
				continue
			}
			if err != nil {
				return false, err
			}
			if gf.dryRun {
				execRep := uninstall.ExecutePlan(ctx, opts, plan, nil)
				var buf bytes.Buffer
				ui.RenderUninstallPlan(&buf, plan, opts.Purge)
				fmt.Fprintln(&buf, "  模式: 仅预览（未修改任何文件或服务）")
				for _, m := range execRep.Mutations {
					if m.Category == "empty_wrapper_dir" {
						fmt.Fprintf(&buf, "  空壳目录: 将移入废纸篓: %s\n", m.Path)
					}
				}
				if execRep.BrewAction != "" {
					fmt.Fprintf(&buf, "  Brew: %s\n", execRep.BrewAction)
				}
				for _, b := range execRep.BootoutActions {
					fmt.Fprintf(&buf, "  Launchd: %s\n", b)
				}
				for _, p := range execRep.PkgForgetActions {
					fmt.Fprintf(&buf, "  Pkgutil: %s\n", p)
				}
				if altScreenReport {
					if err := tui.RunReportViewer(fmt.Sprintf("macdr 应用卸载预览 — %s", plan.App.Name), buf.String()); err != nil {
						return false, err
					}
					return true, nil
				}
				fmt.Fprint(os.Stdout, buf.String())
				return true, nil
			}
			items := buildUninstallChecklist(plan, opts.Purge)
			subtitle := "默认优先移入废纸篓，受保护项已严格锁定。"
			if opts.Purge {
				subtitle = "彻底删除模式：所选项将被永久删除且无法恢复！"
			}
			backToPicker := false
			for {
				updated, confirmed, err := tui.RunChecklist(
					fmt.Sprintf("macdr 应用卸载 — %s", plan.App.Name),
					subtitle,
					items,
				)
				if err != nil {
					if errors.Is(err, tui.ErrReturnToMenu) {
						// q or Esc jumps straight back to the main menu, skipping App Picker.
						return false, nil
					}
					return false, err
				}
				if !confirmed {
					// ← / Backspace / h returns one level up to App Picker.
					backToPicker = true
					break
				}
				selected := make(map[string]bool)
				for _, it := range updated {
					if it.Selected && !it.Locked {
						selected[it.ID] = true
					}
				}
				if len(selected) == 0 {
					if !altScreenReport {
						fmt.Fprintln(os.Stdout, "未选择任何项目，未删除任何文件。")
					}
					return false, nil
				}
				execOpts := opts
				if sudoItems := uninstall.SelectionNeedsSudo(opts, plan, selected); len(sudoItems) > 0 && os.Geteuid() != 0 {
					authed, serr := ensureSudoAuth(ctx, gf, fmt.Sprintf("macdr 应用卸载 — %s 需要管理员权限", plan.App.Name), sudoItems)
					if errors.Is(serr, tui.ErrInterrupted) {
						return false, tui.ErrInterrupted
					}
					if !authed {
						// Preserve checked selections and return to checklist without mutating files.
						items = updated
						continue
					}
					execOpts.SudoAuthenticated = true
				}
				execRep := uninstall.ExecutePlan(ctx, execOpts, plan, selected)
				if altScreenReport {
					var buf bytes.Buffer
					ui.RenderUninstallExec(&buf, execRep)
					if err := tui.RunReportViewer(fmt.Sprintf("macdr 应用卸载结果 — %s", plan.App.Name), buf.String()); err != nil {
						return false, err
					}
					return true, nil
				}
				ui.RenderUninstallExec(os.Stdout, execRep)
				return true, nil
			}
			if backToPicker {
				continue
			}
		}
	}

	var (
		plan uninstall.Plan
		err  error
	)
	if shouldShowLoading(gf) {
		plan, err = tui.RunWithLoading(ctx, fmt.Sprintf("macdr uninstall — %s", query), "正在分析应用关联文件、启动项、安装包收据与共享保护...", func(lctx context.Context) (uninstall.Plan, error) {
			return uninstall.PlanApp(lctx, opts, query)
		})
	} else {
		plan, err = uninstall.PlanApp(ctx, opts, query)
	}
	if err != nil {
		return false, err
	}

	var explicitSelected map[string]bool
	if len(selectPaths) > 0 {
		available := make(map[string]bool, len(plan.Artifacts))
		for _, a := range plan.Artifacts {
			available[a.Path] = true
		}
		protected := make(map[string]bool, len(plan.Protected))
		for _, p := range plan.Protected {
			protected[p.Path] = true
		}
		explicitSelected = make(map[string]bool, len(selectPaths))
		for _, raw := range selectPaths {
			exp := config.ExpandPath(raw)
			if protected[exp] {
				return false, fmt.Errorf("--select 指定的路径受保护，禁止移除: %s", exp)
			}
			if !available[exp] {
				return false, fmt.Errorf("--select 指定的路径不在本次卸载计划关联项中: %s", exp)
			}
			explicitSelected[exp] = true
		}
	}

	if gf.dryRun {
		execRep := uninstall.ExecutePlan(ctx, opts, plan, explicitSelected)
		if gf.jsonOutput {
			return true, ui.WriteJSON(os.Stdout, types.NewEnvelope("uninstall", true, map[string]any{
				"plan": plan,
				"exec": execRep,
			}))
		}
		ui.RenderUninstallPlan(os.Stdout, plan, opts.Purge)
		fmt.Fprintln(os.Stdout, "  模式: 仅预览（未修改任何文件或服务）")
		for _, m := range execRep.Mutations {
			if m.Category == "empty_wrapper_dir" {
				fmt.Fprintf(os.Stdout, "  空壳目录: 将移入废纸篓: %s\n", m.Path)
			}
		}
		if execRep.BrewAction != "" {
			fmt.Fprintf(os.Stdout, "  Brew: %s\n", execRep.BrewAction)
		}
		for _, b := range execRep.BootoutActions {
			fmt.Fprintf(os.Stdout, "  Launchd: %s\n", b)
		}
		for _, p := range execRep.PkgForgetActions {
			fmt.Fprintf(os.Stdout, "  Pkgutil: %s\n", p)
		}
		return true, nil
	}

	if gf.jsonOutput {
		if len(explicitSelected) > 0 && !yes {
			return false, fmt.Errorf("使用 --json --select 执行应用卸载时请同时传入 --yes（或 --dry-run）")
		}
		if yes {
			execRep := uninstall.ExecutePlan(ctx, opts, plan, explicitSelected)
			return true, ui.WriteJSON(os.Stdout, types.NewEnvelope("uninstall", false, execRep))
		}
		return true, ui.WriteJSON(os.Stdout, types.NewEnvelope("uninstall", false, plan))
	}

	if len(explicitSelected) > 0 {
		if !yes {
			ui.RenderUninstallPlan(os.Stdout, plan, opts.Purge)
			if !promptConfirm(os.Stdin, os.Stderr, fmt.Sprintf("确认移除 %s 所选的 %d 个关联项？", plan.App.Name, len(explicitSelected))) {
				fmt.Fprintln(os.Stdout, "已中止，未删除任何文件。")
				return false, nil
			}
		}
		execOpts := opts
		if interactive {
			if sudoItems := uninstall.SelectionNeedsSudo(opts, plan, explicitSelected); len(sudoItems) > 0 && os.Geteuid() != 0 {
				authed, serr := ensureSudoAuth(ctx, gf, fmt.Sprintf("macdr 应用卸载 — %s 需要管理员权限", plan.App.Name), sudoItems)
				if errors.Is(serr, tui.ErrInterrupted) {
					return false, tui.ErrInterrupted
				}
				if !authed {
					fmt.Fprintln(os.Stdout, "已取消，未删除任何文件。")
					return false, nil
				}
				execOpts.SudoAuthenticated = true
			}
		}
		execRep := uninstall.ExecutePlan(ctx, execOpts, plan, explicitSelected)
		ui.RenderUninstallExec(os.Stdout, execRep)
		return true, nil
	}

	if yes {
		execOpts := opts
		if interactive {
			if sudoItems := uninstall.SelectionNeedsSudo(opts, plan, nil); len(sudoItems) > 0 && os.Geteuid() != 0 {
				authed, serr := ensureSudoAuth(ctx, gf, fmt.Sprintf("macdr 应用卸载 — %s 需要管理员权限", plan.App.Name), sudoItems)
				if errors.Is(serr, tui.ErrInterrupted) {
					return false, tui.ErrInterrupted
				}
				if !authed {
					fmt.Fprintln(os.Stdout, "已取消，未删除任何文件。")
					return false, nil
				}
				execOpts.SudoAuthenticated = true
			}
		}
		execRep := uninstall.ExecutePlan(ctx, execOpts, plan, nil)
		ui.RenderUninstallExec(os.Stdout, execRep)
		return true, nil
	}

	if interactive {
		items := buildUninstallChecklist(plan, opts.Purge)
		subtitle := "默认优先移入废纸篓，受保护项已严格锁定。"
		if opts.Purge {
			subtitle = "彻底删除模式：所选项将被永久删除且无法恢复！"
		}
		for {
			updated, confirmed, err := tui.RunChecklist(
				fmt.Sprintf("macdr 应用卸载 — %s", plan.App.Name),
				subtitle,
				items,
			)
			if err != nil {
				if errors.Is(err, tui.ErrReturnToMenu) {
					return false, nil
				}
				return false, err
			}
			if !confirmed {
				fmt.Fprintln(os.Stdout, "已取消，未删除任何文件。")
				return false, nil
			}
			selected := make(map[string]bool)
			for _, it := range updated {
				if it.Selected && !it.Locked {
					selected[it.ID] = true
				}
			}
			if len(selected) == 0 {
				fmt.Fprintln(os.Stdout, "未选择任何项目，未删除任何文件。")
				return false, nil
			}
			execOpts := opts
			if sudoItems := uninstall.SelectionNeedsSudo(opts, plan, selected); len(sudoItems) > 0 && os.Geteuid() != 0 {
				authed, serr := ensureSudoAuth(ctx, gf, fmt.Sprintf("macdr 应用卸载 — %s 需要管理员权限", plan.App.Name), sudoItems)
				if errors.Is(serr, tui.ErrInterrupted) {
					return false, tui.ErrInterrupted
				}
				if !authed {
					items = updated
					continue
				}
				execOpts.SudoAuthenticated = true
			}
			execRep := uninstall.ExecutePlan(ctx, execOpts, plan, selected)
			ui.RenderUninstallExec(os.Stdout, execRep)
			return true, nil
		}
	}

	// Non-TTY live prompt fallback.
	ui.RenderUninstallPlan(os.Stdout, plan, opts.Purge)
	if !promptConfirm(os.Stdin, os.Stderr, fmt.Sprintf("确认卸载 %s？", plan.App.Name)) {
		fmt.Fprintln(os.Stdout, "已中止，未删除任何文件。")
		return false, nil
	}
	execRep := uninstall.ExecutePlan(ctx, opts, plan, nil)
	ui.RenderUninstallExec(os.Stdout, execRep)
	return true, nil
}

func buildUninstallChecklist(plan uninstall.Plan, purge bool) []tui.ChecklistItem {
	items := make([]tui.ChecklistItem, 0, len(plan.Artifacts)+len(plan.Protected))
	for _, a := range plan.Artifacts {
		badge := "TRASH"
		switch {
		case a.Kind == "app" && plan.BrewCaskToken != "":
			badge = "BREW"
		case a.Domain == "system" && a.Kind != "cli_symlink":
			badge = "TRASH"
		case purge || a.Mode == safety.ModeDirect:
			badge = "DIRECT"
		}
		if a.RequiresSudo {
			badge += "/SUDO"
		}
		items = append(items, tui.ChecklistItem{
			ID:       a.Path,
			Label:    a.Path,
			Detail:   a.Kind + " — " + a.Reason,
			Badge:    badge,
			Bytes:    a.Bytes,
			Selected: a.Selected,
		})
	}
	for _, p := range plan.Protected {
		items = append(items, tui.ChecklistItem{
			ID:         "locked:" + p.Path,
			Label:      p.Path,
			Badge:      "PROTECTED",
			Locked:     true,
			LockReason: p.GuardSource + ": " + p.Reason,
		})
	}
	return items
}

func loadConfigForMenu(gf *globalFlags) (config.Config, error) {
	cfg, _, err := gf.loadConfig()
	return cfg, err
}
