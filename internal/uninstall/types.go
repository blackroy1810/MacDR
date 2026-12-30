package uninstall

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"macdr/internal/config"
	"macdr/internal/macos"
	"macdr/internal/safety"
)

// Options configures app discovery, 5-signal planning, execution, and orphan scanning.
type Options struct {
	DryRun            bool
	Purge             bool
	SudoAuthenticated bool
	HomeDir           string
	AppDirs           []string
	SystemAppDirs     []string
	InputMethodDirs   []string
	BinDirs           []string
	SystemLibraryDir  string
	Config            config.Config
	Runner            macos.Runner
	Gate              *safety.Gate
	ProcessChecker    safety.ProcessChecker
	QuitWaitTimeout   time.Duration
	QuitPollInterval  time.Duration
}

func (o *Options) withDefaults() Options {
	out := *o
	if out.HomeDir == "" {
		if h, err := config.ResolveUserHome(); err == nil {
			out.HomeDir = filepath.Clean(h)
		}
	} else {
		out.HomeDir = filepath.Clean(out.HomeDir)
	}
	if len(out.AppDirs) == 0 {
		out.AppDirs = macos.DefaultAppDirs(out.HomeDir)
	}
	if len(out.SystemAppDirs) == 0 {
		out.SystemAppDirs = macos.DefaultSystemAppDirs()
	}
	if len(out.BinDirs) == 0 {
		out.BinDirs = []string{
			"/usr/local/bin",
			"/opt/homebrew/bin",
		}
		if out.HomeDir != "" {
			out.BinDirs = append(out.BinDirs, filepath.Join(out.HomeDir, ".local", "bin"))
		}
	}
	if out.SystemLibraryDir == "" {
		out.SystemLibraryDir = "/Library"
	} else {
		out.SystemLibraryDir = filepath.Clean(out.SystemLibraryDir)
	}
	if len(out.InputMethodDirs) == 0 {
		out.InputMethodDirs = macos.DefaultInputMethodDirs(out.SystemLibraryDir, out.HomeDir)
	}
	if out.Runner == nil {
		out.Runner = macos.ExecRunner{}
	}
	if out.ProcessChecker == nil {
		if out.Gate != nil && out.Gate.ProcessChecker != nil {
			out.ProcessChecker = out.Gate.ProcessChecker
		} else {
			out.ProcessChecker = safety.PgrepChecker{}
		}
	}
	if out.QuitWaitTimeout <= 0 {
		out.QuitWaitTimeout = 5 * time.Second
	}
	if out.QuitPollInterval <= 0 {
		out.QuitPollInterval = 200 * time.Millisecond
	}
	return out
}

func (o Options) makeGate(dryRun bool, extraBlocked []string) safety.Gate {
	var gate safety.Gate
	if o.Gate != nil {
		gate = *o.Gate
		if gate.HomeDir == "" {
			gate.HomeDir = o.HomeDir
		}
		if gate.TrashDir == "" && o.HomeDir != "" {
			gate.TrashDir = filepath.Join(o.HomeDir, ".Trash")
		}
		if gate.ProcessChecker == nil {
			gate.ProcessChecker = o.ProcessChecker
		}
		if gate.Now == nil {
			gate.Now = time.Now
		}
	} else {
		gate = safety.Gate{
			HomeDir:        o.HomeDir,
			TrashDir:       filepath.Join(o.HomeDir, ".Trash"),
			UseNativeTrash: os.Geteuid() != 0 && isRealUserHome(o.HomeDir),
			ProcessChecker: o.ProcessChecker,
			Now:            time.Now,
		}
	}
	gate.DryRun = gate.DryRun || dryRun
	gate.AllowSudo = gate.AllowSudo || o.SudoAuthenticated
	if len(extraBlocked) > 0 {
		merged := make([]string, 0, len(gate.ExtraBlockedPrefixes)+len(extraBlocked))
		merged = append(merged, gate.ExtraBlockedPrefixes...)
		merged = append(merged, extraBlocked...)
		gate.ExtraBlockedPrefixes = merged
	}
	return gate
}

// Artifact describes a single file, directory, symlink, or bundle discovered for removal.
type Artifact struct {
	Path         string            `json:"path"`
	Kind         string            `json:"kind"`
	Domain       string            `json:"domain"`
	Mode         safety.DeleteMode `json:"mode"`
	Bytes        uint64            `json:"bytes"`
	Selected     bool              `json:"selected"`
	RequiresSudo bool              `json:"requires_sudo,omitempty"`
	Reason       string            `json:"reason,omitempty"`
	LaunchdLabel string            `json:"launchd_label,omitempty"`
}

// ProtectedItem describes a path intentionally withheld from deletion by a safety guard.
type ProtectedItem struct {
	Path        string `json:"path"`
	GuardSource string `json:"guard_source"` // shared_guard | team_id_sibling | system_app
	Reason      string `json:"reason"`
}

// Plan holds the full 5-signal uninstallation plan for a target application.
type Plan struct {
	App            macos.AppBundle `json:"app"`
	BrewCaskToken  string          `json:"brew_cask_token,omitempty"`
	PkgReceipts    []string        `json:"pkg_receipts,omitempty"`
	TeamID         string          `json:"team_id,omitempty"`
	TeamSiblings   []string        `json:"team_siblings,omitempty"`
	RunningProcess bool            `json:"running_process"`
	Artifacts      []Artifact      `json:"artifacts"`
	Protected      []ProtectedItem `json:"protected,omitempty"`
	TotalBytes     uint64          `json:"total_bytes"`
}

// ExecReport summarizes the outcome of executing or previewing a Plan.
type ExecReport struct {
	App                 macos.AppBundle         `json:"app"`
	DryRun              bool                    `json:"dry_run"`
	Purge               bool                    `json:"purge"`
	BrewAction          string                  `json:"brew_action,omitempty"`
	BootoutActions      []string                `json:"bootout_actions,omitempty"`
	PkgForgetActions    []string                `json:"pkg_forget_actions,omitempty"`
	Mutations           []safety.MutationResult `json:"mutations,omitempty"`
	Protected           []ProtectedItem         `json:"protected,omitempty"`
	TotalReclaimedBytes uint64                  `json:"total_reclaimed_bytes"`
	Warnings            []string                `json:"warnings,omitempty"`
}

// OrphanReport captures scanned and optionally cleaned orphaned app residuals.
type OrphanReport struct {
	ScannedApps         int                     `json:"scanned_apps"`
	Orphans             []Artifact              `json:"orphans,omitempty"`
	TotalBytes          uint64                  `json:"total_bytes"`
	Mutations           []safety.MutationResult `json:"mutations,omitempty"`
	TotalReclaimedBytes uint64                  `json:"total_reclaimed_bytes"`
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

func isSubpath(child, parent string) bool {
	c := filepath.Clean(child)
	p := filepath.Clean(parent)
	if p == string(os.PathSeparator) {
		return strings.HasPrefix(c, p) && c != p
	}
	return strings.HasPrefix(c, p+string(os.PathSeparator))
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
