// Package audit writes structured, sanitized, append-only JSON audit events
// for authentication, workflow transitions, HR administrative edits, and cutover actions.
package audit

import (
	"context"
	"io"
	"log/slog"
	"time"

	"github.com/otuschhoff/kintai/internal/textutil"
)

const (
	// OutcomeSuccess records a completed operation.
	OutcomeSuccess = "success"
	// OutcomeDenied records an authorization or validation refusal.
	OutcomeDenied = "denied"
	// OutcomeError records an internal execution failure.
	OutcomeError = "error"

	maxAuditDetailRunes = 512
	maxAuditFieldRunes  = 128
)

// Event describes one structured audit record emitted by kintai.
type Event struct {
	Actor     string
	Role      string
	Action    string
	Target    string
	Outcome   string
	Detail    string
	Timestamp time.Time
}

// Logger writes sanitized JSON audit events to an append-only [slog.Logger].
type Logger struct {
	log *slog.Logger
}

// New constructs a JSON audit [Logger] writing to w (defaults to [io.Discard] when nil).
func New(w io.Writer) *Logger {
	if w == nil {
		w = io.Discard
	}
	handler := slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo})
	return &Logger{log: slog.New(handler)}
}

// Record sanitizes all string fields in ev and emits a single structured JSON audit record.
func (l *Logger) Record(ctx context.Context, ev Event) {
	if l == nil || l.log == nil {
		return
	}
	ts := ev.Timestamp
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	outcome := textutil.SanitizeSingleLine(ev.Outcome, maxAuditFieldRunes)
	if outcome == "" {
		outcome = OutcomeSuccess
	}
	l.log.InfoContext(
		ctx,
		"audit",
		"audit_time", ts.UTC().Format(time.RFC3339Nano),
		"actor", textutil.SanitizeSingleLine(ev.Actor, maxAuditFieldRunes),
		"role", textutil.SanitizeSingleLine(ev.Role, maxAuditFieldRunes),
		"action", textutil.SanitizeSingleLine(ev.Action, maxAuditFieldRunes),
		"target", textutil.SanitizeSingleLine(ev.Target, maxAuditFieldRunes),
		"outcome", outcome,
		"detail", textutil.SanitizeSingleLine(ev.Detail, maxAuditDetailRunes),
	)
}
