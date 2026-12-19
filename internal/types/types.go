package types

import (
	"fmt"
	"runtime"
	"time"
)

// SchemaVersion is the JSON output contract version for all macdr commands.
const SchemaVersion = "1.0"

// Status represents a standardized check or operation outcome.
type Status string

const (
	StatusPass Status = "PASS"
	StatusWarn Status = "WARN"
	StatusFail Status = "FAIL"
	StatusSkip Status = "SKIP"
)

// Envelope wraps every --json output with uniform metadata for scripts and AI agents.
type Envelope struct {
	SchemaVersion string   `json:"schema_version"`
	Command       string   `json:"command"`
	GeneratedAt   string   `json:"generated_at"`
	DryRun        bool     `json:"dry_run"`
	HostOS        string   `json:"host_os"`
	Data          any      `json:"data"`
	Warnings      []string `json:"warnings,omitempty"`
	Errors        []string `json:"errors,omitempty"`
}

// NewEnvelope constructs a standardized Envelope for a CLI subcommand.
func NewEnvelope(command string, dryRun bool, data any) Envelope {
	return Envelope{
		SchemaVersion: SchemaVersion,
		Command:       command,
		GeneratedAt:   time.Now().Format(time.RFC3339),
		DryRun:        dryRun,
		HostOS:        runtime.GOOS + "/" + runtime.GOARCH,
		Data:          data,
	}
}

// FormatBytesDecimal formats a byte count using decimal SI units (1000-based)
// to match macOS Finder, System Settings, and `df -H`.
func FormatBytesDecimal(b uint64) string {
	const (
		kb = 1_000
		mb = 1_000_000
		gb = 1_000_000_000
		tb = 1_000_000_000_000
	)
	switch {
	case b >= tb:
		return fmt.Sprintf("%.2f TB", float64(b)/float64(tb))
	case b >= gb:
		return fmt.Sprintf("%.2f GB", float64(b)/float64(gb))
	case b >= mb:
		return fmt.Sprintf("%.1f MB", float64(b)/float64(mb))
	case b >= kb:
		return fmt.Sprintf("%.1f KB", float64(b)/float64(kb))
	default:
		return fmt.Sprintf("%d B", b)
	}
}
