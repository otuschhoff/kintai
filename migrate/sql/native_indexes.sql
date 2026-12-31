-- kintai Tier-2 Native SQLite Schema — Secondary, Partial & Covering Indexes
-- Applied after bulk loading so B-trees are built sequentially with zero fragmentation.

-- Directory & authentication lookups
CREATE INDEX IF NOT EXISTS idx_employees_active_name
	ON employees (is_active, last_name, first_name);
CREATE INDEX IF NOT EXISTS idx_employees_department
	ON employees (department, is_active);
CREATE INDEX IF NOT EXISTS idx_employees_email
	ON employees (LOWER(email)) WHERE email <> '';
CREATE INDEX IF NOT EXISTS idx_employees_badge
	ON employees (badge_number) WHERE badge_number <> '';

CREATE INDEX IF NOT EXISTS idx_users_username
	ON users (LOWER(username));
CREATE INDEX IF NOT EXISTS idx_users_employee
	ON users (company_id, employee_id);

-- Manager & delegate approval scoping
CREATE INDEX IF NOT EXISTS idx_approval_chains_approver
	ON approval_chains (workflow_type, approver_id);
CREATE INDEX IF NOT EXISTS idx_approval_chains_delegate
	ON approval_chains (workflow_type, delegate_id) WHERE delegate_id > 0;

-- HR booking-error triage (partial index: only error rows)
CREATE INDEX IF NOT EXISTS idx_timesheets_errors
	ON timesheets (work_date DESC, company_id, employee_id) WHERE error_code <> 0;

-- Presence Board covering index (WITHOUT ROWID PK automatically appends company_id, employee_id, event_date)
CREATE INDEX IF NOT EXISTS idx_calendar_events_date
	ON calendar_events (event_date, primary_code, secondary_code);

-- Company-wide HR monthly account reporting
CREATE INDEX IF NOT EXISTS idx_time_balances_period
	ON time_balances (year, month, account_id);

-- Employee leave history & open approval queue
CREATE INDEX IF NOT EXISTS idx_leave_requests_employee
	ON leave_requests (company_id, employee_id, start_date DESC);
CREATE INDEX IF NOT EXISTS idx_leave_requests_open
	ON leave_requests (current_step, company_id, employee_id) WHERE current_step >= 0;

CREATE INDEX IF NOT EXISTS idx_leave_request_events_req
	ON leave_request_events (request_id, occurred_at);
