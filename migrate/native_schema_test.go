package migrate_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/otuschhoff/kintai/config"
	"github.com/otuschhoff/kintai/db"
	"github.com/otuschhoff/kintai/migrate"
)

func TestTransformLegacyToNativePrunesBloatAndPreservesExactUnits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()

	legacyDB, err := db.OpenSQLite(ctx, config.SQLiteConfig{Path: filepath.Join(dir, "legacy.db")})
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	defer func() { _ = legacyDB.Close() }()

	nativeDB, err := db.OpenSQLite(ctx, config.SQLiteConfig{Path: filepath.Join(dir, "kintai-native.db")})
	if err != nil {
		t.Fatalf("open native db: %v", err)
	}
	defer func() { _ = nativeDB.Close() }()

	const seedLegacy = `
CREATE TABLE PERSONAL (PEFINR INTEGER, PENR REAL, PEGUELTIG_AB TEXT, PEVNAME TEXT, PENAME TEXT, PEMAIL TEXT, PEAKTIV INTEGER, PEEIN TEXT, PEAUS TEXT, PEGEB TEXT, PEABT TEXT, PEKST TEXT, PEGRP TEXT, PEAUSWEIS TEXT, PETERMINAL TEXT, PETARIF INTEGER, PEUG INTEGER, PEFEIER INTEGER);
CREATE TABLE BSCHLUESSEL (BSKN TEXT, BSBEZ TEXT, BSEIN TEXT, BSART TEXT, BSPK TEXT, BSORUNDUNG INTEGER, BSOPAUSE INTEGER);
CREATE TABLE BUCHUNGEN (BUFINR INTEGER, BUPENR REAL, BUTAG TEXT, BUTP1 INTEGER, BUSOLL TEXT, BUIST TEXT, BUPAUSE TEXT, BUSALDO TEXT, BUNV TEXT, BUFEHLER INTEGER);
CREATE TABLE BUZEITEN (BZFINR INTEGER, BZPENR REAL, BZTAG TEXT, BZLNR INTEGER, BZUK TEXT, BZUG TEXT, BZAK TEXT, BZAG TEXT, BZIST TEXT, BZPAUSE TEXT, BZNV TEXT, BZBS TEXT, BZFT INTEGER, BZLKZ INTEGER, BZBEM TEXT, BZAEND TEXT);
CREATE TABLE BUPAUSEN (BPFINR INTEGER, BPPENR REAL, BPTAG TEXT, BPLNR INTEGER, BPVON TEXT, BPBIS TEXT, BPZEIT TEXT, BPLKZ INTEGER, BPBEM TEXT, BPAEND TEXT);
CREATE TABLE PERSONENKALENDER (PKFINR INTEGER, PKPENR REAL, PKDATUM TEXT, PKBS1 TEXT, PKBS2 TEXT);
CREATE TABLE ZEITKONTENWERTE (ZWFINR INTEGER, ZWPENR REAL, ZWJAHR INTEGER, ZWMON INTEGER, ZWZKT INTEGER, ZWWV TEXT, ZWM TEXT, ZWMK TEXT);
CREATE TABLE URLAUB (URFINR INTEGER, URPENR REAL, URJAHR INTEGER, URRVJ REAL, URVG REAL, URKO REAL, URAN REAL, URVERFR REAL, URGE REAL, URGP REAL, URREST REAL, URAEND TEXT);
CREATE TABLE ANTRAEGE (ANID INTEGER, ANFINR INTEGER, ANPENR REAL, ANDATUMVON TEXT, ANDATUMBIS TEXT, ANBUCHUNGSSCHLUESSEL TEXT, ANAKTUELLEEBENE INTEGER, ANZIELEBENE INTEGER, ANSTORNID INTEGER, ANGRUND TEXT, ANSOLLZEIT INTEGER, ANFEIERTAG INTEGER, ANSAMSTAG INTEGER, ANSONNTAG INTEGER);
CREATE TABLE ANTRAGBEARBEITUNGHISTORY (ABHID INTEGER, ABHANTRAGSID INTEGER, ABHBEARBEITERWBID INTEGER, ABHEBENE INTEGER, ABHDATUM TEXT, ABHGRUND TEXT);

INSERT INTO PERSONAL VALUES (1, 42.0, '2026-01-01', 'Alice', 'Example', 'alice@corp.example.com', 1, '2020-01-01', '1900-01-01', '1988-05-10', 'ENG', '100', 'G1', '9001', '', 1, 17, 1);
INSERT INTO BSCHLUESSEL VALUES ('UG', 'Vacation', 'G', 'U', 'U', 0, 1);
INSERT INTO BUCHUNGEN VALUES (1, 42.0, '2026-06-10 00:00:00', 1, '08:00', '08:30', '00:30', '+00:30', '00:00', 2);
INSERT INTO BUZEITEN VALUES (1, 42.0, '2026-06-10', 1, '08:00', '17:00', '08:00', '17:00', '08:30', '00:30', '00:00', 'A', 0, 0, '', 'online');
INSERT INTO BUZEITEN VALUES (1, 42.0, '2026-06-10', 2, '09:00', '10:00', '09:00', '10:00', '01:00', '00:00', '00:00', 'A', 0, 1, 'deleted', 'hr');
INSERT INTO BUPAUSEN VALUES (1, 42.0, '2026-06-10', 1, '12:00', '12:30', '00:30', 0, '', 'online');
INSERT INTO BUPAUSEN VALUES (1, 42.0, '2026-06-10', 2, '15:00', '15:15', '00:15', 1, 'deleted', 'hr');
INSERT INTO PERSONENKALENDER VALUES (1, 42.0, '20260610', '', ''), (1, 42.0, '20260611', '', ''), (1, 42.0, '20260612', 'UG', '');
INSERT INTO ZEITKONTENWERTE VALUES (1, 42.0, 2026, 6, 100, '05:00', '06:30', '06:30');
INSERT INTO ZEITKONTENWERTE VALUES (1, 42.0, 2026, 6, 9001, '00:00', '08:00', '08:00');
INSERT INTO ZEITKONTENWERTE VALUES (1, 42.0, 2026, 6, 102, '00:00', '00:00', '00:00');
INSERT INTO URLAUB VALUES (1, 42.0, 2026, 2.5, 30.0, -1.5, 28.5, 0.0, 10.5, 3.0, 17.5, 'hr');
INSERT INTO ANTRAEGE VALUES (10, 1, 42.0, '2026-07-01', '2026-07-03', 'UG', -100, -100, NULL, 'Summer', 1, 0, 0, 0);
INSERT INTO ANTRAGBEARBEITUNGHISTORY VALUES (1, 10, 7, 1, '2026-06-01T09:00:00Z', 'Approved'), (2, 999, 7, 1, '2026-06-01T09:00:00Z', 'Orphan');
`
	if _, execErr := legacyDB.Writer().ExecContext(ctx, seedLegacy); execErr != nil {
		t.Fatalf("seed legacy db: %v", execErr)
	}

	sum, err := migrate.TransformLegacyToNative(ctx, legacyDB, nativeDB)
	if err != nil {
		t.Fatalf("TransformLegacyToNative: %v", err)
	}
	// Pruned: 1 deleted BUZEITEN + 1 deleted BUPAUSEN + 2 empty PERSONENKALENDER + 2 scratch/zero ZEITKONTENWERTE + 1 orphan history = 7.
	if sum.TotalPruned != 7 {
		t.Fatalf("TotalPruned = %d, want 7 (summary=%+v)", sum.TotalPruned, sum)
	}

	// Verify exact integer CentiDays in leave_balances (17.5 -> 1750, -1.5 -> -150).
	var remCD, adjCD int64
	if scanErr := nativeDB.Reader().QueryRowContext(ctx,
		`SELECT remaining_centidays, adjustment_centidays FROM leave_balances WHERE company_id=1 AND employee_id=42 AND year=2026`,
	).Scan(&remCD, &adjCD); scanErr != nil || remCD != 1750 || adjCD != -150 {
		t.Fatalf("leave_balances = (%d, %d, %v), want (1750, -150)", remCD, adjCD, scanErr)
	}

	// Verify integer clock_in_min / clock_out_min in time_entries (08:00 -> 480, 17:00 -> 1020).
	var inMin, outMin int
	if scanErr := nativeDB.Reader().QueryRowContext(ctx,
		`SELECT clock_in_min, clock_out_min FROM time_entries WHERE company_id=1 AND employee_id=42 AND work_date='2026-06-10' AND sequence=1`,
	).Scan(&inMin, &outMin); scanErr != nil || inMin != 480 || outMin != 1020 {
		t.Fatalf("time_entries = (%d, %d, %v), want (480, 1020)", inMin, outMin, scanErr)
	}

	// Verify ISO date normalization in sparse calendar_events.
	var calDay, code1 string
	if scanErr := nativeDB.Reader().QueryRowContext(ctx,
		`SELECT event_date, primary_code FROM calendar_events WHERE company_id=1 AND employee_id=42`,
	).Scan(&calDay, &code1); scanErr != nil || calDay != "2026-06-12" || code1 != "UG" {
		t.Fatalf("calendar_events = (%q, %q, %v), want (2026-06-12, UG)", calDay, code1, scanErr)
	}

	// Verify ON DELETE CASCADE from timesheets -> time_entries & break_entries.
	if _, delErr := nativeDB.Writer().ExecContext(ctx, `DELETE FROM timesheets WHERE company_id=1 AND employee_id=42`); delErr != nil {
		t.Fatalf("delete timesheet: %v", delErr)
	}
	var ivCount, brCount int
	if scanErr := nativeDB.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM time_entries`).Scan(&ivCount); scanErr != nil || ivCount != 0 {
		t.Fatalf("cascade delete left %d time_entries, want 0", ivCount)
	}
	if scanErr := nativeDB.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM break_entries`).Scan(&brCount); scanErr != nil || brCount != 0 {
		t.Fatalf("cascade delete left %d break_entries, want 0", brCount)
	}
}
