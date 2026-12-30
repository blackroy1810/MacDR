package macos

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"time"
)

// ErrSudoTicketNotCached is returned when password validation succeeds but
// sudoers does not cache credential tickets (e.g., timestamp_timeout=0).
var ErrSudoTicketNotCached = errors.New("sudo credential ticket not cached after authentication")

// HasSudoTicket reports whether the current process already has root privileges
// or a valid cached non-interactive sudo credential ticket.
func HasSudoTicket(ctx context.Context) bool {
	if os.Geteuid() == 0 {
		return true
	}
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(tctx, "/usr/bin/sudo", "-n", "true")
	return cmd.Run() == nil
}

// ValidateSudoPassword authenticates password via `sudo -S -p "" -v` over stdin
// without placing secrets in arguments or logs, zeroes the buffer immediately,
// and confirms a cached sudo ticket is available for subsequent `sudo -n` calls.
func ValidateSudoPassword(ctx context.Context, password []byte) error {
	if os.Geteuid() == 0 {
		return nil
	}
	buf := make([]byte, len(password)+1)
	copy(buf, password)
	buf[len(password)] = '\n'
	defer clear(buf)

	tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(tctx, "/usr/bin/sudo", "-S", "-p", "", "-v")
	cmd.Stdin = bytes.NewReader(buf)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return errors.New("密码校验失败")
	}
	if !HasSudoTicket(ctx) {
		return ErrSudoTicketNotCached
	}
	return nil
}
