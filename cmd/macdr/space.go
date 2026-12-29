package main

import (
	"context"
	"errors"
	"os"

	"github.com/spf13/cobra"

	"macdr/internal/config"
	"macdr/internal/space"
	"macdr/internal/tui"
	"macdr/internal/types"
	"macdr/internal/ui"
)

func newSpaceCmd(gf *globalFlags) *cobra.Command {
	var (
		topN    int
		useTUI  bool
	)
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
			err = runSpaceWorkflow(cmd.Context(), gf, cfg, scanPath, topN, useTUI)
			if errors.Is(err, tui.ErrInterrupted) {
				return nil
			}
			return err
		},
	}
	cmd.Flags().IntVar(&topN, "top", 20, "maximum number of top directories to display")
	cmd.Flags().BoolVar(&useTUI, "tui", false, "launch interactive BubbleTea directory drill-down explorer")
	return cmd
}

func runSpaceWorkflow(ctx context.Context, gf *globalFlags, cfg config.Config, scanPath string, topN int, useTUI bool) error {
	rep, err := space.Analyze(ctx, space.Options{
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
	if useTUI && tui.IsTTY(os.Stdin) && tui.IsTTY(os.Stdout) {
		rootDir := scanPath
		if rootDir == "" {
			if h, herr := config.ResolveUserHome(); herr == nil {
				rootDir = h
			} else {
				rootDir = "/"
			}
		} else {
			rootDir = config.ExpandPath(rootDir)
		}
		scanFn := func(sctx context.Context, dir string) ([]space.PathEntry, error) {
			sub, serr := space.Analyze(sctx, space.Options{
				ScanPath: dir,
				TopN:     100,
				Config:   cfg,
			})
			if serr != nil {
				return nil, serr
			}
			return sub.TopDirs, nil
		}
		return tui.RunSpaceTree(ctx, rep, rootDir, scanFn)
	}
	ui.RenderSpace(os.Stdout, rep)
	return nil
}
