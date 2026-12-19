package safety

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"macdr/internal/config"
)

// DeleteMode controls how a validated path is removed.
type DeleteMode string

const (
	// ModeDirect permanently removes caches and rebuildable artifacts without filling Trash.
	ModeDirect DeleteMode = "direct"
	// ModeTrash moves user-facing apps and app data into ~/.Trash with collision-safe naming.
	ModeTrash DeleteMode = "trash"
)

// ActionStatus reports the outcome of a single mutation request.
type ActionStatus string

const (
	ActionDryRun  ActionStatus = "dry_run"
	ActionDeleted ActionStatus = "deleted"
	ActionTrashed ActionStatus = "trashed"
	ActionSkipped ActionStatus = "skipped"
	ActionError   ActionStatus = "error"
)

// ProcessChecker abstracts process liveness checks for unit testing.
type ProcessChecker interface {
	IsRunning(processName string) (bool, error)
}

// PgrepChecker checks running processes via macOS `pgrep -xq`.
type PgrepChecker struct{}

// IsRunning returns true if an exact-name process is currently running.
func (PgrepChecker) IsRunning(processName string) (bool, error) {
	if strings.TrimSpace(processName) == "" {
		return false, nil
	}
	cmd := exec.Command("/usr/bin/pgrep", "-xq", processName)
	err := cmd.Run()
	if err == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

// MutationItem describes a single requested deletion or trash relocation.
type MutationItem struct {
	Path                  string     `json:"path"`
	Mode                  DeleteMode `json:"mode"`
	Category              string     `json:"category"`
	Reason                string     `json:"reason,omitempty"`
	RequireProcessStopped string     `json:"require_process_stopped,omitempty"`
}

// MutationResult captures the deterministic result of executing or previewing a MutationItem.
type MutationResult struct {
	Path        string       `json:"path"`
	Mode        DeleteMode   `json:"mode"`
	Category    string       `json:"category"`
	Reason      string       `json:"reason,omitempty"`
	Destination string       `json:"destination,omitempty"`
	Bytes       uint64       `json:"bytes"`
	Status      ActionStatus `json:"status"`
	Message     string       `json:"message,omitempty"`
}

// Gate is the sole sanctioned mutation choke point for all file deletions in macdr.
type Gate struct {
	DryRun               bool
	HomeDir              string
	TrashDir             string
	ProcessChecker       ProcessChecker
	ExtraBlockedPrefixes []string
	Now                  func() time.Time
}

// NewGate constructs a Gate bound to the current user's home and ~/.Trash directories.
func NewGate(dryRun bool) (*Gate, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("resolve home directory: %w", err)
	}
	home = filepath.Clean(home)
	return &Gate{
		DryRun:         dryRun,
		HomeDir:        home,
		TrashDir:       filepath.Join(home, ".Trash"),
		ProcessChecker: PgrepChecker{},
		Now:            time.Now,
	}, nil
}

// ValidatePath enforces hard-blocked system/user boundaries and rejects traversal or unsafe roots.
func (g *Gate) ValidatePath(rawPath string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return "", errors.New("safety: empty path rejected")
	}

	// Reject explicit path traversal segments before cleaning.
	for _, seg := range strings.Split(trimmed, string(os.PathSeparator)) {
		if seg == ".." {
			return "", fmt.Errorf("safety: path traversal segment '..' rejected: %s", rawPath)
		}
	}

	expanded := g.expandWithHome(trimmed)
	if !filepath.IsAbs(expanded) {
		return "", fmt.Errorf("safety: relative path rejected: %s", rawPath)
	}
	clean := filepath.Clean(expanded)

	if err := g.checkBlocked(clean); err != nil {
		return "", err
	}

	// Verify resolved parent directory cannot escape via symlink into a protected subtree.
	parent := filepath.Dir(clean)
	if resolvedParent, err := filepath.EvalSymlinks(parent); err == nil {
		resolvedTarget := filepath.Join(resolvedParent, filepath.Base(clean))
		if err := g.checkBlocked(resolvedTarget); err != nil {
			return "", fmt.Errorf("safety: symlink-resolved target blocked (%s): %w", resolvedTarget, err)
		}
	}

	return clean, nil
}

func (g *Gate) expandWithHome(p string) string {
	if p == "~" {
		if g.HomeDir != "" {
			return filepath.Clean(g.HomeDir)
		}
		return config.ExpandPath(p)
	}
	if strings.HasPrefix(p, "~/") && g.HomeDir != "" {
		return filepath.Clean(filepath.Join(g.HomeDir, p[2:]))
	}
	return config.ExpandPath(p)
}

func (g *Gate) checkBlocked(clean string) error {
	exactBlocked := map[string]bool{
		"/":                             true,
		"/System":                       true,
		"/usr":                          true,
		"/bin":                          true,
		"/sbin":                         true,
		"/etc":                          true,
		"/var":                          true,
		"/tmp":                          true,
		"/private":                      true,
		"/private/var":                  true,
		"/private/etc":                  true,
		"/private/tmp":                  true,
		"/private/var/db":               true,
		"/Library":                      true,
		"/Library/Application Support":  true,
		"/Library/Caches":               true,
		"/Library/Preferences":          true,
		"/Library/LaunchAgents":         true,
		"/Library/LaunchDaemons":        true,
		"/Applications":                 true,
		"/Users":                        true,
		"/Users/Shared":                 true,
		"/Volumes":                      true,
	}

	prefixBlocked := []string{
		"/System",
		"/usr/bin",
		"/usr/sbin",
		"/usr/lib",
		"/bin",
		"/sbin",
		"/private/var/db",
		"/private/etc",
		"/etc",
	}

	if g.HomeDir != "" {
		h := filepath.Clean(g.HomeDir)
		for _, rel := range []string{
			"",
			"Library",
			"Library/Application Support",
			"Library/Caches",
			"Library/Containers",
			"Library/Group Containers",
			"Library/Preferences",
			"Library/Saved Application State",
			"Library/HTTPStorages",
			"Library/LaunchAgents",
			"Desktop",
			"Documents",
			"Downloads",
			"Pictures",
			"Movies",
			"Music",
			".Trash",
		} {
			if rel == "" {
				exactBlocked[h] = true
			} else {
				exactBlocked[filepath.Join(h, rel)] = true
			}
		}

		for _, rel := range []string{
			"Library/Keychains",
			"Library/Mobile Documents",
			"Library/Accounts",
			"Library/CloudStorage",
			".ssh",
			".gnupg",
		} {
			prefixBlocked = append(prefixBlocked, filepath.Join(h, rel))
		}
	}

	for _, extra := range g.ExtraBlockedPrefixes {
		if exp := g.expandWithHome(extra); exp != "" {
			prefixBlocked = append(prefixBlocked, filepath.Clean(exp))
		}
	}

	if exactBlocked[clean] {
		return fmt.Errorf("safety: protected root path blocked: %s", clean)
	}
	for _, pfx := range prefixBlocked {
		pfx = filepath.Clean(pfx)
		if clean == pfx || strings.HasPrefix(clean, pfx+string(os.PathSeparator)) {
			return fmt.Errorf("safety: protected subtree %s blocked: %s", pfx, clean)
		}
	}
	return nil
}

// Execute validates, checks process gates, measures size, and executes (or previews if DryRun) a mutation.
func (g *Gate) Execute(item MutationItem) MutationResult {
	mode := item.Mode
	if mode == "" {
		mode = ModeTrash
	}
	res := MutationResult{
		Path:     item.Path,
		Mode:     mode,
		Category: item.Category,
		Reason:   item.Reason,
	}

	clean, err := g.ValidatePath(item.Path)
	if err != nil {
		res.Status = ActionError
		res.Message = err.Error()
		return res
	}
	res.Path = clean

	info, err := os.Lstat(clean)
	if err != nil {
		if os.IsNotExist(err) {
			res.Status = ActionSkipped
			res.Message = "path does not exist"
			return res
		}
		res.Status = ActionError
		res.Message = fmt.Sprintf("lstat failed: %v", err)
		return res
	}

	if item.RequireProcessStopped != "" && g.ProcessChecker != nil {
		running, err := g.ProcessChecker.IsRunning(item.RequireProcessStopped)
		if err != nil {
			res.Status = ActionSkipped
			res.Message = fmt.Sprintf("process check failed for %q (%v); skipping for safety", item.RequireProcessStopped, err)
			return res
		}
		if running {
			res.Status = ActionSkipped
			res.Message = fmt.Sprintf("skipped because process %q is running", item.RequireProcessStopped)
			return res
		}
	}

	sz, _ := PathSizeBytes(clean)
	res.Bytes = sz

	if g.DryRun {
		res.Status = ActionDryRun
		res.Message = fmt.Sprintf("dry-run (%s): would reclaim %d bytes", mode, sz)
		return res
	}

	isSymlink := info.Mode()&os.ModeSymlink != 0

	switch mode {
	case ModeDirect:
		if isSymlink {
			if err := os.Remove(clean); err != nil {
				res.Status = ActionError
				res.Message = fmt.Sprintf("unlink symlink failed: %v", err)
				return res
			}
		} else {
			if err := os.RemoveAll(clean); err != nil {
				res.Status = ActionError
				res.Message = fmt.Sprintf("direct delete failed: %v", err)
				return res
			}
		}
		res.Status = ActionDeleted
		res.Message = "deleted permanently"
		return res

	case ModeTrash:
		dst, err := g.moveToTrash(clean)
		if err != nil {
			res.Status = ActionError
			res.Message = fmt.Sprintf("move to trash failed: %v", err)
			return res
		}
		res.Destination = dst
		res.Status = ActionTrashed
		res.Message = fmt.Sprintf("moved to trash: %s", dst)
		return res

	default:
		res.Status = ActionError
		res.Message = fmt.Sprintf("unsupported delete mode: %q", mode)
		return res
	}
}

func (g *Gate) moveToTrash(clean string) (string, error) {
	if strings.TrimSpace(g.TrashDir) == "" {
		return "", errors.New("trash directory is not configured")
	}
	if err := os.MkdirAll(g.TrashDir, 0o700); err != nil {
		return "", err
	}

	base := filepath.Base(clean)
	dst := filepath.Join(g.TrashDir, base)
	if _, err := os.Lstat(dst); err == nil {
		nowFn := g.Now
		if nowFn == nil {
			nowFn = time.Now
		}
		stamp := nowFn().Format("20060102-150405")
		ext := filepath.Ext(base)
		stem := strings.TrimSuffix(base, ext)
		for i := 0; i < 1000; i++ {
			var candidate string
			if i == 0 {
				candidate = fmt.Sprintf("%s-%s%s", stem, stamp, ext)
			} else {
				candidate = fmt.Sprintf("%s-%s-%d%s", stem, stamp, i, ext)
			}
			tryDst := filepath.Join(g.TrashDir, candidate)
			if _, statErr := os.Lstat(tryDst); os.IsNotExist(statErr) {
				dst = tryDst
				break
			}
		}
	}

	if err := os.Rename(clean, dst); err != nil {
		return "", err
	}
	return dst, nil
}

// PathSizeBytes computes physical allocated bytes (Blocks * 512) without following symlinks.
func PathSizeBytes(path string) (uint64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return uint64(info.Size()), nil
	}
	if !info.IsDir() {
		return allocatedBytes(info), nil
	}

	var total uint64
	_ = filepath.WalkDir(path, func(_ string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		if !fi.IsDir() {
			total += allocatedBytes(fi)
		}
		return nil
	})
	return total, nil
}

func allocatedBytes(fi os.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Blocks > 0 {
		return uint64(st.Blocks) * 512
	}
	if fi.Size() > 0 {
		return uint64(fi.Size())
	}
	return 0
}
