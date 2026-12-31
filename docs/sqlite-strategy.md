# Two-Tier Local SQLite Database Strategy

`kintai` adopts a two-tier pure-Go SQLite (`modernc.org/sqlite`, WAL mode, split reader/writer pools, `VACUUM INTO` hot backups) strategy modeled after `okuri`:

## Tier 1 — Legacy-Mirror SQLite (`kintai-legacy.db`)

**Purpose:** Zero-data-loss 1:1 mirror of the source SQL Server database for parallel validation, online catch-up (`mssql+sync`), SHA-256 verification, and long-term read-only archival of all dormant/legacy tables.

- Introspects **every** user table in the source database (both active and dormant).
- Preserves original table/column names, ordering, and lossless SQL Server type metadata in `_kintai_schema_meta`.
- Tracks resumable checkpoints and `rowversion` delta watermarks in `_kintai_sync_state`.
- Remains permanently inspectable and exportable (`RoleAdmin` archive explorer via `tblx`).

```bash
kintai migrate init    --config config.yaml
kintai migrate sync    --config config.yaml
kintai migrate verify  --config config.yaml
kintai migrate cutover --config config.yaml --backup /var/lib/kintai/pre-cutover.db
```

## Tier 2 — Native Optimized `kintai` SQLite (`kintai-native.db`)

**Purpose:** Compact, strictly typed, foreign-key-enforced operational SQLite database using conventional English HR/time-tracking table and column names after cutting over from the legacy schema.

### Modernized Table Mapping

| Legacy Table | Native Table | Key Columns |
|---|---|---|
| `PERSONAL` | `employees` | `company_id`, `employee_id`, `effective_from`, `first_name`, `last_name`, `email`, `is_active`, `hired_on`, `terminated_on`, `department`, `cost_center`, `team` |
| `WEBBENUTZER` | `users` | `id`, `company_id`, `employee_id`, `username`, `is_active`, `role_id` |
| `WEBFREIGABE` | `approval_chains` | `company_id`, `employee_id`, `workflow_type`, `step`, `approver_id`, `delegate_id` |
| `BSCHLUESSEL` | `time_codes` | `code`, `name`, `unit`, `category`, `calendar_group`, `skip_rounding`, `skip_breaks` |
| `BUCHUNGEN` | `timesheets` | `company_id`, `employee_id`, `work_date`, `shift_id`, `scheduled_minutes`, `worked_minutes`, `break_minutes`, `balance_minutes`, `error_code` |
| `BUZEITEN` | `time_entries` | `company_id`, `employee_id`, `work_date`, `sequence`, `raw_clock_in_min`, `raw_clock_out_min`, `clock_in_min`, `clock_out_min`, `worked_minutes`, `time_code`, `crosses_midnight`, `updated_by` |
| `BUPAUSEN` | `break_entries` | `company_id`, `employee_id`, `work_date`, `sequence`, `start_min`, `end_min`, `duration_minutes`, `note`, `updated_by` |
| `PERSONENKALENDER` | `calendar_events` | `company_id`, `employee_id`, `event_date`, `primary_code`, `secondary_code` (sparse — omits empty days) |
| `ZEITKONTENWERTE` | `time_balances` | `company_id`, `employee_id`, `year`, `month`, `account_id`, `carryover_minutes`, `monthly_minutes`, `capped_minutes` |
| `URLAUB` | `leave_balances` | `company_id`, `employee_id`, `year`, `carryover_centidays`, `entitlement_centidays`, `adjustment_centidays`, `used_centidays`, `planned_centidays`, `remaining_centidays` |
| `ANTRAEGE` | `leave_requests` | `id`, `company_id`, `employee_id`, `start_date`, `end_date`, `time_code`, `current_step`, `target_step`, `cancels_request_id`, `reason` |
| `ANTRAGBEARBEITUNGHISTORY` | `leave_request_events` | `id`, `request_id`, `actor_user_id`, `step`, `occurred_at`, `comment` |

### Key Schema Optimizations

1. **`STRICT` + `WITHOUT ROWID` Composite B-Trees:** Enforces strict SQLite typing and domain `CHECK` constraints across all 12 tables while eliminating duplicate `sqlite_autoindex_*` B-trees on composite-PK tables (~32% smaller and faster employee date-range scans).
2. **Integer Employee Keys (`INTEGER` vs legacy `FLOAT`):** Normalizes all employee identifiers to `INTEGER`, enabling clean composite primary keys and `ON DELETE CASCADE` foreign keys.
3. **Exact Fixed-Point Integers (`*_minutes`, `*_min`, `*_centidays`):** Replaces legacy `"HH:MM"` `varchar` durations and clock times with `INTEGER` minutes (`-1` for unset clock times) and legacy IEEE-754 `REAL` leave balances with exact `INTEGER` `CentiDays` (`100 == 1.00` day).
4. **Sparse Calendar & Compact Balances:** Drops empty placeholder calendar days (~81% reduction), soft-deleted `BUZEITEN`/`BUPAUSEN` rows, scratch accounts (`>= 9000`), all-zero monthly balances, and legacy 51-column daily string matrices.
5. **Covering & Partial Indexes + Deferred Indexing + `ANALYZE`:** Builds all secondary indexes *after* bulk loading (`migrate/sql/native_indexes.sql`), uses a 100% index-only covering index on `calendar_events` for the Presence Board, partial indexes for errors/open requests/emails/badges, sets `PRAGMA user_version`, and runs `ANALYZE; PRAGMA optimize;` so `sqlite_stat1` is populated immediately.
6. **Runtime SQLite PRAGMAs (`db/sqlite.go`):** WAL mode, `synchronous(NORMAL)`, `foreign_keys(1)`, 32 MiB `cache_size`, `temp_store(MEMORY)`, and 256 MiB `mmap_size` on the concurrent read-only pool.

```bash
kintai migrate optimize --legacy /var/lib/kintai/kintai-legacy.db --out /var/lib/kintai/kintai-native.db
```
