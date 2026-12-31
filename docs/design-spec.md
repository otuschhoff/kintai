# `kintai` (勤怠) — Clean-Room Design & Implementation Specification

**Module:** `github.com/otuschhoff/kintai`  
**Target Runtime:** Go `1.27+` (`CGO_ENABLED=0` static binary) + Svelte `5` / TypeScript / Tailwind CSS `v4` SPA (embedded via `//go:embed`)  
**Status:** Design Specification (LLM-Executable)  

---

## 1. Objective & Architectural Boundary

`kintai` (*attendance / time & leave management*) is a clean-room, single-binary Go web application with an embedded Svelte 5 SPA that replaces three end-of-life legacy components in an enterprise time-attendance stack:

1. **Legacy Java Web Portal** (end-of-life servlet container & GWT web portal)
2. **Legacy ASP.NET SOAP Calculation & Reporting Web Service** (calculation bridge, RDLC PDF renderer, and unauthenticated license/connection-string endpoint)
3. **Legacy Windows Desktop HR Administration Fat Client** (direct workstation-to-SQL administrative client)

### 1.1 Clear Architectural Boundary with `seki`

`kintai` is designed as a direct sibling to `seki` (the physical access-control daemon and background time-engine) and `okuri` (dispatch & shipping). **Responsibilities are strictly partitioned so zero hardware protocol code or background engine loops are duplicated:**

| Responsibility | Owner | Notes |
|---|---|---|
| Physical terminals, UDP hardware protocol, door access profiles, terminal keepalive, delta badge provisioning | **`seki`** | `kintai` never opens UDP sockets or speaks terminal wire protocols. |
| Background `TimeEngine` workers: `pc_clock` (`STEMPELUNGEN` ingestion), `day_calc` (`BUCHUNGEN`/`BUPAUSEN`/`TAGESPLAENE`/`RUNDUNGEN`), `tariff_calc` (`TARIFLOGIK` → `ZEITKONTENWERTE`), `target_check` (nightly target-time check + holiday sync), `portal_workflow` (`ANTRAEGE`/`BUCHUNGSANTRAEGE` committers), `digest_mailer`, `badge_export`, `sync_trigger` (`FLAGS 5555/5556` + `AUSWEISWARTESCHLANGE`) | **`seki`** | During hybrid/shared-DB operation, `seki` remains the single authoritative background processor. |
| Employee self-service web UI (dashboard, timesheet, balances, virtual PC clock-in/out, leave/absence requests, time-booking correction requests, presence board) | **`kintai`** | Mobile-friendly responsive SPA, bilingual EN/DE, Dark + Light mode. |
| Manager self-service web UI (multi-level approval queue, substitute delegation, team presence board, team absence reports) | **`kintai`** | Scoped strictly to direct/substitute reports and visibility groups. |
| HR & System Administration web UI (individual day/pause correction, employee onboarding/offboarding, badge/terminal assignment, vacation group & balance adjustments, bulk bookings, Working-Hours Act alerts, holiday/tariff inspection, MSSQL→SQLite migration) | **`kintai`** | Eliminates the legacy desktop fat client and all direct workstation-to-DB SQL connections. |
| On-demand bilingual EN/DE A4 PDF reports & CSV/JSON/XLSX exports | **`kintai`** | Pure-Go HTML/CSS PDF via `github.com/otuschhoff/csspdf` + `github.com/otuschhoff/tblx`. |

### 1.2 Decoupled `kintai` ↔ `seki` Integration Contract

`kintai` and `seki` cooperate cleanly across both hybrid SQL Server operation and post-cutover SQLite operation via two explicit contracts:

1. **Shared Relational Queue Contract (Hybrid `mssql` / `mssql+sync` Mode):**
   - **Virtual Clock-In/Out:** `kintai` inserts validated web clock-ins into `dbo.STEMPELUNGEN`; `seki`'s `pc_clock` worker ingests them into `BUCHUNGSDATEI`/`BUZEITEN`/`BUCHUNGEN`/`BUPAUSEN`.
   - **Approval Commits:** When a manager completes the final approval level on an absence (`ANTRAEGE`) or booking correction (`BUCHUNGSANTRAEGE`), `kintai` sets the workflow level to `-1` (approved, queued for commit) and writes the audit row (`ANTRAGBEARBEITUNGHISTORY` / `BUCHUNGSANTRAEGEHISTORY`); `seki`'s `portal_workflow` worker commits it to `PERSONENKALENDER`/`BUCHUNGEN`/`BUZEITEN`/`BUPAUSEN`, queues `TARIFBEARBEITUNGEN`, and advances the level to `-100` (booked).
   - **Tariff Recalculation:** After HR direct day edits (`Einzelkorrektur`) or bulk bookings (`SAMMELBUCHUNGEN`), `kintai` inserts `(TBFINR, TBPENR, TBTAG, TBKZ=0)` into `dbo.TARIFBEARBEITUNGEN`; `seki`'s `tariff_calc` worker recomputes `ZEITKONTENWERTE`.
   - **Terminal & Badge Sync:** When HR assigns/updates a badge or terminal profile on `PERSONAL`, `kintai` inserts `(AWFINR, AWPENR)` into `dbo.AUSWEISWARTESCHLANGE` (incremental badge push) or sets `dbo.FLAGS` `FLNR = 5555` / `5556` to `'TRUE'` (full regenerate/push); `seki`'s `sync_trigger` worker drives native terminal provisioning.
   - **Workflow Digest Emails:** Mutually exclusive ownership via `notify.mode`:
     - `queue_db` (default when `seki`'s `digest_mailer` is enabled): `kintai` enqueues rows into `dbo.SAMMELEMAIL` and `dbo.SAMMELEMAILEMPFAENGER`.
     - `ztmail` (when `kintai` owns mail delivery): `kintai` sends authenticated digest/immediate emails directly via `github.com/otuschhoff/ztmail` (Kerberos SASL GSSAPI or mTLS).
2. **Optional Direct `seki` Control HTTP/IPC Bridge (`sekibridge` Package):**
   - Configured via `seki_bridge.url` (HTTPS/mTLS or local Unix socket / Named Pipe) so `kintai` can:
     - Read live terminal health and real-time hardware presence (`GET /v1/terminals`, `GET /v1/db/badges`) without touching terminal hardware,
     - Trigger on-demand badge/DB sync (`POST /v1/db/sync`) from HR onboarding/badge-assignment screens,
     - Continue operating cleanly after cutting `kintai` over to pure local `sqlite` mode (`sqlite` mode also supports optional in-process commit/recalc hooks for non-hardware deployments when `seki` is not attached to the local SQLite file).

### 1.3 Explicit Non-Goals (Verified Dormant / Out of Scope for v1)

Database and access-log audits confirmed the following legacy modules have zero active production workflows and are **explicitly excluded**:
- **Project time tracking** (`PROJEKT*` tables and project-switch servlets — 0 active rows/hits).
- **Electronic sick-note exchange** (`EAU*` claim/message tables — 0 active claims; employee placeholder rows only).
- **Payroll file exports** (`LOHN*` export drivers — stubs/unused).
- **Canteen / cafeteria billing** (`KANTINE*` — 0 rows).
- **Shift planning & scheduling** (`PEP*`, `SCHICHT*` — 0 active schedules).
- **Cost-center switching** (`KOSTENSTELLENWECHSEL*` — disabled in live config).
- **Scheduled email/printer reports** (`ZEITBERICHTE` — all legacy scheduled jobs were broken or empty; replaced by on-demand PDF/XLSX exports).
- **Local password accounts or legacy weak password hashes** — zero local password database; enterprise SSO only.

---

## 2. Functional Requirements

### FR-1: Personal Dashboard, Monthly Timesheet & Balances (`attendance`)
- **Employee Dashboard:** Displays today's clock-in status (present/remote/clocked-out), live elapsed working time (computed from today's open `BUZEITEN` interval), current flextime balance (`ZEITKONTENWERTE` account `100` / `3100`), vacation summary (`URLAUB`: carry-over, annual entitlement, adjustments, expired, taken, planned, remaining), pending requests, and recent notifications.
- **Monthly Timesheet (`BUCHUNGEN`, `BUZEITEN`, `BUPAUSEN`):**
  - Displays every calendar day of the selected month with scheduled day plan (`BUTP1`), target time (`BUSOLL`), raw & rounded clock-in/out pairs (`BZUK`/`BZUG`, `BZAK`/`BZAG`, `BZBS`), deducted/manual breaks (`BUPAUSEN`), actual credited time (`BUIST`), daily balance (`BUSALDO`), uncredited time (`BUNV`), absence codes (`PERSONENKALENDER`), and error badges (`BUFEHLER`, e.g., missing punch).
  - Supports quick actions per day: *"Request Correction"* (pre-fills FR-4) or *"Request Absence"* (pre-fills FR-3).
- **Personal Annual Calendar (`PERSONENKALENDER` + `FEIERTAGE`):** 12-month color-coded grid showing workdays, weekends, public holidays (`FG`/`FH`), approved absences, and pending requests.
- **Fixed-Point Arithmetic Invariant:** All durations are represented in exact integer minutes (`type Minutes int32`) and all leave quantities in exact hundredth-days (`type CentiDays int64`, where `100 == 1.00` day, `50 == 0.50` day). **Zero `float64` arithmetic** is permitted for working hours, balances, or leave math.

### FR-2: Virtual Terminal / PC Web Clock-In & Clock-Out (`attendance`)
- Allows authorized employees (mobile/home-office/desktop users) to clock in and out from the browser (desktop or mobile) without physical badge hardware.
- Dynamically loads active booking reason codes from `dbo.FEHLGRUENDE` / `dbo.BSCHLUESSEL`:
  - `B1` — Clock In (*Kommen*, `BZBS = 'A'`)
  - `B2` — Clock Out (*Gehen*)
  - `B3` / `B4` — Business Errand (*Dienstgang*, `BZBS = 'D'`)
  - `B5` — Home Office Flexible (`BZBS = 'HAF'`, start/end pairable)
  - `B6` — Mobile Working (`BZBS = 'MW'`, start/end pairable)
  - `BA` / `BB` — Business Absence (`BZBS = 'BA'`)
- Enforces server-side timestamping (never trusting client clock), employee active/hire/termination date checks (`PEAKTIV`, `PEEIN`, `PEAUS`), and duplicate-punch tolerance checks before inserting into `dbo.STEMPELUNGEN` (virtual terminal ID range `>= 2000`, e.g., configured per site/role).
- Broadcasts immediate SSE status update to the user's open browser tabs and updates live presence.

### FR-3: Absence, Leave & Flextime-Off Requests + Multi-Level Approval (`approval`)
- **Supported Booking Keys (`BSCHLUESSEL`):** Dynamically loaded from `BSCHLUESSEL` (actively used codes include full-day vacation `UG`/`V`, half-day vacation `UH`/`VH`, business trip `DR`, flextime day off `GLZ`, business absence `BAF`, training `L`, special leave `SU`, home office `HA`, part-time day change `DCH`, compensation day `JdC`, unpaid leave `UU`).
- **Workday Counting (`CountRequestDays`):**
  - Iterates `[fromDate .. toDate]`, skipping Saturdays (unless `anSamstagen`), Sundays (unless `anSonntagen`), public holidays (`PERSONENKALENDER` `PKBS1`/`PKBS2 = 'FG'`, unless `anFeiertagen`), and days whose resolved `TAGESPLAENE` has zero target hours (when `anSoll` is set).
  - Half-day codes (`BSEIN = 'H'`, e.g., `UH`, `VH`) count `50` `CentiDays` (`0.5` day) per eligible workday; full-day codes (`BSEIN = 'G'`) count `100` `CentiDays` (`1.0` day).
- **Pre-Submission Validation:**
  - Overlap check against existing open requests and booked `PERSONENKALENDER` absences.
  - Optional flextime balance check when `dbo.GLEITZEITKONTO` contains a rule for the booking key (compares `ZEITKONTENWERTE` balance against pending + future + requested flextime minus grace period `karenz`).
  - Optional per-role quota check when `dbo.ANTRAGBSCHLUESSELLIMIT` contains a rule for `(roleID, bookingKey)` over the configured period (week/month/quarter/half-year/year).
  - Vacation balance preview showing current remaining days and post-request balance; **negative balances emit a clear UI warning** (matching live `PersPkalMeldNegativ = True`) without hard-blocking unless configured otherwise.
- **Multi-Level Approval State Machine (`ANTRAEGE` & `ANTRAGBEARBEITUNGHISTORY`):**
  - Resolves approval chain from `dbo.WEBFREIGABENEU` (`WBFMODUL = 0`) ordered by `WBFEBENE` (`1`, `2`, ...), honoring both primary approver (`WBFVORGESETZTER`) and active substitute approver (`WBFVERTRETER`).
  - Exact state transitions (`ANAKTUELLEEBENE`):
    - `0` → `1` (Submitted to Level 1 approver; or directly to `-1` if no approval levels are configured)
    - `N` → `N+1` (Approved at Level `N`, forwarded to Level `N+1` when another level exists)
    - `maxLevel` → `-1` (Final approval granted; queued for `seki`'s `portal_workflow` to commit into `PERSONENKALENDER`/`BUCHUNGEN` and transition to `-100`)
    - `>= 0` → `-3` (Rejected by authorized approver or HR, with mandatory comment)
    - `>= 0` → `-4` (Withdrawn/cancelled by requesting employee before final commit)
    - `>= 0` → `-2` (Auto-expired after `90` days of inactivity by `portal_workflow`)
  - **Post-Booking Cancellation (`ANSTORNID`):** Employees can submit a cancellation request referencing an already-committed (`-100`) absence; once approved (`-1`), `portal_workflow` removes the entry from `PERSONENKALENDER` and recalculates `BUCHUNGEN`/`URLAUB`.
  - Every state transition atomically appends an audit row to `dbo.ANTRAGBEARBEITUNGHISTORY` and enqueues a notification (FR-10).

### FR-4: Time-Booking & Break Correction Requests + Approval (`approval`)
- Allows employees to request corrections for missing punches, wrong clock times, booking-key changes, or manual break adjustments on any open/past day (`BUCHUNGSANTRAEGE`, `BUCHUNGSANTRAEGETAG`, `BUCHUNGSANTRAEGEPAUSE`).
- Displays the day's existing `BUZEITEN` intervals and `BUPAUSEN` breaks side-by-side with the proposed edits (add/modify/soft-delete intervals or breaks, optional next-day flag `BZFT`, reason comment).
- Follows the same multi-level approval workflow using `dbo.WEBFREIGABENEU` (`WBFMODUL = 1`):
  - States (`BAAKTUELLEEBENE`): `1..N` (Pending approver level) → `-1` (Approved, queued for `seki`'s `portal_workflow` to apply to `BUZEITEN`/`BUPAUSEN`, clear `BUFEHLER`, recalculate the day, and set `-100`), `-3` (Rejected), `-4` (Withdrawn).
- Every transition atomically appends to `dbo.BUCHUNGSANTRAEGEHISTORY` and notifies the employee/approver.

### FR-5: Vacation Entitlement, Pro-Rata, Carry-Over & Expiry Engine (`leave`)
Implements the exact deterministic leave-calculation rules verified from legacy production data (`URLAUB`, `URLAUBSGRUPPEN`, `URLAUBSGRUPPENBEZ`, `URLAUBSKORREKTUR`, `PERSONENKALENDER`, `BSCHLUESSEL`) using **pure `CentiDays` (`int64`) fixed-point math**:

1. **Annual Base Entitlement & Tenure Bonuses (`URLAUBSGRUPPEN`):**
   - Loads rules for the employee's assigned vacation group (`PERSONAL.PEUG` → `URLAUBSGRUPPEN.UGLNR`).
   - Evaluates rows with `UGAB < 92`:
     - Age-based rows (`UGDA = 0`): adds `UGTAGE` when `employeeAge >= UGAB` (typically `UGAB = 0` or `1` for base entitlement, e.g., `30.0` days DE 5-day, `25.0` days UK 5-day, `24.0`/`18.0`/`12.0`/`6.0` days part-time 4/3/2/1-day, `35.0` days severe disability, `29.0`/`33.0` days IT, `25.0` days FR).
     - Tenure-based rows (`UGDA != 0`): adds `UGTAGE` when `serviceYears >= UGAB` (e.g., UK 5-day `+2.0` days at 5y and `+3.0` days at 10y; UK 4-day `+1.5`/`+2.5`; UK 3-day `+1.2`/`+1.8`).
2. **Mid-Year Join & Leave Pro-Rata (`UGAB = 97` & `UGAB = 98`):**
   - Starts with `months = 12` for full-year employment.
   - **Join rule (`UGAB = 97`):** If `hireDate.Year() == year`, `months -= hireDate.Month()`; if `UGTAGE > 0 && hireDate.Day() <= UGTAGE`, `months++` (e.g., `UGTAGE = 1` counts the join month when starting on the 1st; `UGTAGE = 3` counts days 1–3).
   - **Leave rule (`UGAB = 98`):** If `leaveDate.Year() == year`, `months = months - 13 + leaveDate.Month()`; if `UGTAGE > 0` and (`leaveDate.Day() >= UGTAGE` OR (`UGTAGE == 99` AND `leaveDate` is the last calendar day of its month)), `months++`. Clamped to `>= 0`.
   - Computes pro-rata entitlement `(annualEntitlement * months) / 12`. When `UGDA != 0` on rule `97`/`98`, applies **half-day commercial rounding**: fractional part `< 0.25` → `.00`, `[0.25, 0.75)` → `.50`, `>= 0.75` → `+1.00`.
3. **Manual Adjustments (`URLAUBSKORREKTUR`):**
   - Sums `URLAUBSKORREKTUR.Wert` for `(FINR, PENR, Jahr)` into `URKO` and adds to `URAN` (total annual entitlement).
4. **Carry-Over & Expiry (`URLAUBSGRUPPENBEZ.UBVERFALL` + `UrlaubBlock`):**
   - Carries over prior year's remaining balance into `URRVJ`.
   - If `UBVERFALL` is a 4-digit `ddMM` date (e.g., `0101`, `2802`, `3103`, `3112`) and `today > expiryDate(year, ddMM)`:
     - Consumes `URRVJ` FIFO against vacation entries (`BSPK = 'U'`) in `PERSONENKALENDER` dated `<= expiryDate`.
     - **Continuous-Block Protection (`UrlaubBlock = true`):** A continuous vacation block beginning on or before `expiryDate` (or beginning on the first workday of `year` when `UBVERFALL == "0101"` and the last workday of `year-1` was vacation) continues to draw from `URRVJ` until the block ends.
     - Any unconsumed `URRVJ > 0` becomes `URVERFR` (expired) and is subtracted from `URREST`.
   - If `UBVERFALL` is empty, carry-over does not expire.
5. **Taken (`URGE`), Planned (`URGP`) & Remaining (`URREST`):**
   - Scans `PERSONENKALENDER` joined with `BSCHLUESSEL` where `BSPK = 'U'`: `BSEIN = 'G'` = `100` `CentiDays`, `BSEIN = 'H'` = `50` `CentiDays`.
   - Entries with `PKDATUM <= today` sum into `URGE` (Taken); `PKDATUM > today` sum into `URGP` (Planned).
   - `URREST = URRVJ - URVERFR + URAN - URGE - URGP`.
6. **Shadow Verification:** All calculations are deterministic and must be diff-tested against historical `dbo.URLAUB` rows during migration/validation.

### FR-6: Presence Board (*Anwesenheitsübersicht*) & Visibility Scoping (`attendance`)
- Displays real-time team/department attendance status for all employees within the caller's visibility scope (`WEBBESCHRAENKUNGENSICHT` + `WEBFREIGABENEU` reports; `RoleHR`/`RoleAdmin` see all active employees):
  - **Present (On-Site):** Open `BUZEITEN` `BZBS = 'A'` or recent entry in `ZKTAUE_ANWESEND`.
  - **Present (Remote / Mobile):** Open `BUZEITEN` `BZBS IN ('HAF', 'MW')` or `PERSONENKALENDER` `HA`.
  - **Absent (Planned/Approved):** Active `PERSONENKALENDER` absence (`UG`, `UH`, `DR`, `GLZ`, `KG`, `SU`, `V`, etc.) — **privacy rule:** non-HR employees see generic *"Absent"* / *"Out of Office"* without exposing medical/sick codes (`KG`) unless explicitly permitted by role policy!
  - **Clocked Out / Off-Schedule:** Closed intervals or zero target hours today.
- Computes *"Absent until"* (`abwBis`) and *"Expected back on"* (`anwAb`) by scanning scheduled workdays (`TAGESPLAENE` with target hours > 0) against `PERSONENKALENDER`/`BUCHUNGEN` up to 3 years ahead, matching legacy `fktAnwAbAue` semantics (bounded & cached via `singleflight`).

### FR-7: Employee, Team & Approval-Chain Management (`hradmin`)
- **Employee Directory & Effective-Dated Lifecycle (`PERSONAL`):**
  - Search and filter by company, department (`PEABT`), cost center (`PEKST`), group (`PEGRP`), active status, vacation group (`PEUG`), and tariff (`PETARIF`).
  - Full CRUD for **effective-dated master-data slices** (`PEGUELTIG_AB` history: create new effective date for schedule/tariff/vacation-group changes, edit, or safely delete/replace a slice).
  - **Bulk Attribute Assignment:** Replace a target attribute (e.g., vacation group `PEUG`, tariff `PETARIF`, or terminal group `PETERMINAL`) across a filtered set of employees in a single audited transaction.
  - **Offboarding & Post-Exit Cleanup:** When HR sets a termination date (`PEAUS`) and deactivates an employee (`PEAKTIV = 0`), prompt with an explicit confirmation to **delete post-termination `BUCHUNGEN`, `BUZEITEN`, `BUPAUSEN`, and `PERSONENKALENDER` rows dated `> PEAUS`**, recalculate pro-rata final vacation entitlement, and trigger badge revocation.
- **Terminal & Door-Access Handoff:** Updating badge (`PEAUSWEIS`) or terminal assignment (`PETERMINAL`) automatically enqueues `(PEFINR, PENR)` into `dbo.AUSWEISWARTESCHLANGE` (and optionally invokes `sekibridge` `POST /v1/db/sync`). Door-access profile definitions (`ZUTRITT*`) remain owned by `seki`'s web UI (`sekiweb`), surfaced via a configurable deep-link from the employee detail pane.
- **Approval-Chain & Substitute Editor (`WEBFREIGABENEU`):** Visual editor for per-employee and per-department approval chains across `WBFMODUL = 0` (absences) and `WBFMODUL = 1` (booking corrections), supporting multi-level chains (`WBFEBENE = 1, 2, ...`) and temporary/permanent substitute approvers (`WBFVERTRETER`).
- **Visibility Scoping Editor (`WEBBESCHRAENKUNGENSICHT`):** Manages which organizational units/employees managers and reception/assistants can view on the Presence Board and in reports.

### FR-8: HR Administration Workflows (`hradmin`)
Replaces all active administrative workflows of the legacy desktop fat client:
- **HR Direct Sickness & Restricted-Absence Entry:** Dedicated HR entry form for non-self-service absences — sickness (`KG`, `KA`, `KGA`, `KK` child sickness, `KoL` unpaid sickness, `R` rehabilitation), maternity leave (`MU`), vocational school (`BS`, `BSP`), paid release (`FR`/`BF`), plant holiday (`BUR`), special leave (`SU`), and unpaid leave (`UU`) — over a date range, supporting two modes:
  - *Fill empty days only* (`nurleer`), or
  - *Replace existing code* (e.g., overwriting booked vacation `UG` with sickness `KG` per statutory sick-during-vacation rules, automatically restoring vacation days and enqueueing `TARIFBEARBEITUNGEN`).
- **Booking-Error Triage Queue (`BUFEHLER != 0`):** Filterable HR workqueue listing all employees with missing punches, odd intervals, or pairing errors across a selected date range, jumping directly into `Einzelkorrektur`.
- **Individual Day Correction (*Einzelkorrektur*):** HR can directly inspect and edit any employee's `BUCHUNGEN`, `BUZEITEN`, and `BUPAUSEN` for a date, set manual-override flags, update `PERSONENKALENDER`, and enqueue `TARIFBEARBEITUNGEN` recalculation (with full before/after audit logging).
- **Bulk Bookings & Batch Operations (*Sammelbuchungen* — `SAMMELBUCHUNGEN`):**
  - Apply a booking key or absence across a filtered set of employees and date range (e.g., plant shutdown, company-wide holiday) with a dry-run preview showing affected employee-days before committing inside a transaction.
  - **Batch Tariff Recalculation:** Enqueue `TARIFBEARBEITUNGEN` across selected employees and a date range.
  - **Annual Personal Calendar Regeneration:** Generate/refresh `PERSONENKALENDER` and `FEIERTAGE` entries for an upcoming calendar year across active employees.
- **Manual Time-Account Overrides (`ZEITKONTENWERTE`):** Audited HR editor for manual monthly input accounts (e.g., overtime payout `105`, manual flextime adjustment `102`, monthly/special cap overrides `131`/`151`, manual capped-hours adjustment `107`), automatically enqueueing `TARIFBEARBEITUNGEN` for the affected month.
- **Vacation Entitlement & Manual Adjustments:** Manage `URLAUBSGRUPPENBEZ` / `URLAUBSGRUPPEN`, trigger annual entitlement recalculation (`leave` engine), and record audited `URLAUBSKORREKTUR` entries (reason + actor + date).
- **Working-Hours Act Compliance Monitor (*Arbeitszeitgesetz* — `AZGBEARBEITUNGEN`):**
  - Monitors live daily working time against configurable statutory thresholds (e.g., 10h daily max, 11h rest period, weekly average) for authorized employees and logs/displays historical alerts from `dbo.AZGBEARBEITUNGEN`.
- **Master Reference Inspection:** Read/manage `FEIERTAGE` (holiday calendars by `FELNR`), `BSCHLUESSEL` (booking keys), `TAGESPLAENE` & `PAUSEN` (day plans & statutory break thresholds), and read-only inspection of `TARIFLOGIK` / `TARIFEINSTELLUNGEN`.

### FR-9: Bilingual EN/DE Pure-Go PDF Reports, Batch Email & Data Exports (`reports`)
- **Pure-Go PDF Generation via `github.com/otuschhoff/csspdf`:**
  - Embedded HTML/CSS `@page` A4 templates (`//go:embed`) with full bilingual EN and DE localization — **zero headless browser, zero RDLC, zero external report server**.
  - Implements **8 verified active report templates** (5 employee/manager/HR self-service reports + 3 HR-only administrative reports):
    1. **Monthly Timesheet (`timesheet`):** Employee header, daily `BUCHUNGEN`/`BUZEITEN`/`BUPAUSEN` table, monthly totals (target, actual, balance, breaks), time-account carry-over (`ZEITKONTENWERTE`), and optional remaining vacation block.
    2. **Personal Annual Calendar (`annual_calendar`):** 12-month compact landscape A4 matrix of `PERSONENKALENDER` codes, public holidays, weekends, and annual absence totals by booking key.
    3. **Remaining Vacation Balance (`vacation_balance`):** Single- or multi-employee summary of carry-over, annual entitlement, manual corrections, expired days, taken, planned, and remaining balance.
    4. **Team Absence / Vacation Plan (`absence_plan`):** Multi-employee monthly/quarterly Gantt-style calendar grid with optional pending requests and remaining leave column (manager/HR scoped).
    5. **Time-Account Summary (`time_accounts`):** Monthly `ZEITKONTENWERTE` matrix across selected accounts (`100` flextime, `101` monthly delta, `16`/`17`/`18` remote/mobile days, `11`–`15` absence counters, `50`–`54` night/holiday premiums) with normal (`HH:MM`) or decimal-hour formatting.
    6. **Sickness & Absence Statistics (`sickness_report`, `RoleHR`+):** Employee sick-leave list and department/period sickness statistics (`KG`, `KA`, `KGA`, `KK`, `KoL`, `R`) with workday counts and absence ratios.
    7. **Booking Days by Key / Absence Period (`booking_days_by_key`, `RoleHR`+):** Aggregated day/hour totals per employee grouped by `BSCHLUESSEL` over an arbitrary date range (e.g., remote/mobile days, vocational school, business trips, unpaid leave).
    8. **Booking-Error Audit Report (`booking_errors`, `RoleHR`+):** Summary of open `BUFEHLER != 0` days by employee and department for month-end closing.
  - **HR Batch Report Emailing:** Allows `RoleHR` to generate and email monthly timesheets (or selected PDF reports) directly to chosen employees via `github.com/otuschhoff/ztmail` (bounded rate-limited worker queue, zero plaintext SMTP credentials, full audit log of recipients).
  - Access control strictly enforces self-only (`RoleEmployee`), team-scoped (`RoleManager`), or full-company (`RoleHR`/`RoleAdmin`) visibility on every report generation request.
- **Structured Table & Spreadsheet Exports via `github.com/otuschhoff/tblx`:**
  - Unified `POST /api/v1/export` endpoint supporting streaming **CSV**, **JSON**, and **Excel (`.xlsx`)** exports for any filtered `DataTable` view (timesheets, requests, leave balances, presence board, booking errors, sickness stats, AZG alerts, audit log, dormant-table archive).

### FR-10: Zero-Trust Notifications & Live SSE (`notify`, `web/api_sse.go`)
- **Email Delivery (`notify`):**
  - When `notify.mode == "queue_db"` (cooperating with `seki`'s `digest_mailer`), writes digest queue entries into `dbo.SAMMELEMAIL` and `dbo.SAMMELEMAILEMPFAENGER`.
  - When `notify.mode == "ztmail"`, sends bilingual EN/DE digest or immediate workflow notifications using **`github.com/otuschhoff/ztmail`** (Kerberos SASL GSSAPI or mTLS — zero plaintext SMTP passwords, zero anonymous relay).
- **Real-Time Browser Updates (`web/api_sse.go`):**
  - Bounded per-client Server-Sent Events (SSE) stream pushing clock-in confirmations, incoming approval requests, approval decisions, AZG threshold alerts, and migration progress. Slow consumers drop events without blocking writers.

### FR-11: Dual-Backend Storage, Full-Schema Online Migration & Pure-SQLite Cutover (`db`, `migrate`)
Mirrors `okuri`'s battle-tested dual-backend migration architecture:
- **Three Operational Storage Modes (`config.yaml`):**
  1. `mssql`: Runs directly against SQL Server over Kerberos/GSSAPI + mandatory TLS (`encrypt=true`).
  2. `mssql+sync`: Serves live traffic from SQL Server while running a resumable, rate-limited background full-schema sync into local pure-Go SQLite (`modernc.org/sqlite`).
  3. `sqlite`: Runs **100% locally on pure-Go SQLite** (zero SQL Server dependency) with `PRAGMA journal_mode=WAL`, `PRAGMA synchronous=NORMAL`, `PRAGMA foreign_keys=ON`, `PRAGMA busy_timeout=5000`, split reader/writer pools (serialized writer + bounded concurrent readers), and scheduled `VACUUM INTO` hot backups.
- **Full-Schema Zero-Data-Loss Copy (Active + Dormant Tables):**
  - Dynamically introspects **every** user table in the source SQL Server database (`sys.tables`, `sys.columns`, `sys.types`, `sys.indexes`, `sys.index_columns`, `sys.foreign_keys`, `sys.default_constraints`) and generates lossless SQLite DDL plus `_kintai_schema_meta` preserving original SQL Server types, precision/scale, nullability, and column order.
  - Resumable, keyset-paginated initial bulk copy (`_kintai_sync_state` tracking per-table high-watermarks) with bounded chunk streaming for binary/BLOB columns.
- **Online Incremental Catch-Up (Delta Sync):**
  - Continuously pulls changes from tables with `timestamp`/`rowversion` columns (`*upsize_ts`, `BSTIMESTAMP`), falling back to change-timestamp columns or periodic PK/hash diff for tables without `rowversion`.
- **Verification & Controlled Cutover:**
  - `kintai migrate verify` (and Admin UI) compares row counts and streaming SHA-256 canonical row checksums across **every** table between MSSQL and SQLite.
  - `kintai migrate cutover` activates a brief HTTP read-only drain (`503` on mutations), executes final delta sync + full verification (refusing cutover on any mismatch), creates a pre-cutover `VACUUM INTO` snapshot, and switches cleanly to pure `sqlite` mode.
  - Dormant/archived tables remain locally inspectable and exportable (`RoleAdmin` read-only archive browser via `tblx`).

---

## 3. Authentication, Authorization & Security Architecture

### 3.1 Enterprise Authentication (Zero Local Passwords)
Only two enterprise identity providers are supported — no local password table, no basic auth, no NTLM:
1. **Microsoft Entra ID OIDC (`auth/oidc.go`):**
   - Authorization Code + PKCE (RFC 7636), strict `iss`, `aud`, `exp`, `nonce`, and `state` validation.
   - `golang.org/x/sync/singleflight`-coalesced JWKS cache with bounded TTL and explicit HTTP client timeouts.
   - Maps Entra App Roles or security group Object IDs to `kintai` RBAC roles and resolves the user's UPN/email/sAMAccountName to `(PEFINR, PENR, WBID)`.
2. **Kerberos HTTP Negotiate (`auth/spnego.go`):**
   - Uses **`github.com/otuschhoff/adkit`** (`kerberos.NewAcceptor` + `adclient`) with a dedicated service keytab (`HTTP/<fqdn>@<REALM>`).
   - **NTLM tokens are rejected fail-closed** (never silently downgraded).
   - Resolves transitive AD group membership (`tokenGroups` / `LDAP_MATCHING_RULE_IN_CHAIN`) to `kintai` RBAC roles and maps the Kerberos principal (`alice@CORP.EXAMPLE.COM`) to `(PEFINR, PENR, WBID)`.

### 3.2 Sessions, CSRF & HTTP Security Hardening
- **Bounded Server-Side Sessions (`auth/session.go`):** Cryptographically random 256-bit session IDs stored in an LRU-evicted, max-capacity map (`max_sessions`, default `2048`) with sliding idle TTL (`30m`) and hard absolute TTL (`8h`).
- **Cookies:** `__Host-kintai_session` (`HttpOnly`, `Secure`, `SameSite=Lax`, `Path=/`; falls back to `kintai_session` only when `tls.allow_insecure_http: true` on loopback behind a trusted TLS reverse proxy).
- **CSRF Protection:** All state-changing requests (`POST`, `PUT`, `PATCH`, `DELETE`) require a valid per-session CSRF token header (`X-Kintai-CSRF`) AND verified `Origin`/`Sec-Fetch-Site` check.
- **Security Headers & Body Limits:**
  - Strict `Content-Security-Policy` (`default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'`), `Strict-Transport-Security`, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, and `Cache-Control: no-store` on all `/api/*` and `/auth/*` responses.
  - `http.MaxBytesReader` enforced on every JSON/form request body (default `1 MiB`).

### 3.3 Four-Tier RBAC & Organizational Scoping
```go
type Role uint8

const (
    RoleNone     Role = iota
    RoleEmployee      // Self: dashboard, timesheet, virtual clock-in, own leave/correction requests, own PDF reports, scoped presence board
    RoleManager       // RoleEmployee + approve/reject requests for direct/substitute reports (WEBFREIGABENEU), team calendar/reports/presence
    RoleHR            // Full HR administration: all employees, Einzelkorrektur, Sammelbuchungen, vacation groups/adjustments, AZG monitor, all reports
    RoleAdmin         // RoleHR + system config, holidays/tariffs inspection, approval-chain overrides, MSSQL->SQLite migration/cutover, full audit log
)
```
- **Identity-to-Employee Binding:** Every authenticated `Identity` carries `(Principal, DisplayName, Email, Role, CompanyID, EmployeeNo, WebUserID)`. Endpoints enforcing self-only or manager-scoped access derive `(CompanyID, EmployeeNo)` exclusively from the server-side session — never from untrusted request parameters.
- **Privilege Precedence:** `RoleAdmin > RoleHR > RoleManager > RoleEmployee`. A user with `WEBFREIGABENEU` approver rows automatically receives `RoleManager` even if their AD/Entra group grants `RoleEmployee`, while manager actions remain strictly scoped to the employees listed under their `WBFVORGESETZTER`/`WBFVERTRETER` rows.

### 3.4 Database Security & Audit Trail
- **SQL Server (`mssql` / `mssql+sync`):** Connects via `github.com/microsoft/go-mssqldb` using Kerberos/GSSAPI (`adkit`) with **mandatory TLS (`encrypt=true`, verified CA — `TrustServerCertificate=true` rejected by `config.Validate()` in production)**. Database principal holds least-privilege database-scoped grants only (never `sysadmin`, never `db_owner` at runtime).
- **100% Parameterized Queries:** Zero string concatenation for values; zero `SELECT *`; dynamic `ORDER BY` restricted to explicit allow-list maps.
- **Append-Only Structured Audit Trail (`audit/` + `internal/textutil`):**
  - Every mutation (virtual clock-in, request submit/approve/reject/withdraw, HR `Einzelkorrektur`, `SAMMELBUCHUNGEN`, `URLAUBSKORREKTUR`, employee/badge edit, approval-chain change, migration cutover) writes a structured JSON `slog` audit event AND the corresponding legacy history row (`ANTRAGBEARBEITUNGHISTORY`, `BUCHUNGSANTRAEGEHISTORY`, `BZAEND`/`BPAEND`/`URAEND`).
  - All user-supplied text (comments, names, HTTP headers) is sanitized via `internal/textutil` (UTF-8 validation, ASCII/Unicode control-character and CRLF stripping) before logging or PDF/CSV rendering.

---

## 4. Web UI Design System & Bilingual EN/DE UX

### 4.1 Frontend Tech Stack & Embedding
- **Stack:** Svelte `5` (Runes: `$state`, `$derived`, `$effect`, `$props`), TypeScript `5.8+` (`strict: true`), Tailwind CSS `v4`, Vite `6`, `@lucide/svelte`, Vitest + jsdom.
- **Single-Binary Delivery:** Compiled assets (`web/frontend/dist`) are embedded via `//go:embed all:frontend/dist` (`web/assets.go`) with immutable asset caching and SPA fallback. A tracked `dist/.gitkeep` ensures pure-Go builds/tests succeed without Node.

### 4.2 Dual Theme (Dark Mode + Light Mode) & Bilingual i18n (EN / DE)
- **First-Class Dark + Light Mode:** Semantic CSS custom properties in `app.css` toggled via `<html data-theme="dark|light">` (default `"system"` tracking `prefers-color-scheme`, persisted in `localStorage`), matching `okuri`'s exact palette:

| Semantic Token | Dark Mode (`data-theme="dark"`) | Light Mode (`data-theme="light"`) |
|---|---|---|
| `--bg-canvas` | `#020617` (`slate-950`) | `#f8fafc` (`slate-50`) |
| `--bg-main` | `#0f172a` (`slate-900`) | `#ffffff` (`white`) |
| `--bg-card` | `#1e293b` (`slate-800`) | `#f1f5f9` (`slate-100`) |
| `--border-color` | `#334155` (`slate-700`) | `#cbd5e1` (`slate-300`) |
| `--accent` | `#38bdf8` (`sky-400`) | `#0284c7` (`sky-600`) |
| `--text-main` | `#f8fafc` (`slate-50`) | `#0f172a` (`slate-900`) |
| `--text-muted` | `#94a3b8` (`slate-400`) | `#475569` (`slate-600`) |
| `color-scheme` | `dark` | `light` |

- **Bilingual EN / DE Localization (`src/lib/i18n.svelte.ts`):**
  - Full English (`en`, default) and German (`de`) message catalogs, date/time/weekday formatting, and locale parameter forwarded to PDF report downloads (`?locale=en|de`). Persisted in `localStorage`.

### 4.3 Layout, Reusable Components & Mobile Responsiveness
- **Brand Identity:** Uses [docs/logo.svg](./logo.svg) (`KintaiLogo.svelte` & `favicon.svg`) — a `64×64` deep-slate & sky-blue calendar-clock emblem with the kanji **`勤`**, maintaining crisp contrast on both dark and light backgrounds.
- **Navigation Shell:**
  - Desktop: Compact collapsible left `Sidebar` (sections gated by RBAC: *My Time* [Dashboard, Clock In/Out, Timesheet, Calendar, My Requests], *Team* [Approvals with live badge count, Presence Board, Team Calendar], *Reports*, *HR Admin* [Employees, Day Corrections, Bulk Bookings, Leave & Groups, AZG Alerts, Holidays], *System* [Migration & Storage, Audit Log]) + top bar (`Cmd/Ctrl+K` `CommandPalette`, EN/DE toggle, Dark/Light/System toggle, SSE indicator, user menu).
  - Mobile (`< 768px`): Responsive bottom action bar (*Home*, *Clock*, *Requests*, *Presence*, *Menu*) and single-column touch-friendly cards so employees can clock in/out or request vacation effortlessly from phones.
- **Shared Operational Components (matching `seki`/`okuri`):**
  - `DataTable.svelte`: Column filters, multi-column sorting, column show/hide & drag-reorder persisted in `localStorage`, tabular-nums alignment, keyboard row navigation, and one-click server-side CSV/JSON/XLSX export (`POST /api/v1/export` via `tblx`).
  - `MultiFilterPicker.svelte`, `StatusBadge.svelte`, non-blocking right-hand `DetailPane.svelte`, slide-over/modal CRUD drawers, and typed-confirmation dialogs for bulk/destructive HR operations.

---

## 5. Repository Structure & Cobra CLI

```text
kintai/
├── .golangci.yml                  # Strict golangci-lint v2 config (§7)
├── Makefile                       # build, test, lint, frontend-build, check-all
├── go.mod / go.sum
├── cmd/
│   └── kintai/
│       └── main.go                # Cobra CLI: serve, verify-config, verify-db, migrate (init|sync|verify|cutover|backup), version, healthcheck
├── config/
│   ├── config.go                  # YAML + env config (storage mode, auth, seki_bridge, notify, tls), fail-closed Validate()
│   └── config_test.go
├── internal/
│   └── textutil/
│       └── sanitize.go            # UTF-8 validation & control-char/CRLF sanitization for logs, CSV, PDF
├── auth/
│   ├── auth.go                    # Role (Employee/Manager/HR/Admin), Identity, context helpers, constant sentinel errors
│   ├── oidc.go                    # Entra ID OIDC + PKCE + singleflight JWKS cache
│   ├── spnego.go                  # Kerberos HTTP Negotiate via github.com/otuschhoff/adkit (NTLM rejected fail-closed)
│   ├── session.go                 # Bounded LRU session store + CSRF + idle/absolute TTL
│   └── *_test.go
├── db/
│   ├── dialect.go                 # Cross-dialect SQL abstraction (MSSQL @pN/OFFSET-FETCH vs SQLite ?N/LIMIT-OFFSET, rowversion)
│   ├── mssql.go                   # go-mssqldb + Kerberos/GSSAPI (adkit) + mandatory TLS + pool tuning
│   ├── sqlite.go                  # modernc.org/sqlite (WAL, split reader/writer pools, VACUUM INTO hot backups)
│   ├── tx.go                      # Context-aware panic-safe WithTx helper
│   └── health.go                  # Readiness & ping checks
├── migrate/
│   ├── schema.go                  # Full MSSQL sys.* catalog introspection -> lossless SQLite DDL + _kintai_schema_meta
│   ├── sync.go                    # Resumable bulk copy (_kintai_sync_state) + incremental delta sync (ALL tables)
│   ├── verify.go                  # Streaming per-table row-count & SHA-256 canonical checksum verification
│   ├── cutover.go                 # Read-only drain, final delta, verify, pre-cutover backup, atomic switch to sqlite
│   └── *_test.go
├── domain/
│   ├── errors.go                  # Typed constant sentinel errors (ErrNotFound, ErrConflict, ErrForbidden, ErrValidation)
│   ├── units.go                   # Fixed-point Minutes (int32) & CentiDays (int64) arithmetic & formatting (zero float64)
│   ├── employee.go                # Employee, WebUser, ApprovalRule, VisibilityScope
│   ├── attendance.go              # BookingDay, BookingInterval, Break, ClockEvent, PresenceEntry, DayPlan
│   ├── request.go                 # AbsenceRequest, BookingCorrectionRequest, ApprovalHistory, WorkflowState
│   ├── leave.go                   # VacationBalance, VacationGroup, VacationRule, VacationAdjustment
│   └── hradmin.go                 # BulkBookingSpec, AZGAlert, Holiday, TimeAccountRow
├── store/
│   ├── employee_store.go          # PERSONAL, WEBBENUTZER, WEBFREIGABENEU, WEBBESCHRAENKUNGENSICHT, AUSWEISWARTESCHLANGE, FLAGS
│   ├── attendance_store.go        # STEMPELUNGEN, BUCHUNGEN, BUZEITEN, BUPAUSEN, PERSONENKALENDER, ZKTAUE_ANWESEND, ZEITKONTENWERTE
│   ├── request_store.go           # ANTRAEGE, ANTRAGBEARBEITUNGHISTORY, BUCHUNGSANTRAEGE*, GLEITZEITKONTO, ANTRAGBSCHLUESSELLIMIT
│   ├── leave_store.go             # URLAUB, URLAUBSGRUPPEN, URLAUBSGRUPPENBEZ, URLAUBSKORREKTUR
│   ├── reference_store.go         # BSCHLUESSEL, FEHLGRUENDE, TAGESPLAENE, PAUSEN, FEIERTAGE, EINSTELLUNGEN, TARIFBEARBEITUNGEN
│   ├── hradmin_store.go           # SAMMELBUCHUNGEN, AZGBEARBEITUNGEN, SAMMELEMAIL*, archive table browser
│   └── *_test.go                  # Cross-backend SQL contract tests (run on in-memory SQLite in CI)
├── attendance/
│   ├── service.go                 # Dashboard aggregation, timesheet, virtual clock-in validation, presence board + anwAb/abwBis cache
│   └── service_test.go
├── leave/
│   ├── calculator.go              # Exact vacation math (tenure, 97/98 pro-rata, 0.5 rounding, ddMM expiry + UrlaubBlock, CentiDays)
│   └── calculator_test.go
├── approval/
│   ├── service.go                 # Absence & booking-correction state machines, workday counting, flextime/quota checks, substitute RBAC
│   └── service_test.go
├── hradmin/
│   ├── service.go                 # Einzelkorrektur, Sammelbuchungen, onboarding/offboarding, badge sync trigger, AZG monitor, holidays
│   └── service_test.go
├── sekibridge/
│   ├── client.go                  # Optional HTTP/IPC client to seki control surface (terminals, badges, on-demand sync)
│   └── client_test.go
├── reports/
│   ├── pdf.go                     # Pure-Go EN/DE A4 PDF renderer via github.com/otuschhoff/csspdf (5 active templates)
│   ├── templates/                 # Embedded csspdf HTML/CSS/i18n templates (timesheet, annual_calendar, vacation_balance, absence_plan, time_accounts)
│   ├── export.go                  # Streaming CSV/JSON/XLSX table exports via github.com/otuschhoff/tblx
│   └── *_test.go
├── notify/
│   ├── mailer.go                  # Dual-mode notifier: queue_db (SAMMELEMAIL*) or direct github.com/otuschhoff/ztmail (GSSAPI/mTLS)
│   └── mailer_test.go
├── audit/
│   ├── logger.go                  # Structured slog JSON audit stream with textutil sanitization
│   └── logger_test.go
├── web/
│   ├── server.go                  # HTTP/TLS server, panic-recovery, security headers, CSRF, read-only drain hook, routing
│   ├── assets.go                  # //go:embed all:frontend/dist + SPA fallback
│   ├── api_attendance.go          # Dashboard, timesheet, calendar, virtual clock-in, presence board
│   ├── api_requests.go            # Absence & booking-correction CRUD + approval actions
│   ├── api_leave.go               # Vacation balances, projections, HR adjustments & groups
│   ├── api_hradmin.go             # Employees, approval chains, Einzelkorrektur, Sammelbuchungen, AZG, holidays
│   ├── api_reports.go             # On-demand PDF downloads (?locale=en|de) + POST /api/v1/export (tblx)
│   ├── api_migrate.go             # RoleAdmin migration status, verify, cutover, backup, archive browser
│   ├── api_sse.go                 # Bounded per-client SSE hub
│   ├── *_test.go
│   └── frontend/                  # Svelte 5 + TypeScript + Tailwind v4 + Vite 6 SPA (Dark + Light, EN + DE)
│       ├── public/favicon.svg
│       ├── dist/.gitkeep
│       └── src/
│           ├── app.css
│           ├── App.svelte
│           └── lib/
│               ├── theme.svelte.ts
│               ├── i18n.svelte.ts
│               ├── api.ts
│               ├── sse.ts
│               └── components/
│                   ├── KintaiLogo.svelte
│                   ├── Sidebar.svelte
│                   ├── MobileNav.svelte
│                   ├── CommandPalette.svelte
│                   ├── DataTable.svelte
│                   ├── MultiFilterPicker.svelte
│                   ├── DetailPane.svelte
│                   ├── StatusBadge.svelte
│                   ├── ConfirmModal.svelte
│                   ├── DashboardView.svelte
│                   ├── ClockView.svelte
│                   ├── TimesheetView.svelte
│                   ├── CalendarView.svelte
│                   ├── RequestsView.svelte
│                   ├── ApprovalsView.svelte
│                   ├── PresenceView.svelte
│                   ├── ReportsView.svelte
│                   ├── EmployeesView.svelte
│                   ├── DayCorrectionView.svelte
│                   ├── BulkBookingView.svelte
│                   ├── LeaveAdminView.svelte
│                   ├── AZGAlertsView.svelte
│                   ├── MigrationView.svelte
│                   └── AuditView.svelte
├── deploy/
│   ├── systemd/kintai.service     # Hardened systemd unit (Type=notify, least-privilege user, ProtectSystem=strict)
│   └── windows/                   # Windows Service SCM wrapper notes
└── docs/
    ├── design-spec.md
    └── logo.svg
```

### Cobra CLI Surface (`cmd/kintai`)
- `kintai serve --config <path>`: Starts the HTTP/TLS server (and background delta sync when `storage.mode == "mssql+sync"`).
- `kintai verify-config --config <path>`: Validates YAML/env configuration fail-closed (TLS, auth, storage, `notify` mutual exclusion) and exits `0`/`1`.
- `kintai verify-db --config <path>`: Verifies Kerberos/TLS SQL Server connectivity (or local SQLite integrity) and required table permissions.
- `kintai migrate init|sync|verify|cutover|backup --config <path>`: Full-schema online MSSQL → SQLite migration lifecycle.
- `kintai healthcheck --url <addr>`: Probe utility for container/systemd health checks.
- `kintai version`: Prints build version, commit, and Go runtime version.

---

## 6. Legacy Database Compatibility Contract

`kintai` interoperates cleanly with the existing relational schema without breaking database triggers (`BZAENDERUNGEN`, `BuzeitenAenderungenTrigger`, `BupausenAenderungenTrigger`) or `seki`'s `TimeEngine`:

| Domain | Legacy Tables | Key Columns & Concurrency / Audit Semantics |
|---|---|---|
| **Identity & RBAC** | `PERSONAL`, `WEBBENUTZER`, `WEBROLLEN`, `WEBFREIGABENEU`, `WEBBESCHRAENKUNGENSICHT` | Effective-dated `PERSONAL` (`PEFINR`, `PENR`, `PEGUELTIG_AB`, `PEAKTIV`, `PEEIN`, `PEAUS`, `PEUG`, `PETARIF`, `PEAUSWEIS`, `PETERMINAL`, `PEABT`, `PEKST`, `PEGRP`); `WEBBENUTZER` (`WBID`, `WBFINR`, `WBPENR`, `WBNAME`, `WBAKTIV`); `WEBFREIGABENEU` (`WBFMODUL` `0`=absence/`1`=correction, `WBFEBENE`, `WBFVORGESETZTER`, `WBFVERTRETER`). |
| **Time & Swipes** | `STEMPELUNGEN`, `BUCHUNGEN`, `BUZEITEN`, `BUPAUSEN`, `PERSONENKALENDER`, `ZKTAUE_ANWESEND`, `ZEITKONTENWERTE` | `BUCHUNGEN` (`BUFINR`, `BUPENR`, `BUTAG`, `BUTP1`, `BUSOLL`, `BUIST`, `BUPAUSE`, `BUSALDO`, `BUNV`, `BUFEHLER`); `BUZEITEN` (`BZLNR`, `BZUK`/`BZUG`, `BZAK`/`BZAG`, `BZBS`, `BZLKZ`, `BZAEND`); `BUPAUSEN` (`BPLNR`, `BPVON`, `BPBIS`, `BPZEIT`, `BPLKZ`, `BPAEND`); `ZEITKONTENWERTE` (`ZWFINR`, `ZWPENR`, `ZWJAHR`, `ZWMON`, `ZWZKT`, `ZWT01..31`, `ZWM`, `ZWMK`, `ZWWV`). |
| **Workflows** | `ANTRAEGE`, `ANTRAGBEARBEITUNGHISTORY`, `BUCHUNGSANTRAEGE`, `BUCHUNGSANTRAEGETAG`, `BUCHUNGSANTRAEGEPAUSE`, `BUCHUNGSANTRAEGEHISTORY` | `ANTRAEGE` (`ANID`, `ANFINR`, `ANPENR`, `ANDATUMVON`, `ANDATUMBIS`, `ANBUCHUNGSSCHLUESSEL`, `ANAKTUELLEEBENE`, `ANZIELEBENE`, `ANSTORNID`); `BUCHUNGSANTRAEGE` (`BAID`, `BAFINR`, `BAPENR`, `BATAG`, `BAAKTUELLEEBENE`). |
| **Leave** | `URLAUB`, `URLAUBSGRUPPEN`, `URLAUBSGRUPPENBEZ`, `URLAUBSKORREKTUR` | `URLAUB` (`URFINR`, `URPENR`, `URJAHR`, `URRVJ`, `URVG`, `URKO`, `URAN`, `URVERFR`, `URGE`, `URGP`, `URREST`, `URAEND`, `URupsize_ts`); `URLAUBSGRUPPEN` (`UGLNR`, `UGAB`, `UGDA`, `UGTAGE`); `URLAUBSGRUPPENBEZ` (`UBLNR`, `UBBEZGR`, `UBVERFALL`); `URLAUBSKORREKTUR` (`FINR`, `PENR`, `Jahr`, `Wert`, `Benutzer`, `Datum`, `Bemerkung`). |
| **Reference & Engines** | `BSCHLUESSEL`, `FEHLGRUENDE`, `TAGESPLAENE`, `PAUSEN`, `FEIERTAGE`, `TARIFBEARBEITUNGEN`, `EINSTELLUNGEN`, `GLEITZEITKONTO`, `ANTRAGBSCHLUESSELLIMIT` | Reference tables cached with bounded TTL + `singleflight` invalidation; `TARIFBEARBEITUNGEN` (`TBFINR`, `TBPENR`, `TBTAG`, `TBKZ=0`) triggers `seki`'s `tariff_calc`. |
| **HR Admin & Hooks** | `SAMMELBUCHUNGEN`, `AZGBEARBEITUNGEN`, `SAMMELEMAIL`, `SAMMELEMAILEMPFAENGER`, `AUSWEISWARTESCHLANGE`, `FLAGS` | `SAMMELBUCHUNGEN` (`SmbId`, `SAFINR`, `SAPENR`, `SATAG`, `SAUSER`); `AZGBEARBEITUNGEN` (`AZGFINR`, `AZGPENR`, `AZGTAG`, `AZGZEIT`); `AUSWEISWARTESCHLANGE` (`AWFINR`, `AWPENR`); `FLAGS` (`FLNR IN (5555, 5556)`). |

**Mandatory SQL Rules:**
1. **100% parameterized queries** (`db/dialect.go` renders `@pN` for MSSQL and `?N` for SQLite) — zero string interpolation for values; allow-listed `ORDER BY` maps.
2. **Never `SELECT *`** — explicitly list projected columns on every query.
3. **Explicit transactions (`db.WithTx`)** for all multi-table writes (e.g., approval transition + history insert + notification enqueue; HR `Einzelkorrektur` + `PERSONENKALENDER` update + `TARIFBEARBEITUNGEN` enqueue).
4. **Optimistic Concurrency:** Mutations on versioned tables (`*upsize_ts` / `rowversion`) or workflow states (`WHERE ANID = ? AND ANAKTUELLEEBENE = ?`) return `domain.ErrConflict` (`HTTP 409`) when `RowsAffected() == 0`.

---

## 7. Code Quality, Linting & Engineering Meta-Requirements

Every commit and every LLM-executed implementation phase **must** satisfy the following engineering standards (enforced via `.golangci.yml`, `go test -race ./...`, and `svelte-check`):

1. **Code Quality & Maintainability:**
   - Write clear, idiomatic, flat Go (early returns, minimal nesting, small consumer-side interfaces with `<= 5` methods).
   - **Avoid trivial low-value wrapper functions:** Do not extract 1–3 line helpers that merely rename a stdlib call or obscure control flow; extract functions only for real domain invariants, non-trivial logic, or genuinely reused behavior.
   - **Proactive Schema Notes:** Document legacy schema quirks (e.g., `float` employee numbers `PENR`, `char` padding, `yyyyMMdd` string dates in `PERSONENKALENDER`) in `docs/improvements.md` without breaking backward compatibility.
2. **Strict `golangci-lint` v2 Configuration (`.golangci.yml`):**
   - Formatters: `gofumpt`, `gci` (`standard`, `default`, `prefix(github.com/otuschhoff/kintai)`).
   - Enabled linters: `govet` (`enable-all` minus `fieldalignment`), `staticcheck`, `errcheck`, `errchkjson`, `errorlint`, `wrapcheck`, `exhaustive`, `gochecksumtype`, `nilerr`, `nilnesserr`, `nilnil`, `forcetypeassert`, `bodyclose`, `rowserrcheck`, `sqlclosecheck`, `copyloopvar`, `durationcheck`, `contextcheck`, `containedctx`, `fatcontext`, `noctx`, `gocognit` (`<= 20`), `nestif` (`< 4`), `dupl` (`threshold: 100`), `goconst`, `mnd`, `godoclint`, `godot`, `gochecknoglobals`, `gochecknoinits`, `nonamedreturns`, `nakedret`, `interfacebloat` (`max: 5`), `ireturn`, `revive`, `gocritic`, `modernize`, `intrange`, `exptostd`, `usestdlibvars`, `prealloc`, `perfsprint`, `mirror`, `makezero`, `sloglint` (`kv-only`, `context: scope`), `unqueryvet`, `forbidigo` (forbid `fmt.Print*` and `http.DefaultClient`), `gosec`, `unused`, `ineffassign`, `unparam`, `unconvert`, `nolintlint` (`require-explanation: true`, `require-specific: true`), plus `nilaway` in CI.
3. **Separation of Concerns:**
   - Strict unidirectional imports: `web` → domain services (`attendance`, `leave`, `approval`, `hradmin`, `reports`, `notify`, `sekibridge`, `migrate`) → `store` → `db` + `domain`.
   - `domain` has **zero** external/framework imports; `store` has **no** HTTP logic; `web` has **no** raw SQL.
4. **Fixed-Point Arithmetic Only:**
   - Zero `float64` for hours, breaks, flextime, or vacation balances. Use `domain.Minutes` (`int32`) and `domain.CentiDays` (`int64`) throughout domain, services, and reports; convert legacy SQL `real`/`float` columns at the `store` boundary using deterministic rounding.
5. **Error Handling & Panic Safety:**
   - Wrap errors with `%w` and domain context; use typed constant sentinel errors (`type domainError string`) compatible with `gochecknoglobals`.
   - Install proactive nil/bounds checks **and** structured `recover()` boundaries at HTTP middleware, every background goroutine (`migrate`, `notify`, `SSE`), and inside `db.WithTx` (rolling back cleanly on panic before logging and returning `HTTP 500`).
6. **Scalability & Concurrency Discipline:**
   - **Coalescing:** `golang.org/x/sync/singleflight` for OIDC JWKS refresh, AD group lookups, reference-table reloads (`BSCHLUESSEL`, `FEHLGRUENDE`, `TAGESPLAENE`, `FEIERTAGE`), and presence-board `anwAb`/`abwBis` computation.
   - **Caching:** Bounded TTL caches for slow-moving reference tables with explicit invalidation on HR/Admin writes.
   - **Streaming & Memory:** Pre-size slices when bounds are known (`make([]T, 0, limit)`), stream PDFs (`io.Writer`) and large exports (`tblx` streaming CSV/XLSX), and enforce bounded pagination on all list endpoints.
   - **Context Control:** Thread `context.Context` as first parameter on every DB, network, and job call; enforce explicit per-operation timeouts and graceful `SIGINT`/`SIGTERM` shutdown.
7. **Zero Magic Numbers / Strings:**
   - Named constants for workflow levels (`-100`, `-4`, `-3`, `-2`, `-1`, `0`, `1`), module IDs (`0`, `1`), `FLAGS` IDs (`5555`, `5556`), virtual terminal thresholds, timeouts, page limits, and HTTP headers.
8. **Clean-Room Repository Invariant:**
   - Never commit vendor/product trademarks, internal company names, internal hostnames/IPs, real employee names/usernames, or credentials anywhere in code, fixtures, tests, or docs. Use RFC 5737 (`192.0.2.x`) and RFC 2606 (`corp.example.com`, `alice@example.com`) placeholders exclusively.

---

## 8. LLM-Executable Implementation Phases

### Execution Protocol for LLM Agents
- Execute phases **strictly in order (`Phase 0` → `Phase 10`)**. Do not start phase `N+1` until phase `N`'s `Verify` command exits `0`.
- Run `go test -race ./...` (requires CGO) and `CGO_ENABLED=0 go build ./cmd/kintai` as **separate** verification commands.
- Keep every phase's diff scoped to its listed packages; never introduce circular imports.

---

### Phase 0: Repository Scaffold, Linting, Config & Zero-Dependency Domain
- **Depends On:** None
- **Goal:** Establish Go `1.27+` module, strict `.golangci.yml`, `Makefile`, Cobra CLI skeleton (`cmd/kintai`), fail-closed `config` (`mssql`, `mssql+sync`, `sqlite`, `auth`, `notify`, `seki_bridge`), `internal/textutil`, and zero-dependency `domain` package including fixed-point `Minutes` and `CentiDays`.
- **Files:** `go.mod`, `.golangci.yml`, `Makefile`, `cmd/kintai/main.go`, `config/config.go`, `internal/textutil/sanitize.go`, `domain/{errors,units,employee,attendance,request,leave,hradmin}.go` + unit tests.
- **Acceptance Criteria:** `config.Validate()` rejects insecure TLS, missing auth provider, and conflicting `notify.mode` settings; `Minutes` and `CentiDays` pass rounding, overflow, and formatting tests; `textutil` strips CRLF/control chars.
- **Verify:** `go test -race ./... && golangci-lint run && CGO_ENABLED=0 go build ./cmd/kintai`

### Phase 1: Auth (`auth`), Dual DB Runtime (`db`) & Structured Audit (`audit`)
- **Depends On:** Phase 0
- **Goal:** Implement Entra ID OIDC (PKCE + `singleflight` JWKS), Kerberos SPNEGO via `github.com/otuschhoff/adkit` (NTLM rejected fail-closed), bounded LRU session store + CSRF, 4-tier RBAC (`Employee`/`Manager`/`HR`/`Admin`), dual DB runtime (`db/dialect.go`, Kerberos/TLS `db/mssql.go`, pure-Go `modernc.org/sqlite` `db/sqlite.go` with WAL + split reader/writer pools + `VACUUM INTO` hot backups), panic-safe `db/tx.go`, and `audit/logger.go`.
- **Files:** `auth/{auth,oidc,spnego,session}.go`, `db/{dialect,mssql,sqlite,tx,health}.go`, `audit/logger.go` + unit tests (mock JWKS, mock SPNEGO/NTLM rejection, LRU/TTL session tests, in-memory SQLite `WithTx` commit/rollback/panic tests).
- **Acceptance Criteria:** Unauthenticated requests return `401`; NTLM tokens are rejected fail-closed; insufficient roles return `403`; zero local password code paths exist.
- **Verify:** `go test -race ./auth/... ./db/... ./audit/... && golangci-lint run && CGO_ENABLED=0 go build ./cmd/kintai`

### Phase 2: Dual-Dialect SQL Store Adapters (`store`)
- **Depends On:** Phase 1
- **Goal:** Implement parameterized, explicit-column SQL repositories for all active tables using `db/dialect.go` so the identical store test suite passes on **both** pure-Go `sqlite` (CI default) and `mssql` (integration tag).
- **Files:** `store/{employee_store,attendance_store,request_store,leave_store,reference_store,hradmin_store}.go` + SQLite test schema & contract tests.
- **Acceptance Criteria:** Zero `SELECT *`; allow-listed `ORDER BY` maps; `ErrConflict` on stale workflow state or `rowversion`; legacy `float`/`real` columns safely converted to `domain.CentiDays`/`Minutes` at the store boundary.
- **Verify:** `go test -race ./store/... && golangci-lint run`

### Phase 3: Vacation Calculation Engine (`leave`)
- **Depends On:** Phase 2
- **Goal:** Implement deterministic `CentiDays`-based vacation calculation: base entitlement, age/tenure bonuses (`UGDA`), mid-year join/leave pro-rata (`UGAB 97`/`98`), half-day commercial rounding, `URLAUBSKORREKTUR` adjustments, `ddMM` carry-over expiry (`UBVERFALL`) with FIFO draw and `UrlaubBlock` continuous-block protection, taken/planned split (`PERSONENKALENDER` `BSPK='U'`), and negative-balance warnings.
- **Files:** `leave/calculator.go`, `leave/calculator_test.go`.
- **Acceptance Criteria:** Table-driven unit tests cover full-time DE/UK/IT/FR groups, part-time (1–4 day), tenure tiers (5y/10y), mid-year join/leave boundary days (`1st`, `3rd`, `last day of month`), `0101`/`2802`/`3103`/`3112` expiry with and without `UrlaubBlock`, half-day (`UH`/`VH`), and negative balances — zero `float64`.
- **Verify:** `go test -race ./leave/... && golangci-lint run`

### Phase 4: Attendance Service, Virtual Clock-In & Presence Board (`attendance`, `sekibridge`)
- **Depends On:** Phase 2, Phase 3
- **Goal:** Implement dashboard aggregation, monthly timesheet assembly, annual calendar view, virtual terminal clock-in/out (`STEMPELUNGEN` with `FEHLGRUENDE` validation & duplicate guard), privacy-respecting Presence Board (`WEBBESCHRAENKUNGENSICHT` scoping + `singleflight`-cached `anwAb`/`abwBis` return-date scanner), and optional `sekibridge` HTTP/IPC client.
- **Files:** `attendance/service.go`, `attendance/service_test.go`, `sekibridge/client.go`, `sekibridge/client_test.go`.
- **Acceptance Criteria:** Virtual clock-in rejects inactive/terminated employees and duplicate punches; Presence Board masks medical sick codes (`KG`) from non-HR viewers; `sekibridge` handles timeouts and unavailable `seki` gracefully.
- **Verify:** `go test -race ./attendance/... ./sekibridge/... && golangci-lint run`

### Phase 5: Absence & Booking-Correction Approval Workflows (`approval`, `notify`)
- **Depends On:** Phase 2, Phase 3
- **Goal:** Implement multi-level approval state machines for `ANTRAEGE` (`WBFMODUL=0`, including cancellations `ANSTORNID`) and `BUCHUNGSANTRAEGE` (`WBFMODUL=1`), workday calculation (`FEIERTAGE`/`TAGESPLAENE`), optional flextime (`GLEITZEITKONTO`) & role quota (`ANTRAGBSCHLUESSELLIMIT`) checks, substitute approver authorization (`WBFVERTRETER`), atomic history logging, and dual-mode notifications (`notify`: `queue_db` vs `github.com/otuschhoff/ztmail`).
- **Files:** `approval/service.go`, `approval/service_test.go`, `notify/mailer.go`, `notify/mailer_test.go`.
- **Acceptance Criteria:** Unauthorized users cannot approve/reject requests outside their `WEBFREIGABENEU` scope; final approval sets level `-1` atomically with history row; concurrent double-approval returns `ErrConflict`; `notify` enforces zero plaintext SMTP passwords.
- **Verify:** `go test -race ./approval/... ./notify/... && golangci-lint run`

### Phase 6: HR Administration Workflows (`hradmin`)
- **Depends On:** Phase 2, Phase 3, Phase 4
- **Goal:** Implement all HR workflows replacing the legacy desktop admin client: direct sickness/restricted-absence entry (including replace-vacation-on-sickness mode), booking-error triage queue (`BUFEHLER != 0`), `Einzelkorrektur` (direct `BUCHUNGEN`/`BUZEITEN`/`BUPAUSEN` edit + `PERSONENKALENDER` sync + `TARIFBEARBEITUNGEN` enqueue), `SAMMELBUCHUNGEN` (dry-run preview + transactional bulk commit + batch tariff recalculation + annual calendar regeneration), manual `ZEITKONTENWERTE` overrides (`102`/`105`/`107`/`131`/`151`), effective-dated `PERSONAL` slice CRUD + bulk attribute assignment + offboarding post-exit cleanup (`> PEAUS`) + badge/terminal sync (`AUSWEISWARTESCHLANGE`/`FLAGS`/`sekibridge`), approval-chain & visibility editors, vacation group/adjustment CRUD, holiday management, and `AZGBEARBEITUNGEN` compliance monitoring.
- **Files:** `hradmin/service.go`, `hradmin/service_test.go`.
- **Acceptance Criteria:** Every HR write emits a sanitized `audit` record; `SAMMELBUCHUNGEN` dry-run performs zero DB writes; sick-over-vacation replacement restores leave balance; offboarding cleanup removes only rows `> PEAUS`; badge updates enqueue `AUSWEISWARTESCHLANGE` inside the same transaction.
- **Verify:** `go test -race ./hradmin/... && golangci-lint run`

### Phase 7: Pure-Go EN/DE PDF Reports (`csspdf`), Batch Email & Streaming Exports (`tblx`) (`reports`)
- **Depends On:** Phase 3, Phase 4, Phase 5, Phase 6
- **Goal:** Implement all 8 verified active bilingual (EN/DE) A4 PDF templates using **`github.com/otuschhoff/csspdf`** (`timesheet`, `annual_calendar`, `vacation_balance`, `absence_plan`, `time_accounts`, `sickness_report`, `booking_days_by_key`, `booking_errors`), rate-limited HR batch PDF emailing via `github.com/otuschhoff/ztmail`, and streaming CSV/JSON/XLSX table exports via **`github.com/otuschhoff/tblx`**.
- **Files:** `reports/{pdf,export,batch_mail}.go`, `reports/templates/*`, `reports/*_test.go`.
- **Acceptance Criteria:** All 8 PDFs render valid non-empty PDF bytes in both `en` and `de` with `CGO_ENABLED=0` and zero external binaries; RBAC scoping prevents employees from exporting other employees' data; `tblx` CSV/XLSX exports sanitize formula-injection prefixes (`=`, `+`, `-`, `@`).
- **Verify:** `go test -race ./reports/... && golangci-lint run && CGO_ENABLED=0 go build ./cmd/kintai`

### Phase 8: Full-Schema Online MSSQL → SQLite Migration & Cutover (`migrate`)
- **Depends On:** Phase 2
- **Goal:** Implement zero-data-loss introspection and online sync of **all** source SQL Server user tables (active and dormant) into local pure-Go SQLite: `_kintai_schema_meta`, resumable bulk copy (`_kintai_sync_state`), incremental delta sync, streaming SHA-256 checksum verification, controlled read-only drain & cutover (`kintai migrate init|sync|verify|cutover|backup`), and read-only dormant-table archive export.
- **Files:** `migrate/{schema,sync,verify,cutover}.go` + comprehensive unit/conformity tests.
- **Acceptance Criteria:** 100% of source user tables copy with lossless metadata; cutover refuses on any row-count or checksum mismatch; `kintai` operates cleanly in pure `sqlite` mode with MSSQL unreachable.
- **Verify:** `go test -race ./migrate/... && golangci-lint run && CGO_ENABLED=0 go build ./cmd/kintai`

### Phase 9: HTTP Server, REST API & Bounded SSE Hub (`web/*.go`)
- **Depends On:** Phases 1, 4, 5, 6, 7, 8
- **Goal:** Wire all REST endpoints (`api_attendance`, `api_requests`, `api_leave`, `api_hradmin`, `api_reports`, `api_migrate`), bounded per-client SSE hub (`api_sse.go`), panic-recovery & security-header middleware, CSRF protection, `http.MaxBytesReader`, and graceful read-only drain hook for cutover.
- **Files:** `web/{server,assets,api_attendance,api_requests,api_leave,api_hradmin,api_reports,api_migrate,api_sse}.go` + `httptest` suite covering all 4 RBAC tiers, CSRF rejection, `409` conflicts, `503` drain mode, and panic recovery.
- **Acceptance Criteria:** Every endpoint enforces explicit RBAC tier; all mutations verify CSRF; slow SSE clients never block event producers.
- **Verify:** `go test -race ./web/... && golangci-lint run`

### Phase 10: Embedded Svelte 5 Bilingual SPA (Dark + Light, Mobile-Ready) & Hardening (`web/frontend`, `deploy`)
- **Depends On:** Phase 9
- **Goal:** Build the Svelte 5 + TypeScript + Tailwind v4 SPA (`KintaiLogo.svelte` from `docs/logo.svg`, `Sidebar`, `MobileNav`, `CommandPalette`, `DataTable` with `localStorage` column persistence + `tblx` export, `MultiFilterPicker`, `DetailPane`, `StatusBadge`, EN/DE i18n, Dark/Light/System theme toggle, and all employee/manager/HR/admin views), embed via `//go:embed`, add hardened systemd/Windows service manifests, and run final clean-room & security verification.
- **Files:** `web/frontend/**`, `deploy/**`, `docs/improvements.md`.
- **Acceptance Criteria:** Dark and light modes and mobile/desktop layouts pass visual & contrast QA; `svelte-check`, Vitest, `go test -race ./...`, `golangci-lint run`, `govulncheck ./...`, and `CGO_ENABLED=0 go build ./cmd/kintai` all pass with zero warnings; clean-room grep returns zero violations.
- **Verify:** `cd web/frontend && npm run check && npm test && npm run build && cd ../.. && go test -race ./... && golangci-lint run && CGO_ENABLED=0 go build ./cmd/kintai`
