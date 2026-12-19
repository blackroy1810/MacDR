package main

import (
	"os"

	"github.com/spf13/cobra"

	"macdr/internal/space"
	"macdr/internal/types"
	"macdr/internal/ui"
)

func newSpaceCmd(gf *globalFlags) *cobra.Command {
	var topN int
	cmd := &cobra.Command{
		Use:   "space [path]",
		Short: "Analyze APFS capacity, swap, SSD SMART health, snapshots, and top directories",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, _, err := gf.loadConfig()
			if err != nil {
				return err
			}
			scanPath := ""
			if len(args) == 1 {
				scanPath = args[0]
			}
			rep, err := space.Analyze(cmd.Context(), space.Options{
				ScanPath: scanPath,
				TopN:     topN,
				Config:   cfg,
			})
			if err != nil {
				return err
			}
			if gf.jsonOutput {
				return ui.WriteJSON(os.Stdout, types.NewEnvelope("space", gf.dryRun, rep))
			}
			ui.RenderSpace(os.Stdout, rep)
			return nil
		},
	}
	cmd.Flags().IntVar(&topN, "top", 20, "maximum number of top directories to display")
	return cmd
}
