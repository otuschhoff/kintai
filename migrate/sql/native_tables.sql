-- kintai Tier-2 Native SQLite Schema — Tables
-- Enforces SQLite STRICT typing, WITHOUT ROWID clustered composite B-trees,
-- domain CHECK invariants, and ON DELETE CASCADE referential integrity.

-- ============================================================================
-- Metadata
-- ============================================================================

CREATE TABLE IF NOT EXISTS _kintai_native_meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
) STRICT, WITHOUT ROWID;

-- ============================================================================
-- Directory & Access Control
-- ============================================================================

CREATE TABLE IF NOT EXISTS employees (
	company_id          INTEGER NOT NULL,
	employee_id         INTEGER NOT NULL,
	effective_from      TEXT    NOT NULL,
	first_name          TEXT    NOT NULL DEFAULT '',
	last_name           TEXT    NOT NULL DEFAULT '',
	email               TEXT    NOT NULL DEFAULT '',
	is_active           INTEGER NOT NULL DEFAULT 1 CHECK (is_active IN (0, 1)),
	hired_on            TEXT    NOT NULL DEFAULT '',
	terminated_on       TEXT,
	birth_date          TEXT,
	department          TEXT    NOT NULL DEFAULT '',
	cost_center         TEXT    NOT NULL DEFAULT '',
	team                TEXT    NOT NULL DEFAULT '',
	badge_number        TEXT    NOT NULL DEFAULT '',
	terminal_group      TEXT    NOT NULL DEFAULT '',
	schedule_id         INTEGER NOT NULL DEFAULT 0,
	leave_policy_id     INTEGER NOT NULL DEFAULT 0,
	holiday_calendar_id INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (company_id, employee_id, effective_from)
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS users (
	id          INTEGER PRIMARY KEY,
	company_id  INTEGER NOT NULL,
	employee_id INTEGER NOT NULL,
	username    TEXT    NOT NULL,
	is_active   INTEGER NOT NULL DEFAULT 1 CHECK (is_active IN (0, 1)),
	role_id     INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE TABLE IF NOT EXISTS approval_chains (
	company_id           INTEGER NOT NULL,
	employee_id          INTEGER NOT NULL,
	workflow_type        INTEGER NOT NULL,
	step                 INTEGER NOT NULL CHECK (step >= 1),
	approver_id          INTEGER NOT NULL,
	delegate_id          INTEGER NOT NULL DEFAULT 0,
	requests_only        INTEGER NOT NULL DEFAULT 0 CHECK (requests_only IN (0, 1)),
	require_target_hours INTEGER NOT NULL DEFAULT 0 CHECK (require_target_hours IN (0, 1)),
	PRIMARY KEY (company_id, employee_id, workflow_type, step)
) STRICT, WITHOUT ROWID;

-- ============================================================================
-- Reference Catalog
-- ============================================================================

CREATE TABLE IF NOT EXISTS time_codes (
	code           TEXT    PRIMARY KEY,
	name           TEXT    NOT NULL DEFAULT '',
	unit           TEXT    NOT NULL DEFAULT '',
	category       TEXT    NOT NULL DEFAULT '',
	calendar_group TEXT    NOT NULL DEFAULT '',
	skip_rounding  INTEGER NOT NULL DEFAULT 0 CHECK (skip_rounding IN (0, 1)),
	skip_breaks    INTEGER NOT NULL DEFAULT 0 CHECK (skip_breaks IN (0, 1))
) STRICT, WITHOUT ROWID;

-- ============================================================================
-- Attendance & Timesheets
-- ============================================================================

CREATE TABLE IF NOT EXISTS timesheets (
	company_id         INTEGER NOT NULL,
	employee_id        INTEGER NOT NULL,
	work_date          TEXT    NOT NULL,
	shift_id           INTEGER NOT NULL DEFAULT 0,
	scheduled_minutes  INTEGER NOT NULL DEFAULT 0,
	worked_minutes     INTEGER NOT NULL DEFAULT 0,
	break_minutes      INTEGER NOT NULL DEFAULT 0,
	balance_minutes    INTEGER NOT NULL DEFAULT 0,
	uncredited_minutes INTEGER NOT NULL DEFAULT 0,
	error_code         INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (company_id, employee_id, work_date)
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS time_entries (
	company_id         INTEGER NOT NULL,
	employee_id        INTEGER NOT NULL,
	work_date          TEXT    NOT NULL,
	sequence           INTEGER NOT NULL CHECK (sequence >= 0),
	raw_clock_in_min   INTEGER NOT NULL DEFAULT -1 CHECK (raw_clock_in_min >= -1),
	raw_clock_out_min  INTEGER NOT NULL DEFAULT -1 CHECK (raw_clock_out_min >= -1),
	clock_in_min       INTEGER NOT NULL DEFAULT -1 CHECK (clock_in_min >= -1),
	clock_out_min      INTEGER NOT NULL DEFAULT -1 CHECK (clock_out_min >= -1),
	worked_minutes     INTEGER NOT NULL DEFAULT 0,
	break_minutes      INTEGER NOT NULL DEFAULT 0,
	uncredited_minutes INTEGER NOT NULL DEFAULT 0,
	time_code          TEXT    NOT NULL DEFAULT '',
	crosses_midnight   INTEGER NOT NULL DEFAULT 0 CHECK (crosses_midnight IN (0, 1)),
	note               TEXT    NOT NULL DEFAULT '',
	updated_by         TEXT    NOT NULL DEFAULT '',
	PRIMARY KEY (company_id, employee_id, work_date, sequence),
	FOREIGN KEY (company_id, employee_id, work_date)
		REFERENCES timesheets (company_id, employee_id, work_date) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS break_entries (
	company_id       INTEGER NOT NULL,
	employee_id      INTEGER NOT NULL,
	work_date        TEXT    NOT NULL,
	sequence         INTEGER NOT NULL CHECK (sequence >= 0),
	start_min        INTEGER NOT NULL DEFAULT -1 CHECK (start_min >= -1),
	end_min          INTEGER NOT NULL DEFAULT -1 CHECK (end_min >= -1),
	duration_minutes INTEGER NOT NULL DEFAULT 0,
	note             TEXT    NOT NULL DEFAULT '',
	updated_by       TEXT    NOT NULL DEFAULT '',
	PRIMARY KEY (company_id, employee_id, work_date, sequence),
	FOREIGN KEY (company_id, employee_id, work_date)
		REFERENCES timesheets (company_id, employee_id, work_date) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;

-- ============================================================================
-- Calendar & Periodic Balances
-- ============================================================================

CREATE TABLE IF NOT EXISTS calendar_events (
	company_id     INTEGER NOT NULL,
	employee_id    INTEGER NOT NULL,
	event_date     TEXT    NOT NULL,
	primary_code   TEXT    NOT NULL DEFAULT '',
	secondary_code TEXT    NOT NULL DEFAULT '',
	PRIMARY KEY (company_id, employee_id, event_date)
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS time_balances (
	company_id        INTEGER NOT NULL,
	employee_id       INTEGER NOT NULL,
	year              INTEGER NOT NULL CHECK (year BETWEEN 1900 AND 2200),
	month             INTEGER NOT NULL CHECK (month BETWEEN 1 AND 12),
	account_id        INTEGER NOT NULL,
	carryover_minutes INTEGER NOT NULL DEFAULT 0,
	monthly_minutes   INTEGER NOT NULL DEFAULT 0,
	capped_minutes    INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (company_id, employee_id, year, month, account_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS leave_balances (
	company_id             INTEGER NOT NULL,
	employee_id            INTEGER NOT NULL,
	year                   INTEGER NOT NULL CHECK (year BETWEEN 1900 AND 2200),
	carryover_centidays    INTEGER NOT NULL DEFAULT 0,
	entitlement_centidays  INTEGER NOT NULL DEFAULT 0,
	adjustment_centidays   INTEGER NOT NULL DEFAULT 0,
	annual_total_centidays INTEGER NOT NULL DEFAULT 0,
	expired_centidays      INTEGER NOT NULL DEFAULT 0,
	used_centidays         INTEGER NOT NULL DEFAULT 0,
	planned_centidays      INTEGER NOT NULL DEFAULT 0,
	remaining_centidays    INTEGER NOT NULL DEFAULT 0,
	updated_by             TEXT    NOT NULL DEFAULT '',
	PRIMARY KEY (company_id, employee_id, year)
) STRICT, WITHOUT ROWID;

-- ============================================================================
-- Leave Workflows
-- ============================================================================

CREATE TABLE IF NOT EXISTS leave_requests (
	id                 INTEGER PRIMARY KEY,
	company_id         INTEGER NOT NULL,
	employee_id        INTEGER NOT NULL,
	start_date         TEXT    NOT NULL,
	end_date           TEXT    NOT NULL,
	time_code          TEXT    NOT NULL,
	current_step       INTEGER NOT NULL,
	target_step        INTEGER NOT NULL,
	cancels_request_id INTEGER,
	reason             TEXT    NOT NULL DEFAULT '',
	workdays_only      INTEGER NOT NULL DEFAULT 1 CHECK (workdays_only IN (0, 1)),
	include_holidays   INTEGER NOT NULL DEFAULT 0 CHECK (include_holidays IN (0, 1)),
	include_saturdays  INTEGER NOT NULL DEFAULT 0 CHECK (include_saturdays IN (0, 1)),
	include_sundays    INTEGER NOT NULL DEFAULT 0 CHECK (include_sundays IN (0, 1)),
	CHECK (end_date >= start_date)
) STRICT;

CREATE TABLE IF NOT EXISTS leave_request_events (
	id            INTEGER PRIMARY KEY,
	request_id    INTEGER NOT NULL,
	actor_user_id INTEGER NOT NULL,
	step          INTEGER NOT NULL,
	occurred_at   TEXT    NOT NULL,
	comment       TEXT    NOT NULL DEFAULT '',
	FOREIGN KEY (request_id) REFERENCES leave_requests (id) ON DELETE CASCADE
) STRICT;
