package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"macdr/internal/config"
	"macdr/internal/types"
	"macdr/internal/ui"
)

func newConfigCmd(gf *globalFlags) *cobra.Command {
	cfgCmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect or initialize the declarative YAML baseline configuration",
	}

	initCmd := &cobra.Command{
		Use:   "init",
		Short: "Create the default ~/.config/macdr/config.yaml if missing",
		RunE: func(_ *cobra.Command, _ []string) error {
			if gf.configPath != "" {
				if err := os.Setenv("MACDR_CONFIG", gf.configPath); err != nil {
					return err
				}
			}
			path, created, err := config.SaveDefaultIfMissing()
			if err != nil {
				return err
			}
			if gf.jsonOutput {
				return ui.WriteJSON(os.Stdout, types.NewEnvelope("config init", gf.dryRun, map[string]any{
					"path":    path,
					"created": created,
				}))
			}
			if created {
				fmt.Fprintf(os.Stdout, "Initialized default config: %s\n", path)
			} else {
				fmt.Fprintf(os.Stdout, "Config already exists: %s\n", path)
			}
			return nil
		},
	}

	showCmd := &cobra.Command{
		Use:   "show",
		Short: "Display the active configuration and resolved path",
		RunE: func(_ *cobra.Command, _ []string) error {
			cfg, path, err := gf.loadConfig()
			if err != nil {
				return err
			}
			if gf.jsonOutput {
				return ui.WriteJSON(os.Stdout, types.NewEnvelope("config show", gf.dryRun, map[string]any{
					"path":   path,
					"config": cfg,
				}))
			}
			ui.RenderConfig(os.Stdout, cfg, path)
			return nil
		},
	}

	cfgCmd.AddCommand(initCmd, showCmd)
	return cfgCmd
}
