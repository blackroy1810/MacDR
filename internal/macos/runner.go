package macos

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// CmdResult holds captured stdout, stderr, and exit code from a command invocation.
type CmdResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// Runner abstracts external macOS command execution so all domain packages are 100% unit-testable.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (CmdResult, error)
	LookPath(name string) (string, error)
}

// ExecRunner executes real system binaries with macOS Homebrew and sbin paths included.
type ExecRunner struct {
	Timeout time.Duration
}

var extraSearchDirs = []string{
	"/opt/homebrew/bin",
	"/opt/homebrew/sbin",
	"/usr/local/bin",
	"/usr/bin",
	"/bin",
	"/usr/sbin",
	"/sbin",
}

// LookPath resolves a binary name using PATH plus standard macOS / Homebrew directories.
func (ExecRunner) LookPath(name string) (string, error) {
	if strings.Contains(name, "/") {
		if info, err := os.Stat(name); err == nil && !info.IsDir() {
			return name, nil
		}
		return "", exec.ErrNotFound
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	for _, dir := range extraSearchDirs {
		cand := filepath.Join(dir, name)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand, nil
		}
	}
	return "", exec.ErrNotFound
}

// Run executes a command with context cancellation, default timeout, and captures stdout/stderr separately.
func (r ExecRunner) Run(ctx context.Context, name string, args ...string) (CmdResult, error) {
	bin, err := r.LookPath(name)
	if err != nil {
		return CmdResult{ExitCode: -1}, err
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		timeout := r.defaultTimeoutFor(name)
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	res := CmdResult{
		Stdout: stdout.String(),
		Stderr: stderr.String(),
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		} else {
			res.ExitCode = -1
		}
		return res, err
	}
	return res, nil
}

func (r ExecRunner) defaultTimeoutFor(name string) time.Duration {
	if r.Timeout > 0 {
		return r.Timeout
	}
	base := filepath.Base(name)
	switch base {
	case "brew", "conda", "sudo", "pip", "pip3", "npm":
		return 5 * time.Minute
	default:
		return 30 * time.Second
	}
}
