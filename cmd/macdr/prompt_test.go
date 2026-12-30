package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestPromptConfirmFailsClosedOnDevNull(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatalf("open %s: %v", os.DevNull, err)
	}
	defer f.Close()

	var errBuf bytes.Buffer
	if promptConfirm(f, &errBuf, "继续？") {
		t.Fatalf("expected promptConfirm to fail closed on %s", os.DevNull)
	}
	confirmed, interrupted := promptConfirmResult(f, &errBuf, "继续？")
	if confirmed || interrupted {
		t.Fatalf("expected (false, false) on %s, got (%v, %v)", os.DevNull, confirmed, interrupted)
	}
}

func TestPromptConfirmFallbackReader(t *testing.T) {
	cases := []struct {
		input string
		want  bool
	}{
		{"y\n", true},
		{"yes\n", true},
		{"Y\n", true},
		{"n\n", false},
		{"", false},
		{"\n", false},
	}
	for _, tc := range cases {
		var errBuf bytes.Buffer
		confirmed, interrupted := promptConfirmResult(strings.NewReader(tc.input), &errBuf, "确认？")
		if confirmed != tc.want || interrupted {
			t.Fatalf("input %q: got (%v, %v), want (%v, false)", tc.input, confirmed, interrupted, tc.want)
		}
		if !strings.Contains(errBuf.String(), "[y/N]: ") {
			t.Fatalf("input %q: expected [y/N]: prompt in stderr, got %q", tc.input, errBuf.String())
		}
	}
}

func TestWaitReturnToMenuNoopOnDevNull(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatalf("open %s: %v", os.DevNull, err)
	}
	defer f.Close()

	var out bytes.Buffer
	if err := waitReturnToMenu(f, &out); err != nil {
		t.Fatalf("expected nil on %s, got %v", os.DevNull, err)
	}
	if out.Len() != 0 {
		t.Fatalf("expected no output on non-TTY, got %q", out.String())
	}
}
