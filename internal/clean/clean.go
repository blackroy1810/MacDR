package clean

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"macdr/internal/config"
	"macdr/internal/macos"
	"macdr/internal/safety"
	"macdr/internal/types"
)

const (
	defaultMountPoint     = "/System/Volumes/Data"
	defaultOversizedLogMB = 50
	defaultStaleDays      = 30
	defaultSnapshotThresh = 3
	trashWarnBytes        = 1_000_000_000 // 1 GB decimal
)

var (
	staleArtifactKinds = []string{"node_modules", ".venv", "target", "dist", ".next"}
	sourceSkipDirs     = map[string]bool{
		".git":         true,
		"node_modules": true,
		".venv":        true,
		"venv":         true,
		"target":       true,
		"dist":         true,
		".next":        true,
		"build":        true,
		"__pycache__":  true,
	}
)

// Options configures a tiered cleanup run.
type Options struct {
	DryRun          bool
	IncludeProjects bool
	IncludeGoCache  bool
	IncludeUVCache  bool
	Yes             bool
	StaleDays       int
	HomeDir         string
	Config          config.Config
	Runner          macos.Runner
	Volumes         macos.VolumeStatsProvider
	Gate            *safety.Gate
	ConfirmFn       func(prompt string) bool
	Now             func() time.Time
	HasRootOwnedFn  func(dir string) (bool, error)
}

// CmdCleanResult captures the outcome of a Tier-1 package manager cleanup command.
type CmdCleanResult struct {
	Tool    string `json:"tool"`
	Command string `json:"command"`
	Status  string `json:"status"` // dry_run | cleaned | skipped | warn | error
	Message string `json:"message,omitempty"`
}

// ProjectArtifact represents a detected stale project build artifact and its mutation result.
type ProjectArtifact struct {
	ProjectDir   string                 `json:"project_dir"`
	ArtifactPath string                 `json:"artifact_path"`
	Kind         string                 `json:"kind"`
	Bytes        uint64                 `json:"bytes"`
	InactiveDays int                    `json:"inactive_days"`
	Result       *safety.MutationResult `json:"result,omitempty"`
}

// AdvisoryItem reports a large read-only cache/VM path that macdr never deletes automatically.
type AdvisoryItem struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Bytes uint64 `json:"bytes"`
	Hint  string `json:"hint"`
}

// AlertItem represents a post-clean smart alert.
type AlertItem struct {
	Level   types.Status `json:"level"`
	Title   string       `json:"title"`
	Message string       `json:"message"`
	Hint    string       `json:"hint,omitempty"`
}

// Report summarizes before/after APFS capacity, Tier 1/2/3 actions, advisories, and smart alerts.
type Report struct {
	BeforeAPFS          *macos.VolumeMetrics    `json:"before_apfs,omitempty"`
	AfterAPFS           *macos.VolumeMetrics    `json:"after_apfs,omitempty"`
	PackageManagers     []CmdCleanResult        `json:"package_managers,omitempty"`
	Mutations           []safety.MutationResult `json:"mutations,omitempty"`
	ProjectArtifacts    []ProjectArtifact       `json:"project_artifacts,omitempty"`
	Advisories          []AdvisoryItem          `json:"advisories,omitempty"`
	SmartAlerts         []AlertItem             `json:"smart_alerts,omitempty"`
	TotalReclaimedBytes uint64                  `json:"total_reclaimed_bytes"`
}

// Run executes Tier 1, Tier 2, optional Tier 3 cleanups, advisory scans, and post-clean smart alerts.
func Run(ctx context.Context, opts Options) (Report, error) {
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
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.HasRootOwnedFn == nil {
		opts.HasRootOwnedFn = hasRootOwnedEntry
	}

	var gate safety.Gate
	if opts.Gate != nil {
		gate = *opts.Gate
		if opts.DryRun {
			gate.DryRun = true
		}
		if gate.HomeDir == "" {
			gate.HomeDir = opts.HomeDir
		}
	} else {
		gate = safety.Gate{
			DryRun:         opts.DryRun,
			HomeDir:        opts.HomeDir,
			TrashDir:       filepath.Join(opts.HomeDir, ".Trash"),
			UseNativeTrash: os.Geteuid() != 0 && isRealUserHome(opts.HomeDir),
			ProcessChecker: safety.PgrepChecker{},
			Now:            opts.Now,
		}
	}
	effectiveDryRun := gate.DryRun || opts.DryRun

	var rep Report

	if before, err := opts.Volumes.GetAPFSMetrics(ctx, defaultMountPoint); err == nil {
		b := before
		rep.BeforeAPFS = &b
	}

	// Tier 1: package managers.
	rep.PackageManagers = runTier1(ctx, opts, effectiveDryRun)

	// Tier 2: AI & desktop caches (strictly via safety.Gate).
	oversizedMB := opts.Config.OversizedLogMB
	if oversizedMB <= 0 {
		oversizedMB = defaultOversizedLogMB
	}
	rep.Mutations = runTier2(opts.HomeDir, uint64(oversizedMB)*1_000_000, &gate)
	rep.Advisories = scanAdvisories(opts.HomeDir)

	// Tier 3: stale project build artifacts.
	if opts.IncludeProjects {
		staleDays := opts.StaleDays
		if staleDays <= 0 {
			staleDays = opts.Config.StaleProjectDays
		}
		if staleDays <= 0 {
			staleDays = defaultStaleDays
		}
		rep.ProjectArtifacts = runTier3(ctx, opts, staleDays, &gate, effectiveDryRun)
	}

	for _, m := range rep.Mutations {
		if m.Status == safety.ActionDeleted || m.Status == safety.ActionTrashed || m.Status == safety.ActionDryRun {
			rep.TotalReclaimedBytes += m.Bytes
		}
	}
	for _, pa := range rep.ProjectArtifacts {
		if pa.Result != nil && (pa.Result.Status == safety.ActionDeleted || pa.Result.Status == safety.ActionTrashed || pa.Result.Status == safety.ActionDryRun) {
			rep.TotalReclaimedBytes += pa.Result.Bytes
		}
	}

	if after, err := opts.Volumes.GetAPFSMetrics(ctx, defaultMountPoint); err == nil {
		a := after
		rep.AfterAPFS = &a
	}

	rep.SmartAlerts = buildSmartAlerts(ctx, opts)
	return rep, nil
}

func runTier1(ctx context.Context, opts Options, dryRun bool) []CmdCleanResult {
	var out []CmdCleanResult

	runSimple := func(tool string, bin string, args ...string) {
		cmdStr := tool + " " + strings.Join(args, " ")
		if _, err := opts.Runner.LookPath(bin); err != nil {
			out = append(out, CmdCleanResult{
				Tool:    tool,
				Command: cmdStr,
				Status:  "skipped",
				Message: "not installed",
			})
			return
		}
		if dryRun {
			out = append(out, CmdCleanResult{
				Tool:    tool,
				Command: cmdStr,
				Status:  "dry_run",
				Message: "dry-run: command not executed",
			})
			return
		}
		res, err := opts.Runner.Run(ctx, bin, args...)
		if err != nil {
			msg := strings.TrimSpace(res.Stderr)
			if msg == "" {
				msg = err.Error()
			}
			out = append(out, CmdCleanResult{
				Tool:    tool,
				Command: cmdStr,
				Status:  "error",
				Message: msg,
			})
			return
		}
		out = append(out, CmdCleanResult{
			Tool:    tool,
			Command: cmdStr,
			Status:  "cleaned",
			Message: firstLine(res.Stdout, "cleaned"),
		})
	}

	runSimple("brew", "brew", "cleanup", "--prune=all", "-s")
	runSimple("conda", "conda", "clean", "--all", "-y")

	// pip with fallback to pip3.
	if _, err := opts.Runner.LookPath("pip"); err == nil {
		runSimple("pip", "pip", "cache", "purge")
	} else if _, err := opts.Runner.LookPath("pip3"); err == nil {
		runSimple("pip3", "pip3", "cache", "purge")
	} else {
		out = append(out, CmdCleanResult{
			Tool:    "pip",
			Command: "pip cache purge",
			Status:  "skipped",
			Message: "neither pip nor pip3 installed",
		})
	}

	// npm with root-owned safety scan of ~/.npm before running.
	if _, err := opts.Runner.LookPath("npm"); err != nil {
		out = append(out, CmdCleanResult{
			Tool:    "npm",
			Command: "npm cache clean --force",
			Status:  "skipped",
			Message: "not installed",
		})
	} else {
		npmDir := filepath.Join(opts.HomeDir, ".npm")
		hasRoot, scanErr := opts.HasRootOwnedFn(npmDir)
		if scanErr != nil {
			out = append(out, CmdCleanResult{
				Tool:    "npm",
				Command: "npm cache clean --force",
				Status:  "warn",
				Message: fmt.Sprintf("unable to inspect %s ownership: %v", npmDir, scanErr),
			})
		} else if hasRoot {
			out = append(out, CmdCleanResult{
				Tool:    "npm",
				Command: "npm cache clean --force",
				Status:  "warn",
				Message: `root-owned entry detected in ~/.npm; run: sudo chown -R "$(id -u):$(id -g)" "$HOME/.npm"`,
			})
		} else {
			runSimple("npm", "npm", "cache", "clean", "--force")
		}
	}

	if opts.IncludeGoCache {
		runSimple("go", "go", "clean", "-cache")
	}
	if opts.IncludeUVCache {
		runSimple("uv", "uv", "cache", "prune")
	}

	return out
}

func runTier2(home string, minLogBytes uint64, gate *safety.Gate) []safety.MutationResult {
	var items []safety.MutationItem

	items = append(items, safety.MutationItem{
		Path:     filepath.Join(home, "Library", "Caches", "com.todesktop.230313mzl4w4u92.ShipIt"),
		Mode:     safety.ModeDirect,
		Category: "cursor_shipit",
		Reason:   "Cursor ShipIt updater cache",
	})

	codexMatches, _ := filepath.Glob(filepath.Join(home, ".cache", "codex-runtimes", "codex-runtime-install-*"))
	sort.Strings(codexMatches)
	for _, p := range codexMatches {
		items = append(items, safety.MutationItem{
			Path:     p,
			Mode:     safety.ModeDirect,
			Category: "codex_temp_install",
			Reason:   "Codex temporary runtime install directory",
		})
	}

	logMatches, _ := filepath.Glob(filepath.Join(home, ".gemini", "*", "brain", "*", ".system_generated", "tasks", "task-*.log"))
	sort.Strings(logMatches)
	for _, p := range logMatches {
		fi, err := os.Lstat(p)
		if err != nil || fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			continue
		}
		sz, err := safety.PathSizeBytes(p)
		if err != nil || sz < minLogBytes {
			continue
		}
		items = append(items, safety.MutationItem{
			Path:     p,
			Mode:     safety.ModeDirect,
			Category: "oversized_task_log",
			Reason:   fmt.Sprintf("Gemini task log >= %s", types.FormatBytesDecimal(minLogBytes)),
		})
	}

	for _, sub := range []string{"Cache", "Code Cache"} {
		items = append(items, safety.MutationItem{
			Path:                  filepath.Join(home, "Library", "Application Support", "Claude", sub),
			Mode:                  safety.ModeDirect,
			Category:              "claude_cache",
			Reason:                "Claude Desktop " + sub,
			RequireProcessStopped: "Claude",
		})
	}

	var results []safety.MutationResult
	for _, item := range items {
		res := gate.Execute(item)
		if res.Status == safety.ActionSkipped && res.Message == "path does not exist" {
			continue
		}
		results = append(results, res)
	}
	return results
}

func scanAdvisories(home string) []AdvisoryItem {
	type spec struct {
		name string
		path string
		hint string
	}
	specs := []spec{
		{
			name: "Claude VM Bundles",
			path: filepath.Join(home, "Library", "Application Support", "Claude", "vm_bundles"),
			hint: "read-only advisory: review inside Claude Desktop (may regenerate after updates); exclude from Time Machine",
		},
		{
			name: "Claude Code VM",
			path: filepath.Join(home, "Library", "Application Support", "Claude", "claude-code-vm"),
			hint: "read-only advisory: large VM image; exclude from Time Machine",
		},
		{
			name: "Playwright Browsers",
			path: filepath.Join(home, "Library", "Caches", "ms-playwright"),
			hint: "read-only advisory: reinstallable browser binaries (remove only if unused)",
		},
	}

	recordings, _ := filepath.Glob(filepath.Join(home, ".gemini", "*", "browser_recordings"))
	sort.Strings(recordings)
	for _, rec := range recordings {
		specs = append(specs, spec{
			name: "Gemini Browser Recordings",
			path: rec,
			hint: "read-only advisory: review and prune old recordings manually; exclude from Time Machine",
		})
	}

	var out []AdvisoryItem
	for _, s := range specs {
		if _, err := os.Lstat(s.path); err != nil {
			continue
		}
		sz, _ := safety.PathSizeBytes(s.path)
		out = append(out, AdvisoryItem{
			Name:  s.name,
			Path:  s.path,
			Bytes: sz,
			Hint:  s.hint,
		})
	}
	return out
}

func runTier3(ctx context.Context, opts Options, staleDays int, gate *safety.Gate, dryRun bool) []ProjectArtifact {
	now := opts.Now()
	var out []ProjectArtifact

	for _, rawRoot := range opts.Config.ProjectRoots {
		root := expandWithHome(opts.HomeDir, rawRoot)
		if root == "" {
			continue
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || e.Type()&os.ModeSymlink != 0 || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			projDir := filepath.Join(root, e.Name())
			latestMod := latestSourceModTime(projDir)
			inactiveDays := int(now.Sub(latestMod).Hours() / 24)
			if inactiveDays < staleDays {
				continue
			}

			for _, kind := range staleArtifactKinds {
				artPath := filepath.Join(projDir, kind)
				if _, err := os.Lstat(artPath); err != nil {
					continue
				}
				if !hasProjectMarker(projDir, artPath, kind) {
					continue
				}
				if isGitTrackedArtifact(ctx, opts.Runner, projDir, kind) {
					continue
				}
				sz, _ := safety.PathSizeBytes(artPath)
				pa := ProjectArtifact{
					ProjectDir:   projDir,
					ArtifactPath: artPath,
					Kind:         kind,
					Bytes:        sz,
					InactiveDays: inactiveDays,
				}
				item := safety.MutationItem{
					Path:     artPath,
					Mode:     safety.ModeDirect,
					Category: "stale_project_artifact",
					Reason:   fmt.Sprintf("inactive %d days (threshold: %d)", inactiveDays, staleDays),
				}
				if dryRun {
					res := gate.Execute(item)
					pa.Result = &res
					out = append(out, pa)
					continue
				}
				confirmed := opts.Yes
				if !confirmed && opts.ConfirmFn != nil {
					prompt := fmt.Sprintf("Delete stale %s (%s, inactive %dd)?", artPath, types.FormatBytesDecimal(sz), inactiveDays)
					confirmed = opts.ConfirmFn(prompt)
				}
				if !confirmed {
					res := safety.MutationResult{
						Path:     artPath,
						Mode:     safety.ModeDirect,
						Category: item.Category,
						Bytes:    sz,
						Status:   safety.ActionSkipped,
						Message:  "user declined confirmation",
					}
					pa.Result = &res
					out = append(out, pa)
					continue
				}
				res := gate.Execute(item)
				pa.Result = &res
				out = append(out, pa)
			}
		}
	}
	return out
}

func latestSourceModTime(projDir string) time.Time {
	var latest time.Time
	if fi, err := os.Stat(projDir); err == nil {
		latest = fi.ModTime()
	}
	_ = filepath.WalkDir(projDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != projDir && sourceSkipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		if fi.ModTime().After(latest) {
			latest = fi.ModTime()
		}
		return nil
	})
	return latest
}

func buildSmartAlerts(ctx context.Context, opts Options) []AlertItem {
	var alerts []AlertItem

	thresh := opts.Config.SnapshotWarnThreshold
	if thresh <= 0 {
		thresh = defaultSnapshotThresh
	}
	if snaps, err := macos.QueryLocalSnapshots(ctx, opts.Runner, defaultMountPoint); err == nil && snaps.Count >= thresh {
		alerts = append(alerts, AlertItem{
			Level:   types.StatusWarn,
			Title:   "Local APFS Snapshots",
			Message: fmt.Sprintf("%d local Time Machine snapshots may hold onto freed space", snaps.Count),
			Hint:    "sudo tmutil thinlocalsnapshots /System/Volumes/Data 50000000000 4",
		})
	}

	trashDir := filepath.Join(opts.HomeDir, ".Trash")
	if _, err := os.Lstat(trashDir); err == nil {
		if sz, err := safety.PathSizeBytes(trashDir); err == nil && sz >= trashWarnBytes {
			alerts = append(alerts, AlertItem{
				Level:   types.StatusWarn,
				Title:   "Large Trash Directory",
				Message: fmt.Sprintf("~/.Trash currently occupies %s", types.FormatBytesDecimal(sz)),
				Hint:    "Empty Trash in Finder to release physical APFS blocks",
			})
		}
	}

	vmBundles := filepath.Join(opts.HomeDir, "Library", "Application Support", "Claude", "vm_bundles")
	if _, err := os.Lstat(vmBundles); err == nil {
		sz, _ := safety.PathSizeBytes(vmBundles)
		alerts = append(alerts, AlertItem{
			Level:   types.StatusWarn,
			Title:   "Claude vm_bundles Present",
			Message: fmt.Sprintf("Claude/vm_bundles (%s) exists and may resurrect after app updates", types.FormatBytesDecimal(sz)),
			Hint:    "Ensure it is excluded from Time Machine backups",
		})
	}

	return alerts
}

func hasRootOwnedEntry(dir string) (bool, error) {
	if _, err := os.Lstat(dir); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	found := false
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if os.IsPermission(walkErr) {
				return nil
			}
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Uid == 0 {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found, err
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

func firstLine(s, fallback string) string {
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if t != "" {
			return t
		}
	}
	return fallback
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func hasProjectMarker(projDir, artPath, kind string) bool {
	switch kind {
	case "node_modules", "dist", ".next":
		return fileExists(filepath.Join(projDir, "package.json"))
	case "target":
		return fileExists(filepath.Join(projDir, "Cargo.toml")) ||
			fileExists(filepath.Join(projDir, "pom.xml")) ||
			fileExists(filepath.Join(projDir, "build.gradle")) ||
			fileExists(filepath.Join(projDir, "build.gradle.kts"))
	case ".venv":
		return fileExists(filepath.Join(artPath, "pyvenv.cfg")) ||
			fileExists(filepath.Join(projDir, "pyproject.toml")) ||
			fileExists(filepath.Join(projDir, "requirements.txt"))
	default:
		return false
	}
}

func isGitTrackedArtifact(ctx context.Context, runner macos.Runner, projDir, kind string) bool {
	if !fileExists(filepath.Join(projDir, ".git")) {
		return false
	}
	if _, err := runner.LookPath("git"); err != nil {
		// Fail closed if .git exists but git is unavailable.
		return true
	}
	res, err := runner.Run(ctx, "git", "-C", projDir, "ls-files", "--", kind)
	if err != nil {
		// Fail closed if git ls-files errors.
		return true
	}
	return strings.TrimSpace(res.Stdout) != ""
}

func isRealUserHome(homeDir string) bool {
	if strings.TrimSpace(homeDir) == "" {
		return false
	}
	realHome, err := config.ResolveUserHome()
	if err != nil {
		return false
	}
	return filepath.Clean(homeDir) == filepath.Clean(realHome)
}
