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
		Short: "检查 6 项工作站基线（telemetry、timemachine、spotlight、power、write_pim、misc）",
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
							prompt := fmt.Sprintf("是否应用修复 %s（%s）？\n  %s\n确认", c.FixID, c.Name, c.FixPreview)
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
	cmd.Flags().BoolVar(&fix, "fix", false, "预览（--dry-run）或交互式修复 WARN/FAIL 检查项")
	return cmd
}
