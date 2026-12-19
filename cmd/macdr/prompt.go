package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
)

func isTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

// promptConfirm reads a y/N response from stdin while prompting on stderr.
// It safely defaults to false when non-TTY, EOF, or invalid input.
func promptConfirm(in io.Reader, errOut io.Writer, prompt string) bool {
	if f, ok := in.(*os.File); ok && !isTerminal(f) {
		return false
	}
	fmt.Fprintf(errOut, "%s [y/N]: ", prompt)
	reader := bufio.NewReader(in)
	line, err := reader.ReadString('\n')
	if err != nil && strings.TrimSpace(line) == "" {
		return false
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes"
}
