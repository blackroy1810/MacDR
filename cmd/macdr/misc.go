package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"macdr/internal/types"
	"macdr/internal/ui"
)

const appVersion = "macdr v0.1.0-phase1"

func newUninstallCmd(gf *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "uninstall [app]",
		Short: "Safe application uninstaller with shared-asset guards (Phase 2 roadmap)",
		RunE: func(_ *cobra.Command, _ []string) error {
			msg := "uninstall is scheduled for Phase 2 (shared-asset guards, orphan scanner, and trash-first relocation)"
			if gf.jsonOutput {
				return ui.WriteJSON(os.Stdout, types.NewEnvelope("uninstall", gf.dryRun, map[string]any{
					"status":  "planned",
					"phase":   2,
					"message": msg,
				}))
			}
			fmt.Fprintln(os.Stdout, "macdr uninstall — "+msg)
			return nil
		},
	}
}

func newVersionCmd(gf *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the macdr version",
		RunE: func(_ *cobra.Command, _ []string) error {
			if gf.jsonOutput {
				return ui.WriteJSON(os.Stdout, types.NewEnvelope("version", gf.dryRun, map[string]any{
					"version": appVersion,
				}))
			}
			fmt.Fprintln(os.Stdout, appVersion)
			return nil
		},
	}
}
