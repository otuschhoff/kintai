package db_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/otuschhoff/kintai/config"
	"github.com/otuschhoff/kintai/db"
)

func TestDialectHelpers(t *testing.T) {
	t.Parallel()

	if db.DialectMSSQL.Placeholder(2) != "@p2" {
		t.Fatalf("mssql placeholder = %q", db.DialectMSSQL.Placeholder(2))
	}
	if db.DialectSQLite.Placeholder(2) != "?2" {
		t.Fatalf("sqlite placeholder = %q", db.DialectSQLite.Placeholder(2))
	}
	raw := "SELECT id FROM items WHERE a = @p1 AND tag = '@p2' AND b = @p2"
	got := db.DialectSQLite.Rebind(raw)
	want := "SELECT id FROM items WHERE a = ?1 AND tag = '@p2' AND b = ?2"
	if got != want {
		t.Fatalf("Rebind got %q, want %q", got, want)
	}
	if db.DialectMSSQL.PaginationClause(3, 4) != "OFFSET @p3 ROWS FETCH NEXT @p4 ROWS ONLY" {
		t.Fatalf("unexpected mssql pagination: %q", db.DialectMSSQL.PaginationClause(3, 4))
	}
	if db.DialectSQLite.PaginationClause(3, 4) != "LIMIT ?4 OFFSET ?3" {
		t.Fatalf("unexpected sqlite pagination: %q", db.DialectSQLite.PaginationClause(3, 4))
	}

	rv1 := db.NextRowVersion(nil)
	rv2 := db.NextRowVersion(rv1)
	if len(rv1) != 8 || bytes.Equal(rv1, rv2) || rv2[7] != 2 {
		t.Fatalf("unexpected rowversion sequence: %x -> %x", rv1, rv2)
	}
}

func TestSQLiteSplitPoolsWithTxAndHotBackup(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "kintai.db")

	h, err := db.OpenSQLite(ctx, config.SQLiteConfig{
		Path:         dbPath,
		MaxReadConns: 2,
		BusyTimeout:  2 * time.Second,
	})
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer func() { _ = h.Close() }()

	if st := db.Ping(ctx, h); !st.Healthy || st.Dialect != db.DialectSQLite {
		t.Fatalf("Ping unhealthy: %+v", st)
	}

	var mode string
	if scanErr := h.Writer().QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); scanErr != nil {
		t.Fatalf("pragma journal_mode: %v", scanErr)
	}
	if !strings.EqualFold(mode, "wal") {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}

	if _, execErr := h.Writer().ExecContext(ctx, "CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT NOT NULL)"); execErr != nil {
		t.Fatalf("create table: %v", execErr)
	}

	// Commit path.
	if txErr := db.WithTx(ctx, h.Writer(), nil, func(txCtx context.Context, tx *sql.Tx) error {
		if _, e := tx.ExecContext(txCtx, "INSERT INTO notes (id, body) VALUES (1, 'committed')"); e != nil {
			return errors.Join(e)
		}
		return nil
	}); txErr != nil {
		t.Fatalf("WithTx commit failed: %v", txErr)
	}

	// Error rollback path.
	sentinel := errors.New("intentional failure")
	err = db.WithTx(ctx, h.Writer(), nil, func(txCtx context.Context, tx *sql.Tx) error {
		if _, e := tx.ExecContext(txCtx, "INSERT INTO notes (id, body) VALUES (2, 'rolled-back')"); e != nil {
			return errors.Join(e)
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel error, got %v", err)
	}

	// Panic rollback path.
	err = db.WithTx(ctx, h.Writer(), nil, func(txCtx context.Context, tx *sql.Tx) error {
		if _, e := tx.ExecContext(txCtx, "INSERT INTO notes (id, body) VALUES (3, 'panicked')"); e != nil {
			return errors.Join(e)
		}
		panic("boom")
	})
	if !errors.Is(err, db.ErrTxPanic) {
		t.Fatalf("expected ErrTxPanic, got %v", err)
	}

	// Verify only row 1 exists via separate reader pool.
	var count int
	if scanErr := h.Reader().QueryRowContext(ctx, "SELECT COUNT(*) FROM notes").Scan(&count); scanErr != nil {
		t.Fatalf("reader count: %v", scanErr)
	}
	if count != 1 {
		t.Fatalf("row count = %d, want 1", count)
	}
}

func TestSQLiteHotBackup(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dir := t.TempDir()
	h, err := db.OpenSQLite(ctx, config.SQLiteConfig{Path: filepath.Join(dir, "kintai.db")})
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer func() { _ = h.Close() }()

	if _, execErr := h.Writer().ExecContext(ctx, "CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT NOT NULL); INSERT INTO notes (id, body) VALUES (1, 'committed')"); execErr != nil {
		t.Fatalf("seed table: %v", execErr)
	}

	backupPath := filepath.Join(dir, "backups", "kintai-snap.db")
	if bErr := db.HotBackup(ctx, h, backupPath); bErr != nil {
		t.Fatalf("HotBackup: %v", bErr)
	}
	if bErr := db.HotBackup(ctx, h, backupPath); !errors.Is(bErr, db.ErrBackupExists) {
		t.Fatalf("expected ErrBackupExists on duplicate target, got %v", bErr)
	}

	bh, err := db.OpenSQLite(ctx, config.SQLiteConfig{Path: backupPath})
	if err != nil {
		t.Fatalf("open backup sqlite: %v", err)
	}
	defer func() { _ = bh.Close() }()
	var body string
	if scanErr := bh.Reader().QueryRowContext(ctx, "SELECT body FROM notes WHERE id = 1").Scan(&body); scanErr != nil || body != "committed" {
		t.Fatalf("backup read got (%q, %v), want committed", body, scanErr)
	}
}

func TestBuildMSSQLDSN(t *testing.T) {
	t.Parallel()

	dsn, err := db.BuildMSSQLDSN(config.MSSQLConfig{
		Host:       "db.example.internal",
		Port:       1433,
		Database:   "TimeDB",
		Encrypt:    true,
		KeytabPath: "/etc/kintai/sql.keytab",
		Principal:  "svc_kintai",
		Realm:      "CORP.EXAMPLE.COM",
	}, false)
	if err != nil {
		t.Fatalf("BuildMSSQLDSN krb5 failed: %v", err)
	}
	if !strings.Contains(dsn, "authenticator=krb5") || !strings.Contains(dsn, "encrypt=true") || !strings.Contains(dsn, "TrustServerCertificate=false") {
		t.Fatalf("unexpected krb5 DSN: %s", dsn)
	}

	if _, badErr := db.BuildMSSQLDSN(config.MSSQLConfig{
		Host: "db.example.internal", Port: 1433, Database: "TimeDB", Encrypt: false, UseSSPI: true,
	}, false); !errors.Is(badErr, config.ErrInsecureConfig) {
		t.Fatalf("expected ErrInsecureConfig for encrypt=false, got %v", badErr)
	}

	if _, badErr := db.BuildMSSQLDSN(config.MSSQLConfig{
		Host: "db.example.internal", Port: 1433, Database: "TimeDB", Encrypt: true, TrustServerCertificate: true, UseSSPI: true,
	}, false); !errors.Is(badErr, config.ErrInsecureConfig) {
		t.Fatalf("expected ErrInsecureConfig for TrustServerCertificate outside dev_mode, got %v", badErr)
	}
}
