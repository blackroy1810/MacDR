package ui

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"macdr/internal/types"
)

func TestWriteJSONValidAndNoANSI(t *testing.T) {
	env := types.NewEnvelope("doctor", true, map[string]any{
		"status": "PASS",
		"note":   "plain text with <tag> & symbols",
	})
	var buf bytes.Buffer
	if err := WriteJSON(&buf, env); err != nil {
		t.Fatalf("WriteJSON failed: %v", err)
	}
	raw := buf.String()
	if strings.Contains(raw, "\x1b[") {
		t.Fatalf("JSON output contains ANSI escape sequence: %q", raw)
	}
	if !json.Valid([]byte(raw)) {
		t.Fatalf("JSON output is invalid: %s", raw)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if decoded["schema_version"] != types.SchemaVersion {
		t.Fatalf("unexpected schema_version: %v", decoded["schema_version"])
	}
	if decoded["command"] != "doctor" || decoded["dry_run"] != true {
		t.Fatalf("unexpected envelope metadata: %+v", decoded)
	}
}
