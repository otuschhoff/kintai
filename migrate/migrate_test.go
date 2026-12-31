package migrate_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/otuschhoff/kintai/config"
	"github.com/otuschhoff/kintai/db"
	"github.com/otuschhoff/kintai/migrate"
)

type spyDrain struct {
	entered int
	exited  int
}

func (s *spyDrain) EnterReadOnly() { s.entered++ }
func (s *spyDrain) ExitReadOnly()  { s.exited++ }

func openTestPair(t *testing.T) (*db.Handle, *db.Handle, string) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	src, err := db.OpenSQLite(ctx, config.SQLiteConfig{Path: filepath.Join(dir, "src.db")})
	if err != nil {
		t.Fatalf("open src: %v", err)
	}
	t.Cleanup(func() { _ = src.Close() })

	dst, err := db.OpenSQLite(ctx, config.SQLiteConfig{Path: filepath.Join(dir, "dst.db")})
	if err != nil {
		t.Fatalf("open dst: %v", err)
	}
	t.Cleanup(func() { _ = dst.Close() })

	const seedSrc = `
CREATE TABLE URLAUB (URFINR INTEGER NOT NULL, URPENR INTEGER NOT NULL, URJAHR INTEGER NOT NULL, URREST TEXT, URupsize_ts BLOB, PRIMARY KEY (URFINR, URPENR, URJAHR));
CREATE TABLE DORMANT_LEGACY (ID INTEGER PRIMARY KEY, NOTE TEXT);
INSERT INTO URLAUB VALUES (1, 10, 2026, '25.50', X'0000000000000001');
INSERT INTO URLAUB VALUES (1, 11, 2026, '18.00', X'0000000000000002');
INSERT INTO DORMANT_LEGACY VALUES (1, 'archived-2019');
`
	if _, execErr := src.Writer().ExecContext(ctx, seedSrc); execErr != nil {
		t.Fatalf("seed src: %v", execErr)
	}
	return src, dst, dir
}

func TestFullMigrationDeltaSyncVerifyCutoverAndArchive(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	src, dst, dir := openTestPair(t)

	tables, err := migrate.IntrospectSource(ctx, src)
	if err != nil || len(tables) != 2 {
		t.Fatalf("IntrospectSource = (%d tables, %v), want 2", len(tables), err)
	}
	if appErr := migrate.ApplySchema(ctx, dst, tables); appErr != nil {
		t.Fatalf("ApplySchema: %v", appErr)
	}

	sum1, err := migrate.SyncAll(ctx, src, dst, tables, 1)
	if err != nil || sum1.TotalRows != 3 {
		t.Fatalf("initial SyncAll = (%+v, %v), want 3 rows", sum1, err)
	}

	// Mutate source with higher rowversion and run incremental delta sync.
	if _, execErr := src.Writer().ExecContext(ctx,
		`UPDATE URLAUB SET URREST = '24.50', URupsize_ts = X'0000000000000003' WHERE URPENR = 10`,
	); execErr != nil {
		t.Fatalf("update src rowversion: %v", execErr)
	}
	sum2, err := migrate.SyncTable(ctx, src, dst, tables[1], 10)
	if err != nil || !sum2.Incremental || sum2.RowsSynced != 1 {
		t.Fatalf("incremental SyncTable = (%+v, %v), want incremental 1 row", sum2, err)
	}

	// Cutover with read-only drain + VACUUM INTO backup.
	drain := &spyDrain{}
	backupPath := filepath.Join(dir, "pre-cutover.db")
	cutRes, err := migrate.Cutover(ctx, src, dst, tables, backupPath, drain)
	if err != nil || !cutRes.Verify.Passed || drain.entered != 1 || drain.exited != 1 {
		t.Fatalf("Cutover = (%+v, %v) drain=%+v", cutRes, err, drain)
	}

	// Dormant archive table inspection works cleanly in pure SQLite mode.
	archived, err := migrate.ListArchiveTables(ctx, dst)
	if err != nil || len(archived) != 2 {
		t.Fatalf("ListArchiveTables = (%+v, %v)", archived, err)
	}
	tblData, err := migrate.ReadArchiveTable(ctx, dst, "DORMANT_LEGACY", 50)
	if err != nil || len(tblData.Rows) != 1 || tblData.Rows[0][1] != "archived-2019" {
		t.Fatalf("ReadArchiveTable = (%+v, %v)", tblData, err)
	}

	// Tampering with dst causes VerifyAll to fail with ErrChecksumMismatch.
	if _, execErr := dst.Writer().ExecContext(ctx, `UPDATE DORMANT_LEGACY SET NOTE = 'corrupted' WHERE ID = 1`); execErr != nil {
		t.Fatalf("corrupt dst: %v", execErr)
	}
	if _, vErr := migrate.VerifyAll(ctx, src, dst, tables); !errors.Is(vErr, migrate.ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch after tamper, got %v", vErr)
	}
}

func TestValidateIdentRejectsInjection(t *testing.T) {
	t.Parallel()

	for _, bad := range []string{"", "URLAUB; DROP TABLE x", "a b", "foo\"bar"} {
		if err := migrate.ValidateIdent(bad); !errors.Is(err, migrate.ErrInvalidIdent) {
			t.Fatalf("ValidateIdent(%q) = %v, want ErrInvalidIdent", bad, err)
		}
	}
}
