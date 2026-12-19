package config

import (
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// SharedGuard protects shared assets when a sibling application remains installed.
type SharedGuard struct {
	WhenAppInstalled string   `yaml:"when_app_installed" json:"when_app_installed"`
	TargetApp        string   `yaml:"target_app" json:"target_app"`
	ProtectedPaths   []string `yaml:"protected_paths" json:"protected_paths"`
	Reason           string   `yaml:"reason" json:"reason"`
}

// Config holds declarative workstation baselines and cleanup rules (zero PII in code).
type Config struct {
	ProjectRoots                  []string      `yaml:"project_roots" json:"project_roots"`
	StaleProjectDays              int           `yaml:"stale_project_days" json:"stale_project_days"`
	SnapshotWarnThreshold         int           `yaml:"snapshot_warn_threshold" json:"snapshot_warn_threshold"`
	OversizedLogMB                int           `yaml:"oversized_log_mb" json:"oversized_log_mb"`
	TelemetryBlockedHosts         []string      `yaml:"telemetry_blocked_hosts" json:"telemetry_blocked_hosts"`
	TelemetryMustAllowHosts       []string      `yaml:"telemetry_must_allow_hosts" json:"telemetry_must_allow_hosts"`
	TimeMachineRequiredExclusions []string      `yaml:"timemachine_required_exclusions" json:"timemachine_required_exclusions"`
	SpotlightRecommended          []string      `yaml:"spotlight_recommended_exclusions" json:"spotlight_recommended_exclusions"`
	WatchlistPaths                []string      `yaml:"watchlist_paths" json:"watchlist_paths"`
	SharedGuards                  []SharedGuard `yaml:"shared_guards" json:"shared_guards"`
	OrphanIgnoreNames             []string      `yaml:"orphan_ignore_names" json:"orphan_ignore_names"`
}

// DefaultConfig returns the battle-tested macOS AI developer workstation baseline.
func DefaultConfig() Config {
	return Config{
		ProjectRoots: []string{
			"~/Documents/exercises",
		},
		StaleProjectDays:      30,
		SnapshotWarnThreshold: 3,
		OversizedLogMB:        50,
		TelemetryBlockedHosts: []string{
			"play.googleapis.com",
		},
		TelemetryMustAllowHosts: []string{
			"daily-cloudcode-pa.googleapis.com",
			"oauth2.googleapis.com",
		},
		TimeMachineRequiredExclusions: []string{
			"~/Library/CloudStorage",
			"/Users/Shared/Windows.utm",
			"~/Library/Application Support/Claude/vm_bundles",
			"~/Library/Application Support/Claude/claude-code-vm",
			"~/Library/Containers/com.docker.docker",
			"~/.ollama",
			"/opt/homebrew",
			"~/miniconda3",
			"~/go",
			"~/.cache",
			"~/.npm",
			"~/.gemini/antigravity-browser-profile",
		},
		SpotlightRecommended: []string{
			"~/Library/Containers",
			"~/miniconda3",
			"~/.venv",
			"~/venv",
			"~/go",
		},
		WatchlistPaths: []string{
			"/Users/Shared/Windows.utm",
			"~/.Trash",
			"~/Library/Caches",
			"~/Downloads",
			"~/Library/Application Support/Claude/vm_bundles",
			"~/miniconda3",
			"~/go",
		},
		SharedGuards: []SharedGuard{
			{
				WhenAppInstalled: "/Applications/Logic Pro.app",
				TargetApp:        "GarageBand",
				ProtectedPaths: []string{
					"/Library/Application Support/GarageBand/Instrument Library",
					"/Library/Audio/Apple Loops",
				},
				Reason: "Logic Pro shares GarageBand foundational Instrument Library and Apple Loops",
			},
		},
		OrphanIgnoreNames: []string{
			"AddressBook", "Animoji", "AppStore", "Apple", "Audio", "Avatar",
			"Biome", "CallHistoryDB", "CallHistoryTransactions", "Caches",
			"CloudDocs", "ConfigurationProfiles", "ContactStore", "ControlCenter",
			"CoreData", "CoreParsec", "CrashReporter", "DifferentialPrivacy",
			"DiskImages", "Dock", "FaceTime", "FileProvider", "Finance",
			"FrontBoard", "GeoServices", "Google", "Homebrew", "IdentityServices",
			"JetBrains", "Knowledge", "LaunchServices", "LocationSupport",
			"MacUpdater", "MediaRemote", "Messages", "Metadata", "MobileMeAccounts",
			"MobileSync", "Mozilla", "NetworkServiceProxy", "NotificationCenter",
			"PassKit", "PrivateCloudCompute", "QuickLook", "ScreenTime",
			"Spotlight", "SyncServices", "System Preferences", "Translation",
			"Trial", "Ubiquity", "UserActivity", "Wallpapers", "WindowServer",
			"antigravity", "claude", "codex", "conda", "cursor", "go-build",
			"macdr", "mole", "ms-playwright", "node-gyp", "npm", "obsidian",
			"pip", "pnpm", "pypoetry", "typescript", "uv", "yarn",
		},
	}
}

// ConfigPath returns the active YAML configuration file path.
func ConfigPath() (string, error) {
	if env := strings.TrimSpace(os.Getenv("MACDR_CONFIG")); env != "" {
		return ExpandPath(env), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "macdr", "config.yaml"), nil
}

// Load reads config.yaml if present, falling back cleanly to DefaultConfig.
func Load() (Config, string, error) {
	cfg := DefaultConfig()
	path, err := ConfigPath()
	if err != nil {
		return cfg, "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, path, nil
		}
		return cfg, path, err
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return DefaultConfig(), path, err
	}
	applyDefaults(&cfg)
	return cfg, path, nil
}

// SaveDefaultIfMissing writes DefaultConfig to disk only if the file does not exist yet.
func SaveDefaultIfMissing() (string, bool, error) {
	path, err := ConfigPath()
	if err != nil {
		return "", false, err
	}
	if _, err := os.Stat(path); err == nil {
		return path, false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return path, false, err
	}
	cfg := DefaultConfig()
	out, err := yaml.Marshal(&cfg)
	if err != nil {
		return path, false, err
	}
	header := "# macdr workstation configuration (declarative baseline, zero PII in code)\n"
	if err := os.WriteFile(path, append([]byte(header), out...), 0o600); err != nil {
		return path, false, err
	}
	return path, true, nil
}

func applyDefaults(cfg *Config) {
	def := DefaultConfig()
	if cfg.StaleProjectDays <= 0 {
		cfg.StaleProjectDays = def.StaleProjectDays
	}
	if cfg.SnapshotWarnThreshold <= 0 {
		cfg.SnapshotWarnThreshold = def.SnapshotWarnThreshold
	}
	if cfg.OversizedLogMB <= 0 {
		cfg.OversizedLogMB = def.OversizedLogMB
	}
	if len(cfg.ProjectRoots) == 0 {
		cfg.ProjectRoots = def.ProjectRoots
	}
	if len(cfg.SharedGuards) == 0 {
		cfg.SharedGuards = def.SharedGuards
	}
	if len(cfg.OrphanIgnoreNames) == 0 {
		cfg.OrphanIgnoreNames = def.OrphanIgnoreNames
	}
}

// ExpandPath expands leading ~ to the current user's home directory and cleans the path.
func ExpandPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if p == "~" {
				return filepath.Clean(home)
			}
			return filepath.Clean(filepath.Join(home, p[2:]))
		}
	}
	return filepath.Clean(p)
}
