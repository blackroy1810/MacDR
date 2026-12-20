package main

import (
	"os"

	"github.com/spf13/cobra"

	"macdr/internal/clean"
	"macdr/internal/safety"
	"macdr/internal/types"
	"macdr/internal/ui"
)

func newCleanCmd(gf *globalFlags) *cobra.Command {
	var (
		includeProjects bool
		includeGo       bool
		includeUV       bool
		yes             bool
		staleDays       int
	)
	cmd := &cobra.Command{
		Use:   "clean",
		Short: "Run tiered package manager, AI/desktop cache, and stale project artifact cleanup",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, _, err := gf.loadConfig()
			if err != nil {
				return err
			}
			var confirmFn func(string) bool
			if !gf.dryRun && !yes && !gf.jsonOutput {
				confirmFn = func(prompt string) bool {
					return promptConfirm(os.Stdin, os.Stderr, prompt)
				}
			}
			gate, err := safety.NewGate(gf.dryRun)
			if err != nil {
				return err
			}
			rep, err := clean.Run(cmd.Context(), clean.Options{
				DryRun:          gf.dryRun,
				IncludeProjects: includeProjects,
				IncludeGoCache:  includeGo,
				IncludeUVCache:  includeUV,
				Yes:             yes,
				StaleDays:       staleDays,
				Config:          cfg,
				Gate:            gate,
				ConfirmFn:       confirmFn,
			})
			if err != nil {
				return err
			}
			if gf.jsonOutput {
				return ui.WriteJSON(os.Stdout, types.NewEnvelope("clean", gf.dryRun, rep))
			}
			ui.RenderClean(os.Stdout, rep, gf.dryRun)
			return nil
		},
	}
	cmd.Flags().BoolVar(&includeProjects, "projects", false, "scan and clean stale project build artifacts (Tier 3)")
	cmd.Flags().IntVar(&staleDays, "stale-days", 0, "inactivity threshold in days for --projects (0 uses config default)")
	cmd.Flags().BoolVar(&includeGo, "go", false, "include `go clean -cache` in Tier 1")
	cmd.Flags().BoolVar(&includeUV, "uv", false, "include `uv cache prune` in Tier 1")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "auto-confirm Tier 3 stale project artifact deletions")
	return cmd
}
