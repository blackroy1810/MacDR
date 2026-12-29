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
		Short: "查看或初始化声明式 YAML 基线配置文件",
	}

	initCmd := &cobra.Command{
		Use:   "init",
		Short: "若不存在，则创建默认 ~/.config/macdr/config.yaml",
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
				fmt.Fprintf(os.Stdout, "已初始化默认配置: %s\n", path)
			} else {
				fmt.Fprintf(os.Stdout, "配置文件已存在: %s\n", path)
			}
			return nil
		},
	}

	showCmd := &cobra.Command{
		Use:   "show",
		Short: "显示当前生效的配置及文件路径",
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
