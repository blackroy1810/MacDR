package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"macdr/internal/clean"
	"macdr/internal/config"
	"macdr/internal/doctor"
	"macdr/internal/safety"
	"macdr/internal/tui"
	"macdr/internal/ui"
	"macdr/internal/uninstall"
)

type globalFlags struct {
	dryRun     bool
	jsonOutput bool
	configPath string
}

func (g *globalFlags) loadConfig() (config.Config, string, error) {
	if p := strings.TrimSpace(g.configPath); p != "" {
		if err := os.Setenv("MACDR_CONFIG", p); err != nil {
			return config.DefaultConfig(), p, err
		}
	}
	return config.Load()
}

func newRootCmd() *cobra.Command {
	gf := &globalFlags{}
	root := &cobra.Command{
		Use:           "macdr",
		Aliases:       []string{"mdr"},
		Short:         "macdr (mdr) — Personal macOS workstation maintenance & baseline doctor",
		Long:          "macdr (symlink alias: mdr) audits APFS storage, enforces a 6-domain workstation baseline, runs safe tiered cleanups, and performs 5-signal clean app uninstalls.",
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !tui.IsTTY(os.Stdin) || !tui.IsTTY(os.Stdout) || gf.jsonOutput {
				return cmd.Help()
			}
			action, err := tui.RunMainMenu(gf.dryRun)
			if err != nil {
				return err
			}
			if action == tui.ActionQuit {
				return nil
			}
			cfg, err := loadConfigForMenu(gf)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			switch action {
			case tui.ActionDoctor:
				rep := doctor.Run(ctx, doctor.Options{Config: cfg})
				ui.RenderDoctor(os.Stdout, rep)
				return nil
			case tui.ActionSpace:
				return runSpaceWorkflow(ctx, gf, cfg, "", 20, true)
			case tui.ActionClean:
				previewGate, gerr := safety.NewGate(true)
				if gerr != nil {
					return gerr
				}
				preview, cerr := clean.Run(ctx, clean.Options{
					DryRun: true,
					Config: cfg,
					Gate:   previewGate,
				})
				if cerr != nil {
					return cerr
				}
				ui.RenderClean(os.Stdout, preview, true)
				if gf.dryRun {
					return nil
				}
				if !promptConfirm(os.Stdin, os.Stderr, "Proceed with live cleanup (Tier 1 & Tier 2)?") {
					fmt.Fprintln(os.Stdout, "Canceled. No files were removed.")
					return nil
				}
				liveGate, gerr := safety.NewGate(false)
				if gerr != nil {
					return gerr
				}
				live, cerr := clean.Run(ctx, clean.Options{
					DryRun: false,
					Config: cfg,
					Gate:   liveGate,
					ConfirmFn: func(p string) bool {
						return promptConfirm(os.Stdin, os.Stderr, p)
					},
				})
				if cerr != nil {
					return cerr
				}
				ui.RenderClean(os.Stdout, live, false)
				return nil
			case tui.ActionUninstall:
				gate, gerr := safety.NewGate(gf.dryRun)
				if gerr != nil {
					return gerr
				}
				return runUninstallFlow(ctx, gf, uninstall.Options{
					DryRun: gf.dryRun,
					Config: cfg,
					Gate:   gate,
				}, "", false, nil)
			case tui.ActionOrphans:
				gate, gerr := safety.NewGate(gf.dryRun)
				if gerr != nil {
					return gerr
				}
				return runOrphansFlow(ctx, gf, uninstall.Options{
					DryRun: gf.dryRun,
					Config: cfg,
					Gate:   gate,
				}, false, nil)
			default:
				return nil
			}
		},
	}

	root.PersistentFlags().BoolVar(&gf.dryRun, "dry-run", false, "preview all actions with strictly zero mutations")
	root.PersistentFlags().BoolVar(&gf.jsonOutput, "json", false, "emit strictly valid JSON wrapped in Envelope to stdout")
	root.PersistentFlags().StringVar(&gf.configPath, "config", "", "override config YAML path (defaults to ~/.config/macdr/config.yaml)")

	root.AddCommand(
		newSpaceCmd(gf),
		newDoctorCmd(gf),
		newCleanCmd(gf),
		newUninstallCmd(gf),
		newConfigCmd(gf),
		newVersionCmd(gf),
	)
	return root
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := newRootCmd().ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
