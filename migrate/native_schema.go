package migrate

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/otuschhoff/kintai/db"
	"github.com/otuschhoff/kintai/domain"
)

const (
	// NativeSchemaVersion identifies the Tier-2 optimized kintai SQLite schema revision.
	NativeSchemaVersion = 1

	scratchAccountFloor = 9000
	centiScaleFloat     = 100.0
	pkDateLen           = 8
	isoDateLen          = 10
	unsetClockMinute    = -1
)

// NativeTableStat reports rows read from Tier-1 legacy SQLite, rows written to Tier-2 native SQLite,
// and bloat rows pruned during optimization.
type NativeTableStat struct {
	LegacyTable string `json:"legacy_table"`
	NativeTable string `json:"native_table"`
	LegacyRows  int64  `json:"legacy_rows"`
	NativeRows  int64  `json:"native_rows"`
	PrunedRows  int64  `json:"pruned_rows"`
}

// OptimizeSummary aggregates the complete Tier-1 Legacy -> Tier-2 Native transformation.
type OptimizeSummary struct {
	SchemaVersion int               `json:"schema_version"`
	Tables        []NativeTableStat `json:"tables"`
	TotalLegacy   int64             `json:"total_legacy_rows"`
	TotalNative   int64             `json:"total_native_rows"`
	TotalPruned   int64             `json:"total_pruned_rows"`
	CompletedAt   time.Time         `json:"completed_at"`
}

const nativeSQLiteDDL = `
CREATE TABLE IF NOT EXISTS _kintai_native_meta (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS employees (
	company_id INTEGER NOT NULL,
	employee_id INTEGER NOT NULL,
	effective_from TEXT NOT NULL,
	first_name TEXT NOT NULL DEFAULT '',
	last_name TEXT NOT NULL DEFAULT '',
	email TEXT NOT NULL DEFAULT '',
	is_active INTEGER NOT NULL DEFAULT 1,
	hired_on TEXT NOT NULL DEFAULT '',
	terminated_on TEXT,
	birth_date TEXT,
	department TEXT NOT NULL DEFAULT '',
	cost_center TEXT NOT NULL DEFAULT '',
	team TEXT NOT NULL DEFAULT '',
	badge_number TEXT NOT NULL DEFAULT '',
	terminal_group TEXT NOT NULL DEFAULT '',
	schedule_id INTEGER NOT NULL DEFAULT 0,
	leave_policy_id INTEGER NOT NULL DEFAULT 0,
	holiday_calendar_id INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (company_id, employee_id, effective_from)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_employees_active_name ON employees (is_active, last_name, first_name);
CREATE INDEX IF NOT EXISTS idx_employees_department ON employees (department, is_active);

CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY,
	company_id INTEGER NOT NULL,
	employee_id INTEGER NOT NULL,
	username TEXT NOT NULL,
	is_active INTEGER NOT NULL DEFAULT 1,
	role_id INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_users_username ON users (LOWER(username));

CREATE TABLE IF NOT EXISTS approval_chains (
	company_id INTEGER NOT NULL,
	employee_id INTEGER NOT NULL,
	workflow_type INTEGER NOT NULL,
	step INTEGER NOT NULL,
	approver_id INTEGER NOT NULL,
	delegate_id INTEGER NOT NULL DEFAULT 0,
	requests_only INTEGER NOT NULL DEFAULT 0,
	require_target_hours INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (company_id, employee_id, workflow_type, step)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_approval_chains_approver ON approval_chains (workflow_type, approver_id);
CREATE INDEX IF NOT EXISTS idx_approval_chains_delegate ON approval_chains (workflow_type, delegate_id) WHERE delegate_id > 0;

CREATE TABLE IF NOT EXISTS time_codes (
	code TEXT PRIMARY KEY,
	name TEXT NOT NULL DEFAULT '',
	unit TEXT NOT NULL DEFAULT '',
	category TEXT NOT NULL DEFAULT '',
	calendar_group TEXT NOT NULL DEFAULT '',
	skip_rounding INTEGER NOT NULL DEFAULT 0,
	skip_breaks INTEGER NOT NULL DEFAULT 0
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS timesheets (
	company_id INTEGER NOT NULL,
	employee_id INTEGER NOT NULL,
	work_date TEXT NOT NULL,
	shift_id INTEGER NOT NULL DEFAULT 0,
	scheduled_minutes INTEGER NOT NULL DEFAULT 0,
	worked_minutes INTEGER NOT NULL DEFAULT 0,
	break_minutes INTEGER NOT NULL DEFAULT 0,
	balance_minutes INTEGER NOT NULL DEFAULT 0,
	uncredited_minutes INTEGER NOT NULL DEFAULT 0,
	error_code INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (company_id, employee_id, work_date)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_timesheets_errors ON timesheets (work_date DESC, company_id, employee_id) WHERE error_code <> 0;

CREATE TABLE IF NOT EXISTS time_entries (
	company_id INTEGER NOT NULL,
	employee_id INTEGER NOT NULL,
	work_date TEXT NOT NULL,
	sequence INTEGER NOT NULL,
	raw_clock_in_min INTEGER NOT NULL DEFAULT -1,
	raw_clock_out_min INTEGER NOT NULL DEFAULT -1,
	clock_in_min INTEGER NOT NULL DEFAULT -1,
	clock_out_min INTEGER NOT NULL DEFAULT -1,
	worked_minutes INTEGER NOT NULL DEFAULT 0,
	break_minutes INTEGER NOT NULL DEFAULT 0,
	uncredited_minutes INTEGER NOT NULL DEFAULT 0,
	time_code TEXT NOT NULL DEFAULT '',
	crosses_midnight INTEGER NOT NULL DEFAULT 0,
	note TEXT NOT NULL DEFAULT '',
	updated_by TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (company_id, employee_id, work_date, sequence),
	FOREIGN KEY (company_id, employee_id, work_date) REFERENCES timesheets (company_id, employee_id, work_date) ON DELETE CASCADE
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS break_entries (
	company_id INTEGER NOT NULL,
	employee_id INTEGER NOT NULL,
	work_date TEXT NOT NULL,
	sequence INTEGER NOT NULL,
	start_min INTEGER NOT NULL DEFAULT -1,
	end_min INTEGER NOT NULL DEFAULT -1,
	duration_minutes INTEGER NOT NULL DEFAULT 0,
	note TEXT NOT NULL DEFAULT '',
	updated_by TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (company_id, employee_id, work_date, sequence),
	FOREIGN KEY (company_id, employee_id, work_date) REFERENCES timesheets (company_id, employee_id, work_date) ON DELETE CASCADE
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS calendar_events (
	company_id INTEGER NOT NULL,
	employee_id INTEGER NOT NULL,
	event_date TEXT NOT NULL,
	primary_code TEXT NOT NULL DEFAULT '',
	secondary_code TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (company_id, employee_id, event_date)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_calendar_events_date ON calendar_events (event_date);

CREATE TABLE IF NOT EXISTS time_balances (
	company_id INTEGER NOT NULL,
	employee_id INTEGER NOT NULL,
	year INTEGER NOT NULL,
	month INTEGER NOT NULL,
	account_id INTEGER NOT NULL,
	carryover_minutes INTEGER NOT NULL DEFAULT 0,
	monthly_minutes INTEGER NOT NULL DEFAULT 0,
	capped_minutes INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (company_id, employee_id, year, month, account_id)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS leave_balances (
	company_id INTEGER NOT NULL,
	employee_id INTEGER NOT NULL,
	year INTEGER NOT NULL,
	carryover_centidays INTEGER NOT NULL DEFAULT 0,
	entitlement_centidays INTEGER NOT NULL DEFAULT 0,
	adjustment_centidays INTEGER NOT NULL DEFAULT 0,
	annual_total_centidays INTEGER NOT NULL DEFAULT 0,
	expired_centidays INTEGER NOT NULL DEFAULT 0,
	used_centidays INTEGER NOT NULL DEFAULT 0,
	planned_centidays INTEGER NOT NULL DEFAULT 0,
	remaining_centidays INTEGER NOT NULL DEFAULT 0,
	updated_by TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (company_id, employee_id, year)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS leave_requests (
	id INTEGER PRIMARY KEY,
	company_id INTEGER NOT NULL,
	employee_id INTEGER NOT NULL,
	start_date TEXT NOT NULL,
	end_date TEXT NOT NULL,
	time_code TEXT NOT NULL,
	current_step INTEGER NOT NULL,
	target_step INTEGER NOT NULL,
	cancels_request_id INTEGER,
	reason TEXT NOT NULL DEFAULT '',
	workdays_only INTEGER NOT NULL DEFAULT 1,
	include_holidays INTEGER NOT NULL DEFAULT 0,
	include_saturdays INTEGER NOT NULL DEFAULT 0,
	include_sundays INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_leave_requests_open ON leave_requests (current_step, company_id, employee_id) WHERE current_step >= 0;

CREATE TABLE IF NOT EXISTS leave_request_events (
	id INTEGER PRIMARY KEY,
	request_id INTEGER NOT NULL,
	actor_user_id INTEGER NOT NULL,
	step INTEGER NOT NULL,
	occurred_at TEXT NOT NULL,
	comment TEXT NOT NULL DEFAULT '',
	FOREIGN KEY (request_id) REFERENCES leave_requests (id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_leave_request_events_req ON leave_request_events (request_id, occurred_at);
`

// InitNativeSchema creates the optimized Tier-2 kintai SQLite schema in dst.
func InitNativeSchema(ctx context.Context, dst *db.Handle) error {
	if dst == nil || dst.Writer() == nil {
		return db.ErrNilDB
	}
	if ctx == nil {
		return db.ErrNilContext
	}
	if dst.Dialect() != db.DialectSQLite {
		return fmt.Errorf("%w: native schema requires sqlite", db.ErrWrongDialect)
	}
	if _, err := dst.Writer().ExecContext(ctx, nativeSQLiteDDL); err != nil {
		return fmt.Errorf("init native kintai schema: %w", err)
	}
	return nil
}

// TransformLegacyToNative transforms a Tier-1 Legacy-Mirror SQLite database (legacyDB)
// into an optimized Tier-2 Native kintai SQLite database (nativeDB):
//   - Converts FLOAT PENR keys to INTEGER
//   - Converts "HH:MM" strings to exact INTEGER minutes and REAL leave balances to INTEGER CentiDays
//   - Normalizes yyyyMMdd calendar strings to ISO YYYY-MM-DD
//   - Prunes empty PERSONENKALENDER placeholder rows (~81% reduction)
//   - Prunes soft-deleted BUZEITEN/BUPAUSEN rows
//   - Prunes scratch (>=9000) and all-zero ZEITKONTENWERTE rows
func TransformLegacyToNative(ctx context.Context, legacyDB, nativeDB *db.Handle) (OptimizeSummary, error) {
	if legacyDB == nil || nativeDB == nil {
		return OptimizeSummary{}, db.ErrNilDB
	}
	if ctx == nil {
		return OptimizeSummary{}, db.ErrNilContext
	}
	if err := InitNativeSchema(ctx, nativeDB); err != nil {
		return OptimizeSummary{}, err
	}

	summary := OptimizeSummary{SchemaVersion: NativeSchemaVersion}
	steps := []func(context.Context, *sql.DB, *sql.Tx) (NativeTableStat, error){
		transformEmployees,
		transformTimeCodes,
		transformTimesheets,
		transformTimeEntries,
		transformBreakEntries,
		transformCalendarEventsSparse,
		transformTimeBalancesCompact,
		transformLeaveBalances,
		transformLeaveRequests,
		transformLeaveRequestEvents,
	}

	if err := db.WithTx(ctx, nativeDB.Writer(), nil, func(txCtx context.Context, tx *sql.Tx) error {
		for _, step := range steps {
			stat, sErr := step(txCtx, legacyDB.Reader(), tx)
			if sErr != nil {
				return sErr
			}
			summary.Tables = append(summary.Tables, stat)
			summary.TotalLegacy += stat.LegacyRows
			summary.TotalNative += stat.NativeRows
			summary.TotalPruned += stat.PrunedRows
		}
		nowStr := time.Now().UTC().Format(time.RFC3339)
		_, metaErr := tx.ExecContext(txCtx,
			`INSERT OR REPLACE INTO _kintai_native_meta (key, value) VALUES ('schema_version', ?1), ('transformed_at', ?2)`,
			strconv.Itoa(NativeSchemaVersion), nowStr,
		)
		if metaErr != nil {
			return fmt.Errorf("write native meta: %w", metaErr)
		}
		return nil
	}); err != nil {
		return OptimizeSummary{}, fmt.Errorf("transform legacy to native: %w", err)
	}
	summary.CompletedAt = time.Now().UTC()
	return summary, nil
}

func tableExistsSQLite(ctx context.Context, conn *sql.DB, name string) (bool, error) {
	var cnt int
	err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?1`, name).Scan(&cnt)
	if err != nil {
		return false, fmt.Errorf("check table %s: %w", name, err)
	}
	return cnt > 0, nil
}

func transformEmployees(ctx context.Context, src *sql.DB, dst *sql.Tx) (NativeTableStat, error) {
	stat := NativeTableStat{LegacyTable: "PERSONAL", NativeTable: "employees"}
	if ok, err := tableExistsSQLite(ctx, src, "PERSONAL"); err != nil || !ok {
		return stat, err
	}
	rows, err := src.QueryContext(ctx, `
		SELECT PEFINR, PENR, COALESCE(PEGUELTIG_AB, ''), COALESCE(PEVNAME, ''), COALESCE(PENAME, ''),
		       COALESCE(PEMAIL, ''), COALESCE(PEAKTIV, 0), COALESCE(PEEIN, ''), PEAUS, PEGEB,
		       COALESCE(PEABT, ''), COALESCE(PEKST, ''), COALESCE(PEGRP, ''),
		       COALESCE(PEAUSWEIS, ''), COALESCE(PETERMINAL, ''),
		       COALESCE(PETARIF, 0), COALESCE(PEUG, 0), COALESCE(PEFEIER, 0)
		FROM PERSONAL`)
	if err != nil {
		return stat, fmt.Errorf("read PERSONAL: %w", err)
	}
	defer func() { _ = rows.Close() }()

	stmt, err := dst.PrepareContext(ctx, `
		INSERT OR REPLACE INTO employees (
			company_id, employee_id, effective_from, first_name, last_name, email, is_active,
			hired_on, terminated_on, birth_date, department, cost_center, team,
			badge_number, terminal_group, schedule_id, leave_policy_id, holiday_calendar_id
		) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14,?15,?16,?17,?18)`)
	if err != nil {
		return stat, fmt.Errorf("prepare employees insert: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	for rows.Next() {
		var finr, active, tariff, ug, feier int
		var penr float64
		var validFrom, vname, name, email, ein, abt, kst, grp, badge, termGrp string
		var aus, geb sql.NullString
		if scanErr := rows.Scan(
			&finr, &penr, &validFrom, &vname, &name, &email, &active, &ein, &aus, &geb,
			&abt, &kst, &grp, &badge, &termGrp, &tariff, &ug, &feier,
		); scanErr != nil {
			return stat, fmt.Errorf("scan PERSONAL: %w", scanErr)
		}
		stat.LegacyRows++
		if _, err := stmt.ExecContext(ctx,
			finr, int(math.Round(penr)), normalizeISODate(validFrom), strings.TrimSpace(vname), strings.TrimSpace(name),
			strings.TrimSpace(email), active, normalizeISODate(ein), nullableISODate(aus), nullableISODate(geb),
			strings.TrimSpace(abt), strings.TrimSpace(kst), strings.TrimSpace(grp),
			strings.TrimSpace(badge), strings.TrimSpace(termGrp), tariff, ug, feier,
		); err != nil {
			return stat, fmt.Errorf("insert employee: %w", err)
		}
		stat.NativeRows++
	}
	if err := rows.Err(); err != nil {
		return stat, fmt.Errorf("iterate PERSONAL: %w", err)
	}
	return stat, nil
}

func transformTimeCodes(ctx context.Context, src *sql.DB, dst *sql.Tx) (NativeTableStat, error) {
	stat := NativeTableStat{LegacyTable: "BSCHLUESSEL", NativeTable: "time_codes"}
	if ok, err := tableExistsSQLite(ctx, src, "BSCHLUESSEL"); err != nil || !ok {
		return stat, err
	}
	rows, err := src.QueryContext(ctx, `
		SELECT BSKN, COALESCE(BSBEZ, ''), COALESCE(BSEIN, ''), COALESCE(BSART, ''),
		       COALESCE(BSPK, ''), COALESCE(BSORUNDUNG, 0), COALESCE(BSOPAUSE, 0)
		FROM BSCHLUESSEL`)
	if err != nil {
		return stat, fmt.Errorf("read BSCHLUESSEL: %w", err)
	}
	defer func() { _ = rows.Close() }()

	stmt, err := dst.PrepareContext(ctx, `
		INSERT OR REPLACE INTO time_codes (code, name, unit, category, calendar_group, skip_rounding, skip_breaks)
		VALUES (?1,?2,?3,?4,?5,?6,?7)`)
	if err != nil {
		return stat, fmt.Errorf("prepare time_codes insert: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	for rows.Next() {
		var code, name, unit, cat, group string
		var skipR, skipB int
		if scanErr := rows.Scan(&code, &name, &unit, &cat, &group, &skipR, &skipB); scanErr != nil {
			return stat, fmt.Errorf("scan BSCHLUESSEL: %w", scanErr)
		}
		stat.LegacyRows++
		if _, err := stmt.ExecContext(ctx, strings.TrimSpace(code), strings.TrimSpace(name),
			strings.TrimSpace(unit), strings.TrimSpace(cat), strings.TrimSpace(group), skipR, skipB); err != nil {
			return stat, fmt.Errorf("insert time_code: %w", err)
		}
		stat.NativeRows++
	}
	if err := rows.Err(); err != nil {
		return stat, fmt.Errorf("iterate BSCHLUESSEL: %w", err)
	}
	return stat, nil
}

func transformTimesheets(ctx context.Context, src *sql.DB, dst *sql.Tx) (NativeTableStat, error) {
	stat := NativeTableStat{LegacyTable: "BUCHUNGEN", NativeTable: "timesheets"}
	if ok, err := tableExistsSQLite(ctx, src, "BUCHUNGEN"); err != nil || !ok {
		return stat, err
	}
	rows, err := src.QueryContext(ctx, `
		SELECT BUFINR, BUPENR, BUTAG, COALESCE(BUTP1, 0),
		       COALESCE(BUSOLL, ''), COALESCE(BUIST, ''), COALESCE(BUPAUSE, ''),
		       COALESCE(BUSALDO, ''), COALESCE(BUNV, ''), COALESCE(BUFEHLER, 0)
		FROM BUCHUNGEN`)
	if err != nil {
		return stat, fmt.Errorf("read BUCHUNGEN: %w", err)
	}
	defer func() { _ = rows.Close() }()

	stmt, err := dst.PrepareContext(ctx, `
		INSERT OR REPLACE INTO timesheets (
			company_id, employee_id, work_date, shift_id,
			scheduled_minutes, worked_minutes, break_minutes, balance_minutes, uncredited_minutes, error_code
		) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9,?10)`)
	if err != nil {
		return stat, fmt.Errorf("prepare timesheets insert: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	for rows.Next() {
		var finr, tp1, errCode int
		var penr float64
		var dayRaw, soll, ist, pause, saldo, nv string
		if scanErr := rows.Scan(&finr, &penr, &dayRaw, &tp1, &soll, &ist, &pause, &saldo, &nv, &errCode); scanErr != nil {
			return stat, fmt.Errorf("scan BUCHUNGEN: %w", scanErr)
		}
		stat.LegacyRows++
		if _, err := stmt.ExecContext(ctx,
			finr, int(math.Round(penr)), normalizeISODate(dayRaw), tp1,
			int(parseHHMM(soll)), int(parseHHMM(ist)), int(parseHHMM(pause)),
			int(parseHHMM(saldo)), int(parseHHMM(nv)), errCode,
		); err != nil {
			return stat, fmt.Errorf("insert timesheet: %w", err)
		}
		stat.NativeRows++
	}
	if err := rows.Err(); err != nil {
		return stat, fmt.Errorf("iterate BUCHUNGEN: %w", err)
	}
	return stat, nil
}

func transformTimeEntries(ctx context.Context, src *sql.DB, dst *sql.Tx) (NativeTableStat, error) {
	stat := NativeTableStat{LegacyTable: "BUZEITEN", NativeTable: "time_entries"}
	if ok, err := tableExistsSQLite(ctx, src, "BUZEITEN"); err != nil || !ok {
		return stat, err
	}
	rows, err := src.QueryContext(ctx, `
		SELECT BZFINR, BZPENR, BZTAG, BZLNR,
		       COALESCE(BZUK, ''), COALESCE(BZUG, ''), COALESCE(BZAK, ''), COALESCE(BZAG, ''),
		       COALESCE(BZIST, ''), COALESCE(BZPAUSE, ''), COALESCE(BZNV, ''),
		       COALESCE(BZBS, ''), COALESCE(BZFT, 0), COALESCE(BZLKZ, 0),
		       COALESCE(BZBEM, ''), COALESCE(BZAEND, '')
		FROM BUZEITEN`)
	if err != nil {
		return stat, fmt.Errorf("read BUZEITEN: %w", err)
	}
	defer func() { _ = rows.Close() }()

	ensureParentStmt, err := dst.PrepareContext(ctx, `
		INSERT OR IGNORE INTO timesheets (company_id, employee_id, work_date) VALUES (?1,?2,?3)`)
	if err != nil {
		return stat, fmt.Errorf("prepare timesheets stub insert: %w", err)
	}
	defer func() { _ = ensureParentStmt.Close() }()

	stmt, err := dst.PrepareContext(ctx, `
		INSERT OR REPLACE INTO time_entries (
			company_id, employee_id, work_date, sequence,
			raw_clock_in_min, raw_clock_out_min, clock_in_min, clock_out_min,
			worked_minutes, break_minutes, uncredited_minutes, time_code, crosses_midnight, note, updated_by
		) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14,?15)`)
	if err != nil {
		return stat, fmt.Errorf("prepare time_entries insert: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	for rows.Next() {
		var finr, lnr, nextDay, deleted int
		var penr float64
		var dayRaw, uk, ug, ak, ag, ist, pause, nv, bs, bem, aend string
		if scanErr := rows.Scan(
			&finr, &penr, &dayRaw, &lnr, &uk, &ug, &ak, &ag,
			&ist, &pause, &nv, &bs, &nextDay, &deleted, &bem, &aend,
		); scanErr != nil {
			return stat, fmt.Errorf("scan BUZEITEN: %w", scanErr)
		}
		stat.LegacyRows++
		if deleted != 0 {
			stat.PrunedRows++
			continue
		}
		empID := int(math.Round(penr))
		isoDay := normalizeISODate(dayRaw)
		if _, err := ensureParentStmt.ExecContext(ctx, finr, empID, isoDay); err != nil {
			return stat, fmt.Errorf("ensure parent timesheet: %w", err)
		}
		if _, err := stmt.ExecContext(ctx,
			finr, empID, isoDay, lnr,
			parseClockMinute(uk), parseClockMinute(ug), parseClockMinute(ak), parseClockMinute(ag),
			int(parseHHMM(ist)), int(parseHHMM(pause)), int(parseHHMM(nv)),
			strings.TrimSpace(bs), nextDay, strings.TrimSpace(bem), strings.TrimSpace(aend),
		); err != nil {
			return stat, fmt.Errorf("insert time_entry: %w", err)
		}
		stat.NativeRows++
	}
	if err := rows.Err(); err != nil {
		return stat, fmt.Errorf("iterate BUZEITEN: %w", err)
	}
	return stat, nil
}

func transformBreakEntries(ctx context.Context, src *sql.DB, dst *sql.Tx) (NativeTableStat, error) {
	stat := NativeTableStat{LegacyTable: "BUPAUSEN", NativeTable: "break_entries"}
	if ok, err := tableExistsSQLite(ctx, src, "BUPAUSEN"); err != nil || !ok {
		return stat, err
	}
	rows, err := src.QueryContext(ctx, `
		SELECT BPFINR, BPPENR, BPTAG, BPLNR,
		       COALESCE(BPVON, ''), COALESCE(BPBIS, ''), COALESCE(BPZEIT, ''),
		       COALESCE(BPLKZ, 0), COALESCE(BPBEM, ''), COALESCE(BPAEND, '')
		FROM BUPAUSEN`)
	if err != nil {
		return stat, fmt.Errorf("read BUPAUSEN: %w", err)
	}
	defer func() { _ = rows.Close() }()

	ensureParentStmt, err := dst.PrepareContext(ctx, `
		INSERT OR IGNORE INTO timesheets (company_id, employee_id, work_date) VALUES (?1,?2,?3)`)
	if err != nil {
		return stat, fmt.Errorf("prepare timesheets stub for breaks: %w", err)
	}
	defer func() { _ = ensureParentStmt.Close() }()

	stmt, err := dst.PrepareContext(ctx, `
		INSERT OR REPLACE INTO break_entries (
			company_id, employee_id, work_date, sequence, start_min, end_min, duration_minutes, note, updated_by
		) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9)`)
	if err != nil {
		return stat, fmt.Errorf("prepare break_entries insert: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	for rows.Next() {
		var finr, lnr, deleted int
		var penr float64
		var dayRaw, von, bis, zeit, bem, aend string
		if scanErr := rows.Scan(&finr, &penr, &dayRaw, &lnr, &von, &bis, &zeit, &deleted, &bem, &aend); scanErr != nil {
			return stat, fmt.Errorf("scan BUPAUSEN: %w", scanErr)
		}
		stat.LegacyRows++
		if deleted != 0 {
			stat.PrunedRows++
			continue
		}
		empID := int(math.Round(penr))
		isoDay := normalizeISODate(dayRaw)
		if _, err := ensureParentStmt.ExecContext(ctx, finr, empID, isoDay); err != nil {
			return stat, fmt.Errorf("ensure parent timesheet for break: %w", err)
		}
		if _, err := stmt.ExecContext(ctx,
			finr, empID, isoDay, lnr,
			parseClockMinute(von), parseClockMinute(bis), int(parseHHMM(zeit)),
			strings.TrimSpace(bem), strings.TrimSpace(aend),
		); err != nil {
			return stat, fmt.Errorf("insert break_entry: %w", err)
		}
		stat.NativeRows++
	}
	if err := rows.Err(); err != nil {
		return stat, fmt.Errorf("iterate BUPAUSEN: %w", err)
	}
	return stat, nil
}

func transformCalendarEventsSparse(ctx context.Context, src *sql.DB, dst *sql.Tx) (NativeTableStat, error) {
	stat := NativeTableStat{LegacyTable: "PERSONENKALENDER", NativeTable: "calendar_events"}
	if ok, err := tableExistsSQLite(ctx, src, "PERSONENKALENDER"); err != nil || !ok {
		return stat, err
	}
	rows, err := src.QueryContext(ctx, `SELECT PKFINR, PKPENR, PKDATUM, COALESCE(PKBS1, ''), COALESCE(PKBS2, '') FROM PERSONENKALENDER`)
	if err != nil {
		return stat, fmt.Errorf("read PERSONENKALENDER: %w", err)
	}
	defer func() { _ = rows.Close() }()

	stmt, err := dst.PrepareContext(ctx, `
		INSERT OR REPLACE INTO calendar_events (company_id, employee_id, event_date, primary_code, secondary_code)
		VALUES (?1,?2,?3,?4,?5)`)
	if err != nil {
		return stat, fmt.Errorf("prepare calendar_events insert: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	for rows.Next() {
		var finr int
		var penr float64
		var rawDate, c1, c2 string
		if scanErr := rows.Scan(&finr, &penr, &rawDate, &c1, &c2); scanErr != nil {
			return stat, fmt.Errorf("scan PERSONENKALENDER: %w", scanErr)
		}
		stat.LegacyRows++
		c1 = strings.TrimSpace(c1)
		c2 = strings.TrimSpace(c2)
		if c1 == "" && c2 == "" {
			stat.PrunedRows++
			continue
		}
		if _, err := stmt.ExecContext(ctx, finr, int(math.Round(penr)), normalizeISODate(rawDate), c1, c2); err != nil {
			return stat, fmt.Errorf("insert calendar_event: %w", err)
		}
		stat.NativeRows++
	}
	if err := rows.Err(); err != nil {
		return stat, fmt.Errorf("iterate PERSONENKALENDER: %w", err)
	}
	return stat, nil
}

func transformTimeBalancesCompact(ctx context.Context, src *sql.DB, dst *sql.Tx) (NativeTableStat, error) {
	stat := NativeTableStat{LegacyTable: "ZEITKONTENWERTE", NativeTable: "time_balances"}
	if ok, err := tableExistsSQLite(ctx, src, "ZEITKONTENWERTE"); err != nil || !ok {
		return stat, err
	}
	rows, err := src.QueryContext(ctx, `
		SELECT ZWFINR, ZWPENR, ZWJAHR, ZWMON, ZWZKT, COALESCE(ZWWV, ''), COALESCE(ZWM, ''), COALESCE(ZWMK, '')
		FROM ZEITKONTENWERTE`)
	if err != nil {
		return stat, fmt.Errorf("read ZEITKONTENWERTE: %w", err)
	}
	defer func() { _ = rows.Close() }()

	stmt, err := dst.PrepareContext(ctx, `
		INSERT OR REPLACE INTO time_balances (
			company_id, employee_id, year, month, account_id, carryover_minutes, monthly_minutes, capped_minutes
		) VALUES (?1,?2,?3,?4,?5,?6,?7,?8)`)
	if err != nil {
		return stat, fmt.Errorf("prepare time_balances insert: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	for rows.Next() {
		var finr, yr, mon, acct int
		var penr float64
		var wv, m, mk string
		if scanErr := rows.Scan(&finr, &penr, &yr, &mon, &acct, &wv, &m, &mk); scanErr != nil {
			return stat, fmt.Errorf("scan ZEITKONTENWERTE: %w", scanErr)
		}
		stat.LegacyRows++
		wvMin, mMin, mkMin := int(parseHHMM(wv)), int(parseHHMM(m)), int(parseHHMM(mk))
		if acct >= scratchAccountFloor || (wvMin == 0 && mMin == 0 && mkMin == 0) {
			stat.PrunedRows++
			continue
		}
		if _, err := stmt.ExecContext(ctx, finr, int(math.Round(penr)), yr, mon, acct, wvMin, mMin, mkMin); err != nil {
			return stat, fmt.Errorf("insert time_balance: %w", err)
		}
		stat.NativeRows++
	}
	if err := rows.Err(); err != nil {
		return stat, fmt.Errorf("iterate ZEITKONTENWERTE: %w", err)
	}
	return stat, nil
}

func transformLeaveBalances(ctx context.Context, src *sql.DB, dst *sql.Tx) (NativeTableStat, error) {
	stat := NativeTableStat{LegacyTable: "URLAUB", NativeTable: "leave_balances"}
	if ok, err := tableExistsSQLite(ctx, src, "URLAUB"); err != nil || !ok {
		return stat, err
	}
	rows, err := src.QueryContext(ctx, `
		SELECT URFINR, URPENR, URJAHR,
		       COALESCE(URRVJ, 0), COALESCE(URVG, 0), COALESCE(URKO, 0), COALESCE(URAN, 0),
		       COALESCE(URVERFR, 0), COALESCE(URGE, 0), COALESCE(URGP, 0), COALESCE(URREST, 0),
		       COALESCE(URAEND, '')
		FROM URLAUB`)
	if err != nil {
		return stat, fmt.Errorf("read URLAUB: %w", err)
	}
	defer func() { _ = rows.Close() }()

	stmt, err := dst.PrepareContext(ctx, `
		INSERT OR REPLACE INTO leave_balances (
			company_id, employee_id, year,
			carryover_centidays, entitlement_centidays, adjustment_centidays,
			annual_total_centidays, expired_centidays, used_centidays,
			planned_centidays, remaining_centidays, updated_by
		) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12)`)
	if err != nil {
		return stat, fmt.Errorf("prepare leave_balances insert: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	for rows.Next() {
		var finr, yr int
		var penr, rvj, vg, ko, an, verfr, ge, gp, rest float64
		var aend string
		if scanErr := rows.Scan(&finr, &penr, &yr, &rvj, &vg, &ko, &an, &verfr, &ge, &gp, &rest, &aend); scanErr != nil {
			return stat, fmt.Errorf("scan URLAUB: %w", scanErr)
		}
		stat.LegacyRows++
		if _, err := stmt.ExecContext(ctx,
			finr, int(math.Round(penr)), yr,
			toCenti(rvj), toCenti(vg), toCenti(ko), toCenti(an),
			toCenti(verfr), toCenti(ge), toCenti(gp), toCenti(rest), strings.TrimSpace(aend),
		); err != nil {
			return stat, fmt.Errorf("insert leave_balance: %w", err)
		}
		stat.NativeRows++
	}
	if err := rows.Err(); err != nil {
		return stat, fmt.Errorf("iterate URLAUB: %w", err)
	}
	return stat, nil
}

func transformLeaveRequests(ctx context.Context, src *sql.DB, dst *sql.Tx) (NativeTableStat, error) {
	stat := NativeTableStat{LegacyTable: "ANTRAEGE", NativeTable: "leave_requests"}
	if ok, err := tableExistsSQLite(ctx, src, "ANTRAEGE"); err != nil || !ok {
		return stat, err
	}
	rows, err := src.QueryContext(ctx, `
		SELECT ANID, ANFINR, ANPENR, ANDATUMVON, ANDATUMBIS, COALESCE(ANBUCHUNGSSCHLUESSEL, ''),
		       ANAKTUELLEEBENE, ANZIELEBENE, ANSTORNID, COALESCE(ANGRUND, ''),
		       COALESCE(ANSOLLZEIT, 1), COALESCE(ANFEIERTAG, 0), COALESCE(ANSAMSTAG, 0), COALESCE(ANSONNTAG, 0)
		FROM ANTRAEGE`)
	if err != nil {
		return stat, fmt.Errorf("read ANTRAEGE: %w", err)
	}
	defer func() { _ = rows.Close() }()

	stmt, err := dst.PrepareContext(ctx, `
		INSERT OR REPLACE INTO leave_requests (
			id, company_id, employee_id, start_date, end_date, time_code,
			current_step, target_step, cancels_request_id, reason,
			workdays_only, include_holidays, include_saturdays, include_sundays
		) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14)`)
	if err != nil {
		return stat, fmt.Errorf("prepare leave_requests insert: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	for rows.Next() {
		var id int64
		var finr, curLvl, tgtLvl, soll, hol, sat, sun int
		var penr float64
		var fromRaw, toRaw, code, reason string
		var cancelID sql.NullInt64
		if scanErr := rows.Scan(
			&id, &finr, &penr, &fromRaw, &toRaw, &code,
			&curLvl, &tgtLvl, &cancelID, &reason, &soll, &hol, &sat, &sun,
		); scanErr != nil {
			return stat, fmt.Errorf("scan ANTRAEGE: %w", scanErr)
		}
		stat.LegacyRows++
		var cancelVal any
		if cancelID.Valid {
			cancelVal = cancelID.Int64
		}
		if _, err := stmt.ExecContext(ctx,
			id, finr, int(math.Round(penr)), normalizeISODate(fromRaw), normalizeISODate(toRaw),
			strings.TrimSpace(code), curLvl, tgtLvl, cancelVal, strings.TrimSpace(reason),
			soll, hol, sat, sun,
		); err != nil {
			return stat, fmt.Errorf("insert leave_request: %w", err)
		}
		stat.NativeRows++
	}
	if err := rows.Err(); err != nil {
		return stat, fmt.Errorf("iterate ANTRAEGE: %w", err)
	}
	return stat, nil
}

func transformLeaveRequestEvents(ctx context.Context, src *sql.DB, dst *sql.Tx) (NativeTableStat, error) {
	stat := NativeTableStat{LegacyTable: "ANTRAGBEARBEITUNGHISTORY", NativeTable: "leave_request_events"}
	if ok, err := tableExistsSQLite(ctx, src, "ANTRAGBEARBEITUNGHISTORY"); err != nil || !ok {
		return stat, err
	}
	rows, err := src.QueryContext(ctx, `
		SELECT ABHID, ABHANTRAGSID, COALESCE(ABHBEARBEITERWBID, 0), COALESCE(ABHEBENE, 0),
		       COALESCE(ABHDATUM, ''), COALESCE(ABHGRUND, '')
		FROM ANTRAGBEARBEITUNGHISTORY`)
	if err != nil {
		return stat, fmt.Errorf("read ANTRAGBEARBEITUNGHISTORY: %w", err)
	}
	defer func() { _ = rows.Close() }()

	parentExistsStmt, err := dst.PrepareContext(ctx, `SELECT 1 FROM leave_requests WHERE id = ?1`)
	if err != nil {
		return stat, fmt.Errorf("prepare leave_requests parent check: %w", err)
	}
	defer func() { _ = parentExistsStmt.Close() }()

	stmt, err := dst.PrepareContext(ctx, `
		INSERT OR REPLACE INTO leave_request_events (id, request_id, actor_user_id, step, occurred_at, comment)
		VALUES (?1,?2,?3,?4,?5,?6)`)
	if err != nil {
		return stat, fmt.Errorf("prepare leave_request_events insert: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	for rows.Next() {
		var id, reqID, actorID int64
		var step int
		var occurredAt, comment string
		if scanErr := rows.Scan(&id, &reqID, &actorID, &step, &occurredAt, &comment); scanErr != nil {
			return stat, fmt.Errorf("scan ANTRAGBEARBEITUNGHISTORY: %w", scanErr)
		}
		stat.LegacyRows++
		var exists int
		if checkErr := parentExistsStmt.QueryRowContext(ctx, reqID).Scan(&exists); checkErr != nil {
			stat.PrunedRows++
			continue
		}
		if _, err := stmt.ExecContext(ctx, id, reqID, actorID, step, strings.TrimSpace(occurredAt), strings.TrimSpace(comment)); err != nil {
			return stat, fmt.Errorf("insert leave_request_event: %w", err)
		}
		stat.NativeRows++
	}
	if err := rows.Err(); err != nil {
		return stat, fmt.Errorf("iterate ANTRAGBEARBEITUNGHISTORY: %w", err)
	}
	return stat, nil
}

func parseHHMM(raw string) domain.Minutes {
	m, err := domain.ParseHHMM(raw)
	if err != nil {
		return 0
	}
	return m
}

func parseClockMinute(raw string) int {
	s := strings.TrimSpace(raw)
	if s == "" {
		return unsetClockMinute
	}
	m, err := domain.ParseHHMM(s)
	if err != nil {
		return unsetClockMinute
	}
	return int(m)
}

func toCenti(v float64) int64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return int64(math.Round(v * centiScaleFloat))
}

func normalizeISODate(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) == pkDateLen && !strings.Contains(s, "-") {
		return s[:4] + "-" + s[4:6] + "-" + s[6:8]
	}
	if len(s) >= isoDateLen {
		return s[:isoDateLen]
	}
	return s
}

func nullableISODate(ns sql.NullString) any {
	if !ns.Valid {
		return nil
	}
	d := normalizeISODate(ns.String)
	if d == "" || strings.HasPrefix(d, "1900-") {
		return nil
	}
	return d
}
