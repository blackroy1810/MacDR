package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"macdr/internal/clean"
	"macdr/internal/config"
	"macdr/internal/doctor"
	"macdr/internal/safety"
	"macdr/internal/tui"
	"macdr/internal/ui"
	"macdr/internal/uninstall"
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
		Short:         "macdr (mdr) — 个人 macOS 工作站维护与基线体检工具",
		Long:          "macdr（软链别名：mdr）提供 APFS 存储分析、6 域工作站基线体检、三层分级安全清理，以及五信号深度应用卸载与孤儿残留扫描。",
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !tui.IsTTY(os.Stdin) || !tui.IsTTY(os.Stdout) || gf.jsonOutput {
				return cmd.Help()
			}
			ctx := cmd.Context()
			var lastAction tui.MenuAction
			for {
				if ctx.Err() != nil {
					return nil
				}
				action, err := tui.RunMainMenuWithSelection(gf.dryRun, lastAction)
				if err != nil {
					return err
				}
				if action == tui.ActionQuit {
					return nil
				}
				lastAction = action
				cfg, err := loadConfigForMenu(gf)
				if err != nil {
					return err
				}
				switch action {
				case tui.ActionDoctor:
					var rep doctor.Report
					if shouldShowLoading(gf) {
						loaded, lerr := tui.RunWithLoading(ctx, "macdr doctor — 基线体检", "正在检查 6 项 macOS 工作站基线...", func(lctx context.Context) (doctor.Report, error) {
							return doctor.Run(lctx, doctor.Options{Config: cfg}), nil
						})
						if errors.Is(lerr, tui.ErrInterrupted) {
							return nil
						}
						if errors.Is(lerr, tui.ErrCanceled) {
							continue
						}
						if lerr != nil {
							return lerr
						}
						rep = loaded
					} else {
						rep = doctor.Run(ctx, doctor.Options{Config: cfg})
					}
					ui.RenderDoctor(os.Stdout, rep)
					if errors.Is(waitReturnToMenu(os.Stdin, os.Stderr), tui.ErrInterrupted) {
						return nil
					}
				case tui.ActionSpace:
					if err := runSpaceWorkflow(ctx, gf, cfg, "", 20, true); err != nil {
						if errors.Is(err, tui.ErrInterrupted) {
							return nil
						}
						if errors.Is(err, tui.ErrCanceled) {
							continue
						}
						return err
					}
				case tui.ActionClean:
					previewGate, gerr := safety.NewGate(true)
					if gerr != nil {
						return gerr
					}
					var (
						preview clean.Report
						cerr    error
					)
					if shouldShowLoading(gf) {
						preview, cerr = tui.RunWithLoading(ctx, "macdr clean — 分级清理", "正在扫描包管理器、AI/桌面缓存与可回收空间...", func(lctx context.Context) (clean.Report, error) {
							return clean.Run(lctx, clean.Options{
								DryRun: true,
								Config: cfg,
								Gate:   previewGate,
							})
						})
					} else {
						preview, cerr = clean.Run(ctx, clean.Options{
							DryRun: true,
							Config: cfg,
							Gate:   previewGate,
						})
					}
					if cerr != nil {
						if errors.Is(cerr, tui.ErrInterrupted) {
							return nil
						}
						if errors.Is(cerr, tui.ErrCanceled) {
							continue
						}
						return cerr
					}
					ui.RenderClean(os.Stdout, preview, true)
					if gf.dryRun {
						if errors.Is(waitReturnToMenu(os.Stdin, os.Stderr), tui.ErrInterrupted) {
							return nil
						}
						continue
					}
					confirmed, interrupted := promptConfirmResult(os.Stdin, os.Stderr, "是否继续执行实时清理（第一层与第二层）？")
					if interrupted {
						return nil
					}
					if !confirmed {
						continue
					}
					liveGate, gerr := safety.NewGate(false)
					if gerr != nil {
						return gerr
					}
					cleanInterrupted := false
					live, cerr := clean.Run(ctx, clean.Options{
						DryRun: false,
						Config: cfg,
						Gate:   liveGate,
						ConfirmFn: func(p string) bool {
							c, inter := promptConfirmResult(os.Stdin, os.Stderr, p)
							if inter {
								cleanInterrupted = true
								return false
							}
							return c
						},
					})
					if cerr != nil {
						return cerr
					}
					if cleanInterrupted {
						return nil
					}
					ui.RenderClean(os.Stdout, live, false)
					if errors.Is(waitReturnToMenu(os.Stdin, os.Stderr), tui.ErrInterrupted) {
						return nil
					}
				case tui.ActionUninstall:
					gate, gerr := safety.NewGate(gf.dryRun)
					if gerr != nil {
						return gerr
					}
					acted, uerr := runUninstallFlow(ctx, gf, uninstall.Options{
						DryRun: gf.dryRun,
						Config: cfg,
						Gate:   gate,
					}, "", false, nil)
					if uerr != nil {
						if errors.Is(uerr, tui.ErrInterrupted) {
							return nil
						}
						return uerr
					}
					if acted {
						if errors.Is(waitReturnToMenu(os.Stdin, os.Stderr), tui.ErrInterrupted) {
							return nil
						}
					}
				case tui.ActionOrphans:
					gate, gerr := safety.NewGate(gf.dryRun)
					if gerr != nil {
						return gerr
					}
					acted, oerr := runOrphansFlow(ctx, gf, uninstall.Options{
						DryRun: gf.dryRun,
						Config: cfg,
						Gate:   gate,
					}, false, nil)
					if oerr != nil {
						if errors.Is(oerr, tui.ErrInterrupted) {
							return nil
						}
						return oerr
					}
					if acted {
						if errors.Is(waitReturnToMenu(os.Stdin, os.Stderr), tui.ErrInterrupted) {
							return nil
						}
					}
				default:
					return nil
				}
			}
		},
	}

	root.PersistentFlags().BoolVar(&gf.dryRun, "dry-run", false, "仅预览所有操作，严格保证零文件改动")
	root.PersistentFlags().BoolVar(&gf.jsonOutput, "json", false, "向标准输出打印符合 Envelope 契约的纯 JSON")
	root.PersistentFlags().StringVar(&gf.configPath, "config", "", "覆盖配置文件 YAML 路径（默认 ~/.config/macdr/config.yaml）")

	root.AddCommand(
		newSpaceCmd(gf),
		newDoctorCmd(gf),
		newCleanCmd(gf),
		newUninstallCmd(gf),
		newConfigCmd(gf),
		newVersionCmd(gf),
	)
	return root
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := newRootCmd().ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
