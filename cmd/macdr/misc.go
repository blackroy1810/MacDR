package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"macdr/internal/types"
	"macdr/internal/ui"
)

const appVersion = "macdr v1.1.0"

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
