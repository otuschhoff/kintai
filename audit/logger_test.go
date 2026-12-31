package audit_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/otuschhoff/kintai/audit"
)

func TestLoggerRecordSanitizesAndFormatsJSON(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	l := audit.New(&buf)
	ts := time.Date(2026, time.December, 31, 10, 0, 0, 0, time.UTC)

	l.Record(context.Background(), audit.Event{
		Actor:     "alice@corp.example.com\r\nFAKE=1",
		Role:      "hr",
		Action:    "leave.adjust",
		Target:    "emp:1/42",
		Outcome:   audit.OutcomeSuccess,
		Detail:    "carry-over\x00override\t+2.50",
		Timestamp: ts,
	})

	line := strings.TrimSpace(buf.String())
	if strings.Contains(line, "\n") {
		t.Fatalf("expected single-line JSON output, got %q", line)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(line), &parsed); err != nil {
		t.Fatalf("invalid JSON audit line %q: %v", line, err)
	}
	if parsed["actor"] != "alice@corp.example.com  FAKE=1" {
		t.Fatalf("unexpected sanitized actor: %v", parsed["actor"])
	}
	if parsed["detail"] != "carry-overoverride +2.50" {
		t.Fatalf("unexpected sanitized detail: %v", parsed["detail"])
	}
	if parsed["outcome"] != audit.OutcomeSuccess {
		t.Fatalf("unexpected outcome: %v", parsed["outcome"])
	}
}

func TestNilLoggerDoesNotPanic(t *testing.T) {
	t.Parallel()

	var l *audit.Logger
	l.Record(context.Background(), audit.Event{Action: "noop"})
}
