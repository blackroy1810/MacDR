package types

import "testing"

func TestFormatBytesDecimal(t *testing.T) {
	cases := []struct {
		in   uint64
		want string
	}{
		{0, "0 B"},
		{999, "999 B"},
		{1_500, "1.5 KB"},
		{52_500_000, "52.5 MB"},
		{145_250_000_000, "145.25 GB"},
		{2_500_000_000_000, "2.50 TB"},
	}
	for _, tc := range cases {
		if got := FormatBytesDecimal(tc.in); got != tc.want {
			t.Errorf("FormatBytesDecimal(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNewEnvelope(t *testing.T) {
	env := NewEnvelope("doctor", true, map[string]int{"ok": 1})
	if env.SchemaVersion != SchemaVersion || env.Command != "doctor" || !env.DryRun || env.GeneratedAt == "" {
		t.Fatalf("unexpected envelope: %#v", env)
	}
}
