package notify_test

import (
	"context"
	"strings"
	"testing"

	ztclient "github.com/otuschhoff/ztmail/client"

	"github.com/otuschhoff/kintai/config"
	"github.com/otuschhoff/kintai/db"
	"github.com/otuschhoff/kintai/notify"
	"github.com/otuschhoff/kintai/store"
)

type recordingSender struct {
	messages []ztclient.Message
}

func (r *recordingSender) Send(_ context.Context, msg ztclient.Message) (ztclient.Result, error) {
	r.messages = append(r.messages, msg)
	return ztclient.Result{}, nil
}

func TestNotifierZTMailModeSanitizesHeaders(t *testing.T) {
	t.Parallel()

	rec := &recordingSender{}
	n, err := notify.New(config.NotifyModeZTMail, "kintai@corp.example.com", nil, rec)
	if err != nil {
		t.Fatalf("notify.New: %v", err)
	}
	err = n.Notify(context.Background(), nil, notify.WorkflowNotice{
		RequestID:       42,
		IsAbsence:       true,
		RecipientEmails: []string{"alice@corp.example.com", "invalid-email"},
		Subject:         "Leave Approved\r\nBcc: evil@example.com",
		Body:            "Your vacation request #42 was approved.",
	})
	if err != nil {
		t.Fatalf("Notify ztmail: %v", err)
	}
	if len(rec.messages) != 1 || len(rec.messages[0].Recipients) != 1 || rec.messages[0].Recipients[0] != "alice@corp.example.com" {
		t.Fatalf("unexpected sent messages: %+v", rec.messages)
	}
	raw := string(rec.messages[0].Data)
	if strings.Contains(raw, "\r\nBcc:") {
		t.Fatalf("CRLF header injection was not neutralized: %q", raw)
	}
}

func TestNotifierQueueDBModeWritesSAMMELEMAIL(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	h, err := db.OpenSQLite(ctx, config.SQLiteConfig{Path: ":memory:"})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = h.Close() }()

	const schema = `
CREATE TABLE SAMMELEMAIL (SEID INTEGER PRIMARY KEY AUTOINCREMENT, SEANTRAGSID INTEGER NOT NULL, SEISTABWESENHEIT INTEGER NOT NULL);
CREATE TABLE SAMMELEMAILEMPFAENGER (SEESEID INTEGER NOT NULL, SEEWBID INTEGER NOT NULL);
`
	if _, execErr := h.Writer().ExecContext(ctx, schema); execErr != nil {
		t.Fatalf("seed schema: %v", execErr)
	}
	st, err := store.New(h)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}

	n, err := notify.New(config.NotifyModeQueueDB, "", st, nil)
	if err != nil {
		t.Fatalf("notify.New queue_db: %v", err)
	}
	if nErr := n.Notify(ctx, nil, notify.WorkflowNotice{
		RequestID:       77,
		IsAbsence:       true,
		RecipientWebIDs: []int{10, 11},
	}); nErr != nil {
		t.Fatalf("Notify queue_db: %v", nErr)
	}

	var count int
	if scanErr := h.Reader().QueryRowContext(ctx, "SELECT COUNT(*) FROM SAMMELEMAILEMPFAENGER").Scan(&count); scanErr != nil || count != 2 {
		t.Fatalf("SAMMELEMAILEMPFAENGER count = (%d, %v), want 2", count, scanErr)
	}
}
