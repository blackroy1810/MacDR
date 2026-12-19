package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"macdr/internal/doctor"
	"macdr/internal/types"
	"macdr/internal/ui"
)

func newDoctorCmd(gf *globalFlags) *cobra.Command {
	var fix bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Audit the 6 workstation baselines (telemetry, timemachine, spotlight, power, write_pim, misc)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, _, err := gf.loadConfig()
			if err != nil {
				return err
			}
			opts := doctor.Options{Config: cfg}
			rep := doctor.Run(cmd.Context(), opts)
			if fix {
				var confirmFn func(doctor.CheckResult) bool
				if !gf.dryRun {
					if gf.jsonOutput {
						confirmFn = func(_ doctor.CheckResult) bool { return false }
					} else {
						confirmFn = func(c doctor.CheckResult) bool {
							prompt := fmt.Sprintf("Apply %s (%s)?\n  %s\nConfirm", c.FixID, c.Name, c.FixPreview)
							return promptConfirm(os.Stdin, os.Stderr, prompt)
						}
					}
				}
				doctor.ApplyFixes(cmd.Context(), opts, &rep, gf.dryRun, confirmFn)
			}
			if gf.jsonOutput {
				return ui.WriteJSON(os.Stdout, types.NewEnvelope("doctor", gf.dryRun, rep))
			}
			ui.RenderDoctor(os.Stdout, rep)
			return nil
		},
	}
	cmd.Flags().BoolVar(&fix, "fix", false, "preview (--dry-run) or interactively apply fixes for WARN/FAIL checks")
	return cmd
}
