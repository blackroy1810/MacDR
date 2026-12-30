package safety

import (
	"bytes"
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
	OwnerTokens           []string   `json:"owner_tokens,omitempty"`
	RequiresSudo          bool       `json:"requires_sudo,omitempty"`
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
	UseNativeTrash       bool
	AllowSudo            bool
	SudoRunner           func(args ...string) error
	ProcessChecker       ProcessChecker
	ExtraBlockedPrefixes []string
	Now                  func() time.Time
}

// NewGate constructs a Gate bound to the resolved user's home and ~/.Trash directories.
func NewGate(dryRun bool) (*Gate, error) {
	home, err := config.ResolveUserHome()
	if err != nil {
		return nil, fmt.Errorf("resolve home directory: %w", err)
	}
	home = filepath.Clean(home)
	return &Gate{
		DryRun:         dryRun,
		HomeDir:        home,
		TrashDir:       filepath.Join(home, ".Trash"),
		UseNativeTrash: os.Geteuid() != 0,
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
		"/":                                 true,
		"/System":                           true,
		"/usr":                              true,
		"/usr/local":                        true,
		"/usr/local/bin":                    true,
		"/usr/local/sbin":                   true,
		"/usr/local/lib":                    true,
		"/usr/local/share":                  true,
		"/usr/local/include":                true,
		"/usr/local/opt":                    true,
		"/usr/local/Cellar":                 true,
		"/opt":                              true,
		"/opt/homebrew":                     true,
		"/opt/homebrew/bin":                 true,
		"/opt/homebrew/sbin":                true,
		"/opt/homebrew/lib":                 true,
		"/opt/homebrew/share":               true,
		"/opt/homebrew/opt":                 true,
		"/opt/homebrew/Cellar":              true,
		"/bin":                              true,
		"/sbin":                             true,
		"/etc":                              true,
		"/var":                              true,
		"/tmp":                              true,
		"/private":                          true,
		"/private/var":                      true,
		"/private/etc":                      true,
		"/private/tmp":                      true,
		"/private/var/db":                   true,
		"/Library":                          true,
		"/Library/Application Support":      true,
		"/Library/Caches":                   true,
		"/Library/Preferences":              true,
		"/Library/LaunchAgents":             true,
		"/Library/LaunchDaemons":            true,
		"/Library/Audio":                    true,
		"/Library/Audio/Plug-Ins":           true,
		"/Library/Audio/Plug-Ins/Components": true,
		"/Library/Audio/Plug-Ins/VST":       true,
		"/Library/Audio/Plug-Ins/VST3":      true,
		"/Library/Audio/Plug-Ins/HAL":       true,
		"/Library/Audio/Plug-Ins/MAS":       true,
		"/Library/Frameworks":               true,
		"/Library/Extensions":               true,
		"/Library/SystemExtensions":         true,
		"/Library/PrivilegedHelperTools":    true,
		"/Library/Developer":                true,
		"/Library/ScriptingAdditions":       true,
		"/Library/Input Methods":            true,
		"/Library/QuickLook":                true,
		"/Library/Screen Savers":            true,
		"/Library/Services":                 true,
		"/Library/PreferencePanes":          true,
		"/Library/Internet Plug-Ins":        true,
		"/Applications":                     true,
		"/Applications/Utilities":           true,
		"/Users":                            true,
		"/Users/Shared":                     true,
		"/Volumes":                          true,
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
			"Applications",
			"Library",
			"Library/Application Support",
			"Library/Caches",
			"Library/Containers",
			"Library/Group Containers",
			"Library/Preferences",
			"Library/Saved Application State",
			"Library/HTTPStorages",
			"Library/WebKit",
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

	isSymlink := info.Mode()&os.ModeSymlink != 0

	// Fail-closed ownership check for non-home directories (enforced even in dry-run).
	if info.IsDir() && !isSymlink && !strings.HasSuffix(strings.ToLower(clean), ".app") && !isInsideHome(clean, g.HomeDir) {
		parent := filepath.Dir(clean)
		grandparent := filepath.Dir(parent)
		owned := matchesOwnerToken(clean, item.OwnerTokens) ||
			(filepath.Base(grandparent) == "Application Support" && matchesOwnerToken(parent, item.OwnerTokens))
		if !owned {
			res.Status = ActionError
			res.Message = "safety: refusing to remove non-home directory without matching OwnerTokens: " + clean
			return res
		}
	}

	// Lightweight TOCTOU parent directory verification (must not be a symlink; track Dev/Ino).
	parentDir := filepath.Dir(clean)
	parentDev, parentIno, perr := statParentIdentity(parentDir)
	if perr != nil {
		res.Status = ActionError
		res.Message = perr.Error()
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

	// Re-verify parent directory identity immediately before live mutation.
	nowDev, nowIno, perr2 := statParentIdentity(parentDir)
	if perr2 != nil {
		res.Status = ActionError
		res.Message = perr2.Error()
		return res
	}
	if nowDev != parentDev || nowIno != parentIno {
		res.Status = ActionError
		res.Message = "safety: parent directory identity changed before mutation (TOCTOU guard): " + parentDir
		return res
	}

	useSudo := item.RequiresSudo && g.AllowSudo && os.Geteuid() != 0
	switch mode {
	case ModeDirect:
		if useSudo {
			var serr error
			if isSymlink {
				serr = g.runSudo("/bin/rm", "-f", "--", clean)
			} else {
				serr = g.runSudo("/bin/rm", "-rf", "--", clean)
			}
			if serr != nil {
				res.Status = ActionError
				res.Message = fmt.Sprintf("sudo direct delete failed: %v", serr)
				return res
			}
			res.Status = ActionDeleted
			res.Message = "deleted permanently (sudo)"
			return res
		}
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
		if useSudo {
			dst, err := g.resolveTrashDestination(clean)
			if err != nil {
				res.Status = ActionError
				res.Message = fmt.Sprintf("move to trash failed: %v", err)
				return res
			}
			if err := g.runSudo("/bin/mv", "--", clean, dst); err != nil {
				res.Status = ActionError
				res.Message = fmt.Sprintf("sudo move to trash failed: %v", err)
				return res
			}
			res.Destination = dst
			res.Status = ActionTrashed
			res.Message = fmt.Sprintf("moved to trash (sudo): %s", dst)
			return res
		}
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

func (g *Gate) runSudo(args ...string) error {
	if g.SudoRunner != nil {
		return g.SudoRunner(args...)
	}
	sudoArgs := make([]string, 0, len(args)+1)
	sudoArgs = append(sudoArgs, "-n")
	sudoArgs = append(sudoArgs, args...)
	cmd := exec.Command("/usr/bin/sudo", sudoArgs...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("%v: %s", err, msg)
		}
		return err
	}
	return nil
}

func (g *Gate) resolveTrashDestination(clean string) (string, error) {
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
	return dst, nil
}

func (g *Gate) moveToTrash(clean string) (string, error) {
	if g.UseNativeTrash {
		if dst, err := trashItemNative(clean); err == nil && dst != "" {
			return dst, nil
		}
	}
	dst, err := g.resolveTrashDestination(clean)
	if err != nil {
		return "", err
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

func statParentIdentity(parentDir string) (dev uint64, ino uint64, err error) {
	fi, lerr := os.Lstat(parentDir)
	if lerr != nil {
		return 0, 0, fmt.Errorf("safety: parent directory lstat failed for %s: %w", parentDir, lerr)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return 0, 0, fmt.Errorf("safety: refusing mutation under symlink parent directory: %s", parentDir)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, fmt.Errorf("safety: unable to inspect parent directory inode for %s", parentDir)
	}
	return uint64(st.Dev), uint64(st.Ino), nil
}

func isInsideHome(clean, homeDir string) bool {
	if strings.TrimSpace(homeDir) == "" {
		return false
	}
	ch := filepath.Clean(homeDir)
	if clean == ch || strings.HasPrefix(clean, ch+string(os.PathSeparator)) {
		return true
	}
	resolvedHome, err := filepath.EvalSymlinks(ch)
	if err != nil {
		return false
	}
	rh := filepath.Clean(resolvedHome)
	if clean == rh || strings.HasPrefix(clean, rh+string(os.PathSeparator)) {
		return true
	}
	if resolvedParent, perr := filepath.EvalSymlinks(filepath.Dir(clean)); perr == nil {
		rc := filepath.Join(filepath.Clean(resolvedParent), filepath.Base(clean))
		if rc == rh || strings.HasPrefix(rc, rh+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

func matchesOwnerToken(clean string, ownerTokens []string) bool {
	if len(ownerTokens) == 0 {
		return false
	}
	base := strings.ToLower(strings.TrimSpace(filepath.Base(clean)))
	if base == "" {
		return false
	}
	baseSegs := splitMatchSegments(base)
	baseCompact := compactAlnum(base)

	for _, raw := range ownerTokens {
		tok := strings.ToLower(strings.TrimSpace(raw))
		if len(tok) < 3 {
			continue
		}
		if base == tok {
			return true
		}
		// Require length >= 4 for prefix/segment/compact matching to avoid short generic tokens (e.g. "Pro", "Mac").
		if len(tok) < 4 {
			continue
		}
		if strings.HasPrefix(base, tok+".") ||
			strings.HasPrefix(base, tok+"-") ||
			strings.HasPrefix(base, tok+"_") ||
			strings.HasPrefix(base, tok+" ") {
			return true
		}
		for _, seg := range baseSegs {
			if seg == tok {
				return true
			}
		}
		tokCompact := compactAlnum(tok)
		if len(baseCompact) >= 4 && len(tokCompact) >= 4 && baseCompact == tokCompact {
			return true
		}
	}
	return false
}

func splitMatchSegments(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == '.' || r == '-' || r == '_' || r == ' '
	})
}

func compactAlnum(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}
