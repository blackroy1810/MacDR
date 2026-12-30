package main

import (
	"context"
	"errors"
	"os"

	"github.com/spf13/cobra"

	"macdr/internal/clean"
	"macdr/internal/safety"
	"macdr/internal/tui"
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
		Short: "执行三级清理：包管理器、AI/桌面缓存及陈旧项目构建产物",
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
			cleanOpts := clean.Options{
				DryRun:          gf.dryRun,
				IncludeProjects: includeProjects,
				IncludeGoCache:  includeGo,
				IncludeUVCache:  includeUV,
				Yes:             yes,
				StaleDays:       staleDays,
				Config:          cfg,
				Gate:            gate,
				ConfirmFn:       confirmFn,
			}
			var rep clean.Report
			if shouldShowLoading(gf) && confirmFn == nil {
				rep, err = tui.RunWithLoading(cmd.Context(), "macdr clean — 分级清理", "正在扫描包管理器、AI/桌面缓存与可回收空间...", func(lctx context.Context) (clean.Report, error) {
					return clean.Run(lctx, cleanOpts)
				})
			} else {
				rep, err = clean.Run(cmd.Context(), cleanOpts)
			}
			if err != nil {
				if errors.Is(err, tui.ErrInterrupted) || errors.Is(err, tui.ErrCanceled) {
					return nil
				}
				return err
			}
			if gf.jsonOutput {
				return ui.WriteJSON(os.Stdout, types.NewEnvelope("clean", gf.dryRun, rep))
			}
			ui.RenderClean(os.Stdout, rep, gf.dryRun)
			return nil
		},
	}
	cmd.Flags().BoolVar(&includeProjects, "projects", false, "扫描并清理陈旧项目构建产物（第三层）")
	cmd.Flags().IntVar(&staleDays, "stale-days", 0, "--projects 的闲置天数阈值（0 表示使用配置默认值）")
	cmd.Flags().BoolVar(&includeGo, "go", false, "在第一层包含 `go clean -cache`")
	cmd.Flags().BoolVar(&includeUV, "uv", false, "在第一层包含 `uv cache prune`")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "自动确认第三层陈旧项目产物删除")
	return cmd
}
