package main

import (
	"context"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"macdr/internal/config"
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
		Short: "5-signal clean application uninstaller & orphaned residual scanner",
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
				return runOrphansFlow(cmd.Context(), gf, opts, yes, selectPaths)
			}
			query := ""
			if len(args) == 1 {
				query = args[0]
			}
			return runUninstallFlow(cmd.Context(), gf, opts, query, yes, selectPaths)
		},
	}
	cmd.Flags().BoolVar(&orphans, "orphans", false, "scan and optionally clean orphaned ~/Library app residuals")
	cmd.Flags().BoolVar(&purge, "purge", false, "permanently delete instead of default Trash-first relocation")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "skip interactive checklist/confirmation")
	cmd.Flags().StringArrayVar(&selectPaths, "select", nil, "explicit artifact/orphan path to remove in non-interactive mode (repeatable)")
	return cmd
}

func runOrphansFlow(ctx context.Context, gf *globalFlags, opts uninstall.Options, yes bool, selectPaths []string) error {
	rep := uninstall.ScanOrphans(ctx, opts)
	interactive := tui.IsTTY(os.Stdin) && tui.IsTTY(os.Stdout) && !gf.jsonOutput

	if gf.dryRun {
		if gf.jsonOutput {
			return ui.WriteJSON(os.Stdout, types.NewEnvelope("uninstall --orphans", true, rep))
		}
		ui.RenderOrphans(os.Stdout, rep, true)
		return nil
	}

	if yes || len(selectPaths) > 0 {
		if len(selectPaths) == 0 {
			return fmt.Errorf("refusing blind bulk deletion of all orphans with --yes; preview with --dry-run first and pass explicit --select <path> (or select interactively in a TTY)")
		}
		available := make(map[string]bool, len(rep.Orphans))
		for _, o := range rep.Orphans {
			available[o.Path] = true
		}
		selected := make(map[string]bool, len(selectPaths))
		for _, raw := range selectPaths {
			exp := config.ExpandPath(raw)
			if !available[exp] {
				return fmt.Errorf("requested --select path is not in scanned orphans: %s", exp)
			}
			selected[exp] = true
		}
		if gf.jsonOutput && !yes {
			return fmt.Errorf("pass --yes (or --dry-run) with --json --select to execute orphan removal")
		}
		if !yes && !gf.jsonOutput {
			ui.RenderOrphans(os.Stdout, rep, false)
			if !promptConfirm(os.Stdin, os.Stderr, fmt.Sprintf("Proceed removing %d selected orphan path(s)?", len(selected))) {
				fmt.Fprintln(os.Stdout, "Canceled. No files were removed.")
				return nil
			}
		}
		rep = uninstall.ExecuteOrphans(ctx, opts, rep, selected)
		if gf.jsonOutput {
			return ui.WriteJSON(os.Stdout, types.NewEnvelope("uninstall --orphans", false, rep))
		}
		ui.RenderOrphans(os.Stdout, rep, false)
		return nil
	}

	if gf.jsonOutput {
		return ui.WriteJSON(os.Stdout, types.NewEnvelope("uninstall --orphans", false, rep))
	}

	if len(rep.Orphans) == 0 {
		ui.RenderOrphans(os.Stdout, rep, false)
		return nil
	}

	if !interactive {
		ui.RenderOrphans(os.Stdout, rep, false)
		fmt.Fprintln(os.Stderr, "No changes made (non-interactive terminal). Pass explicit --select <path> or run in a TTY to select orphans.")
		return nil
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
		"macdr uninstall --orphans — Select Residuals",
		"All items start unchecked. Space to select, Enter to confirm removal.",
		items,
	)
	if err != nil {
		return err
	}
	if !confirmed {
		fmt.Fprintln(os.Stdout, "Canceled. No files were removed.")
		return nil
	}
	selected := make(map[string]bool)
	for _, it := range updated {
		if it.Selected {
			selected[it.ID] = true
		}
	}
	if len(selected) == 0 {
		fmt.Fprintln(os.Stdout, "No items selected. Nothing removed.")
		return nil
	}
	rep = uninstall.ExecuteOrphans(ctx, opts, rep, selected)
	ui.RenderOrphans(os.Stdout, rep, false)
	return nil
}

func runUninstallFlow(ctx context.Context, gf *globalFlags, opts uninstall.Options, query string, yes bool, selectPaths []string) error {
	interactive := tui.IsTTY(os.Stdin) && tui.IsTTY(os.Stdout) && !gf.jsonOutput

	if query == "" {
		if !interactive {
			return fmt.Errorf("missing app argument (usage: macdr uninstall <app> or run interactively in a TTY)")
		}
		apps := uninstall.ListInstalledApps(ctx, opts)
		if len(apps) == 0 {
			fmt.Fprintln(os.Stdout, "No installed applications discovered.")
			return nil
		}
		chosen, err := tui.RunAppPicker(apps)
		if err != nil {
			return err
		}
		if chosen == nil {
			fmt.Fprintln(os.Stdout, "Canceled.")
			return nil
		}
		query = chosen.Path
	}

	plan, err := uninstall.PlanApp(ctx, opts, query)
	if err != nil {
		return err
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
				return fmt.Errorf("requested --select path is protected and cannot be removed: %s", exp)
			}
			if !available[exp] {
				return fmt.Errorf("requested --select path is not in uninstall plan artifacts: %s", exp)
			}
			explicitSelected[exp] = true
		}
	}

	if gf.dryRun {
		execRep := uninstall.ExecutePlan(ctx, opts, plan, explicitSelected)
		if gf.jsonOutput {
			return ui.WriteJSON(os.Stdout, types.NewEnvelope("uninstall", true, map[string]any{
				"plan": plan,
				"exec": execRep,
			}))
		}
		ui.RenderUninstallPlan(os.Stdout, plan, opts.Purge)
		fmt.Fprintln(os.Stdout, "  Mode: DRY-RUN (no files or services were modified)")
		for _, m := range execRep.Mutations {
			if m.Category == "empty_wrapper_dir" {
				fmt.Fprintf(os.Stdout, "  Wrapper: would move empty directory to Trash: %s\n", m.Path)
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
		return nil
	}

	if gf.jsonOutput {
		if len(explicitSelected) > 0 && !yes {
			return fmt.Errorf("pass --yes (or --dry-run) with --json --select to execute app artifact removal")
		}
		if yes {
			execRep := uninstall.ExecutePlan(ctx, opts, plan, explicitSelected)
			return ui.WriteJSON(os.Stdout, types.NewEnvelope("uninstall", false, execRep))
		}
		return ui.WriteJSON(os.Stdout, types.NewEnvelope("uninstall", false, plan))
	}

	if len(explicitSelected) > 0 {
		if !yes {
			ui.RenderUninstallPlan(os.Stdout, plan, opts.Purge)
			if !promptConfirm(os.Stdin, os.Stderr, fmt.Sprintf("Proceed removing %d selected artifact(s) for %s?", len(explicitSelected), plan.App.Name)) {
				fmt.Fprintln(os.Stdout, "Aborted. No files were removed.")
				return nil
			}
		}
		execRep := uninstall.ExecutePlan(ctx, opts, plan, explicitSelected)
		ui.RenderUninstallExec(os.Stdout, execRep)
		return nil
	}

	if yes {
		execRep := uninstall.ExecutePlan(ctx, opts, plan, nil)
		ui.RenderUninstallExec(os.Stdout, execRep)
		return nil
	}

	if interactive {
		items := buildUninstallChecklist(plan, opts.Purge)
		subtitle := "Trash-first default. Protected items are strictly locked."
		if opts.Purge {
			subtitle = "PURGE MODE: selected items will be permanently deleted!"
		}
		updated, confirmed, err := tui.RunChecklist(
			fmt.Sprintf("macdr uninstall — %s", plan.App.Name),
			subtitle,
			items,
		)
		if err != nil {
			return err
		}
		if !confirmed {
			fmt.Fprintln(os.Stdout, "Canceled. No files were removed.")
			return nil
		}
		selected := make(map[string]bool)
		for _, it := range updated {
			if it.Selected && !it.Locked {
				selected[it.ID] = true
			}
		}
		if len(selected) == 0 {
			fmt.Fprintln(os.Stdout, "No items selected. Nothing removed.")
			return nil
		}
		execRep := uninstall.ExecutePlan(ctx, opts, plan, selected)
		ui.RenderUninstallExec(os.Stdout, execRep)
		return nil
	}

	// Non-TTY live prompt fallback.
	ui.RenderUninstallPlan(os.Stdout, plan, opts.Purge)
	if !promptConfirm(os.Stdin, os.Stderr, fmt.Sprintf("Proceed uninstalling %s?", plan.App.Name)) {
		fmt.Fprintln(os.Stdout, "Aborted. No files were removed.")
		return nil
	}
	execRep := uninstall.ExecutePlan(ctx, opts, plan, nil)
	ui.RenderUninstallExec(os.Stdout, execRep)
	return nil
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
