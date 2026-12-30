package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"macdr/internal/macos"
	"macdr/internal/tui"
)

func isTerminal(f *os.File) bool {
	return tui.IsTTY(f)
}

func shouldShowLoading(gf *globalFlags) bool {
	return !gf.jsonOutput && tui.IsTTY(os.Stdin) && tui.IsTTY(os.Stdout)
}

// ensureSudoAuth checks for root or a cached sudo ticket, and otherwise prompts
// for the administrator password inside the app on interactive live TTY runs.
// In dry-run, JSON, or non-TTY modes it never prompts and returns (false, nil).
func ensureSudoAuth(ctx context.Context, gf *globalFlags, title string, items []string) (bool, error) {
	if os.Geteuid() == 0 {
		return true, nil
	}
	if gf.dryRun || gf.jsonOutput || !tui.IsTTY(os.Stdin) || !tui.IsTTY(os.Stdout) {
		return false, nil
	}
	if macos.HasSudoTicket(ctx) {
		return true, nil
	}
	return tui.RunPasswordPrompt(title, items, func(pw []byte) error {
		return macos.ValidateSudoPassword(ctx, pw)
	})
}

// promptConfirmResult reads a confirmation response. On real TTYs it uses an
// inline single-key BubbleTea prompt supporting Esc/n/←/Backspace/q/Enter to
// cancel immediately and Ctrl+C with in-place quit confirmation. It safely
// defaults to (false, false) when non-TTY, EOF, or invalid input.
func promptConfirmResult(in io.Reader, errOut io.Writer, prompt string) (confirmed bool, interrupted bool) {
	if f, ok := in.(*os.File); ok {
		if !isTerminal(f) {
			return false, false
		}
		if outFile, okOut := errOut.(*os.File); okOut && isTerminal(outFile) {
			c, err := tui.RunConfirm(prompt, errOut)
			if errors.Is(err, tui.ErrInterrupted) {
				return false, true
			}
			if err != nil {
				return false, false
			}
			return c, false
		}
	}
	fmt.Fprintf(errOut, "%s [y/N]: ", prompt)
	reader := bufio.NewReader(in)
	line, err := reader.ReadString('\n')
	if err != nil && strings.TrimSpace(line) == "" {
		return false, false
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes", false
}

// promptConfirm reads a y/N response from stdin while prompting on stderr.
// It safely defaults to false when non-TTY, EOF, or invalid input.
func promptConfirm(in io.Reader, errOut io.Writer, prompt string) bool {
	confirmed, _ := promptConfirmResult(in, errOut, prompt)
	return confirmed
}

func waitReturnToMenu(in io.Reader, out io.Writer) error {
	if f, ok := in.(*os.File); ok {
		if !isTerminal(f) {
			return nil
		}
		if outFile, okOut := out.(*os.File); okOut && isTerminal(outFile) {
			return tui.RunWaitReturn(out)
		}
	}
	fmt.Fprint(out, "\n按回车返回主菜单...")
	_, _ = bufio.NewReader(in).ReadString('\n')
	return nil
}
