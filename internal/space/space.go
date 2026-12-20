package space

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"macdr/internal/config"
	"macdr/internal/macos"
	"macdr/internal/safety"
	"macdr/internal/types"
)

const (
	defaultMountPoint     = "/System/Volumes/Data"
	defaultTopN           = 20
	defaultSnapshotThresh = 3
	defaultOversizedLogMB = 50
	snapshotThinHintCmd   = "sudo tmutil thinlocalsnapshots /System/Volumes/Data 50000000000 4"
)

// Options configures a disk space analysis run.
type Options struct {
	MountPoint string
	ScanPath   string
	TopN       int
	HomeDir    string
	Config     config.Config
	Volumes    macos.VolumeStatsProvider
	Runner     macos.Runner
}

// PathEntry describes a measured file or directory entry.
type PathEntry struct {
	Path   string `json:"path"`
	Bytes  uint64 `json:"bytes"`
	Human  string `json:"human"`
	Exists bool   `json:"exists"`
	Note   string `json:"note,omitempty"`
}

// Report contains the full disk space and SSD health snapshot.
type Report struct {
	APFS             macos.VolumeMetrics   `json:"apfs"`
	Swap             macos.SwapUsage       `json:"swap"`
	Volumes          []macos.MountedVolume `json:"volumes,omitempty"`
	SMART            macos.SMARTInfo       `json:"smart"`
	Snapshots        macos.SnapshotReport  `json:"snapshots"`
	SnapshotWarning  bool                  `json:"snapshot_warning"`
	SnapshotThinHint string                `json:"snapshot_thin_hint,omitempty"`
	Watchlist        []PathEntry           `json:"watchlist,omitempty"`
	OversizedLogs    []PathEntry           `json:"oversized_logs,omitempty"`
	TopDirs          []PathEntry           `json:"top_dirs,omitempty"`
}

// Analyze collects APFS capacity, swap, mounts, SMART, local snapshots, watchlist, oversized logs, and top directories.
func Analyze(ctx context.Context, opts Options) (Report, error) {
	if opts.MountPoint == "" {
		opts.MountPoint = defaultMountPoint
	}
	if opts.TopN <= 0 {
		opts.TopN = defaultTopN
	}
	if opts.HomeDir == "" {
		if h, err := config.ResolveUserHome(); err == nil {
			opts.HomeDir = filepath.Clean(h)
		}
	} else {
		opts.HomeDir = filepath.Clean(opts.HomeDir)
	}
	if opts.Runner == nil {
		opts.Runner = macos.ExecRunner{}
	}
	if opts.Volumes == nil {
		opts.Volumes = macos.NativeVolumeProvider{Runner: opts.Runner}
	}

	var rep Report

	if apfs, err := opts.Volumes.GetAPFSMetrics(ctx, opts.MountPoint); err == nil {
		rep.APFS = apfs
	}
	if swap, err := opts.Volumes.GetSwapUsage(ctx); err == nil {
		rep.Swap = swap
	}
	if vols, err := opts.Volumes.GetMountedVolumes(ctx); err == nil {
		rep.Volumes = vols
	}

	rep.SMART = macos.QuerySMART(ctx, opts.Runner, "/dev/disk0")

	if snaps, err := macos.QueryLocalSnapshots(ctx, opts.Runner, opts.MountPoint); err == nil {
		rep.Snapshots = snaps
	}
	snapThresh := opts.Config.SnapshotWarnThreshold
	if snapThresh <= 0 {
		snapThresh = defaultSnapshotThresh
	}
	if rep.Snapshots.Count >= snapThresh {
		rep.SnapshotWarning = true
		rep.SnapshotThinHint = snapshotThinHintCmd
	}

	rep.Watchlist = measureWatchlist(opts.HomeDir, opts.Config.WatchlistPaths)

	oversizedMB := opts.Config.OversizedLogMB
	if oversizedMB <= 0 {
		oversizedMB = defaultOversizedLogMB
	}
	rep.OversizedLogs = findOversizedLogs(opts.HomeDir, uint64(oversizedMB)*1_000_000)

	candidates := collectTopCandidates(opts.HomeDir, opts.ScanPath)
	rep.TopDirs = measureEntriesConcurrent(ctx, candidates, opts.TopN)

	return rep, nil
}

func expandWithHome(home, p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" {
		if home != "" {
			return filepath.Clean(home)
		}
		return config.ExpandPath(p)
	}
	if strings.HasPrefix(p, "~/") && home != "" {
		return filepath.Clean(filepath.Join(home, p[2:]))
	}
	return config.ExpandPath(p)
}

func measureWatchlist(home string, paths []string) []PathEntry {
	out := make([]PathEntry, 0, len(paths))
	for _, raw := range paths {
		p := expandWithHome(home, raw)
		if p == "" {
			continue
		}
		entry := PathEntry{Path: p}
		if _, err := os.Lstat(p); err != nil {
			entry.Exists = false
			entry.Human = types.FormatBytesDecimal(0)
			if !os.IsNotExist(err) {
				entry.Note = err.Error()
			}
			out = append(out, entry)
			continue
		}
		sz, err := safety.PathSizeBytes(p)
		entry.Exists = true
		entry.Bytes = sz
		entry.Human = types.FormatBytesDecimal(sz)
		if err != nil {
			entry.Note = err.Error()
		}
		out = append(out, entry)
	}
	return out
}

func findOversizedLogs(home string, minBytes uint64) []PathEntry {
	if home == "" {
		return nil
	}
	pattern := filepath.Join(home, ".gemini", "*", "brain", "*", ".system_generated", "tasks", "task-*.log")
	matches, err := filepath.Glob(pattern)
	if err != nil || len(matches) == 0 {
		return nil
	}
	var out []PathEntry
	for _, p := range matches {
		fi, err := os.Lstat(p)
		if err != nil || fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			continue
		}
		sz, err := safety.PathSizeBytes(p)
		if err != nil || sz < minBytes {
			continue
		}
		out = append(out, PathEntry{
			Path:   p,
			Bytes:  sz,
			Human:  types.FormatBytesDecimal(sz),
			Exists: true,
		})
	}
	sortEntriesDesc(out)
	return out
}

func collectTopCandidates(home, scanPath string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(p string) {
		c := filepath.Clean(p)
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}

	if strings.TrimSpace(scanPath) != "" {
		target := expandWithHome(home, scanPath)
		entries, err := os.ReadDir(target)
		if err != nil {
			return nil
		}
		for _, e := range entries {
			if e.Type()&os.ModeSymlink != 0 {
				continue
			}
			add(filepath.Join(target, e.Name()))
		}
		return out
	}

	if home == "" {
		return nil
	}

	// Depth-2 directories under HomeDir.
	topEntries, err := os.ReadDir(home)
	if err == nil {
		for _, e1 := range topEntries {
			if !e1.IsDir() || e1.Type()&os.ModeSymlink != 0 {
				continue
			}
			dir1 := filepath.Join(home, e1.Name())
			subEntries, err := os.ReadDir(dir1)
			if err != nil {
				continue
			}
			for _, e2 := range subEntries {
				if !e2.IsDir() || e2.Type()&os.ModeSymlink != 0 {
					continue
				}
				add(filepath.Join(dir1, e2.Name()))
			}
		}
	}

	// Depth-1 directories under HomeDir/Library/Application Support.
	appSup := filepath.Join(home, "Library", "Application Support")
	if entries, err := os.ReadDir(appSup); err == nil {
		for _, e := range entries {
			if !e.IsDir() || e.Type()&os.ModeSymlink != 0 {
				continue
			}
			add(filepath.Join(appSup, e.Name()))
		}
	}

	return out
}

func measureEntriesConcurrent(ctx context.Context, paths []string, topN int) []PathEntry {
	if len(paths) == 0 {
		return nil
	}
	workers := runtime.NumCPU()
	if workers < 4 {
		workers = 4
	}
	if workers > 8 {
		workers = 8
	}
	if workers > len(paths) {
		workers = len(paths)
	}

	// Index jobs so each worker writes a distinct slot (race-free without mutex).
	type indexedJob struct {
		idx  int
		path string
	}
	ijobs := make(chan indexedJob, len(paths))
	results := make([]PathEntry, len(paths))
	var wg sync.WaitGroup

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range ijobs {
				select {
				case <-ctx.Done():
					return
				default:
				}
				sz, err := safety.PathSizeBytes(j.path)
				entry := PathEntry{
					Path:   j.path,
					Bytes:  sz,
					Human:  types.FormatBytesDecimal(sz),
					Exists: err == nil,
				}
				if err != nil {
					entry.Note = err.Error()
				}
				results[j.idx] = entry
			}
		}()
	}

	for i, p := range paths {
		ijobs <- indexedJob{idx: i, path: p}
	}
	close(ijobs)
	wg.Wait()

	filtered := make([]PathEntry, 0, len(results))
	for _, r := range results {
		if r.Path != "" && r.Exists {
			filtered = append(filtered, r)
		}
	}
	sortEntriesDesc(filtered)
	if topN > 0 && len(filtered) > topN {
		filtered = filtered[:topN]
	}
	return filtered
}

func sortEntriesDesc(entries []PathEntry) {
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Bytes != entries[j].Bytes {
			return entries[i].Bytes > entries[j].Bytes
		}
		return entries[i].Path < entries[j].Path
	})
}
