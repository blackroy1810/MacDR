package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"macdr/internal/config"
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
		Long:          "macdr (symlink alias: mdr) audits APFS storage, enforces a 6-domain workstation baseline, and runs safe tiered cleanups with a strict Safety Gate.",
		SilenceErrors: true,
		SilenceUsage:  true,
	}

	root.PersistentFlags().BoolVar(&gf.dryRun, "dry-run", false, "preview all actions with strictly zero mutations")
	root.PersistentFlags().BoolVar(&gf.jsonOutput, "json", false, "emit strictly valid JSON wrapped in Envelope to stdout")
	root.PersistentFlags().StringVar(&gf.configPath, "config", "", "override config YAML path (defaults to ~/.config/macdr/config.yaml)")

	root.AddCommand(
		newSpaceCmd(gf),
		newDoctorCmd(gf),
		newCleanCmd(gf),
		newConfigCmd(gf),
		newUninstallCmd(gf),
		newVersionCmd(gf),
	)
	return root
}

func main() {
	if err := newRootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
