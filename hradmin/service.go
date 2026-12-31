// Package hradmin implements HR administrative workflows replacing the legacy
// desktop client: direct sickness/restricted-absence & bulk bookings (with dry-run
// preview and sick-over-vacation balance restoration), booking-error triage,
// Einzelkorrektur day editing, manual ZEITKONTENWERTE overrides, effective-dated
// employee lifecycle & offboarding cleanup, badge sync, vacation adjustments,
// approval-chain editing, and Working-Hours Act (AZG) compliance monitoring.
package hradmin

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/otuschhoff/kintai/audit"
	"github.com/otuschhoff/kintai/auth"
	"github.com/otuschhoff/kintai/domain"
	"github.com/otuschhoff/kintai/leave"
	"github.com/otuschhoff/kintai/sekibridge"
	"github.com/otuschhoff/kintai/store"
)

const (
	stampTimeFormat = "2006-01-02 15:04"
)

// BulkBookingChange describes one employee-day affected by ApplyBulkBooking.
type BulkBookingChange struct {
	Employee domain.EmployeeKey `json:"employee"`
	Date     time.Time          `json:"date"`
	OldCode  string             `json:"old_code"`
	NewCode  string             `json:"new_code"`
}

// BulkBookingResult summarizes the preview or committed outcome of ApplyBulkBooking.
type BulkBookingResult struct {
	DryRun  bool                `json:"dry_run"`
	Changes []BulkBookingChange `json:"changes"`
}

// Service implements HR administrative workflows. Every mutating method requires RoleHR+.
type Service struct {
	st       *store.Store
	leaveSvc *leave.Service
	seki     *sekibridge.Client
	auditor  *audit.Logger
	now      func() time.Time
}

// NewService constructs an HR administration [Service].
func NewService(
	st *store.Store,
	leaveSvc *leave.Service,
	seki *sekibridge.Client,
	auditor *audit.Logger,
	now func() time.Time,
) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{
		st:       st,
		leaveSvc: leaveSvc,
		seki:     seki,
		auditor:  auditor,
		now:      now,
	}
}

// ApplyBulkBooking previews (when spec.DryRun is true, performing zero DB writes) or commits
// an HR direct sickness/restricted-absence or bulk booking operation across spec.Employees.
// When replacing a vacation code (e.g. UG -> KG), it automatically recalculates and persists URLAUB.
func (s *Service) ApplyBulkBooking(
	ctx context.Context,
	actor auth.Identity,
	spec domain.BulkBookingSpec,
) (BulkBookingResult, error) {
	if !actor.Role.AtLeast(auth.RoleHR) {
		return BulkBookingResult{}, domain.ErrForbidden
	}
	if err := spec.Validate(); err != nil {
		return BulkBookingResult{}, fmt.Errorf("validate bulk booking: %w", err)
	}

	changes, err := s.planBulkChanges(ctx, spec)
	if err != nil {
		return BulkBookingResult{}, err
	}
	if spec.DryRun || len(changes) == 0 {
		return BulkBookingResult{DryRun: spec.DryRun, Changes: changes}, nil
	}

	actorLabel := actor.ActorLabel()
	if err := s.commitBulkChanges(ctx, changes, actorLabel, spec.Comment); err != nil {
		return BulkBookingResult{}, err
	}

	s.recordAudit(ctx, actor, "hr.bulk_booking", "code:"+spec.BookingCode,
		fmt.Sprintf("mode=%s count=%d", spec.Mode, len(changes)))
	return BulkBookingResult{DryRun: false, Changes: changes}, nil
}

func (s *Service) commitBulkChanges(
	ctx context.Context,
	changes []BulkBookingChange,
	actorLabel, comment string,
) error {
	recalcKeys := make(map[empYearKey]bool)
	if txErr := s.st.WithTx(ctx, func(txCtx context.Context, tx *sql.Tx) error {
		for _, ch := range changes {
			if err := s.st.UpsertCalendarDay(txCtx, tx, ch.Employee, ch.Date, ch.NewCode, ""); err != nil {
				return fmt.Errorf("upsert calendar day: %w", err)
			}
			if err := s.st.InsertBulkBookingAudit(txCtx, tx, actorLabel, ch.Employee, ch.Date, ch.OldCode, ch.NewCode, comment); err != nil {
				return fmt.Errorf("insert bulk audit: %w", err)
			}
			if err := s.st.EnqueueTariffRecalc(txCtx, tx, ch.Employee, ch.Date); err != nil {
				return fmt.Errorf("enqueue tariff recalc: %w", err)
			}
			recalcKeys[empYearKey{emp: ch.Employee, year: ch.Date.Year()}] = true
		}
		return s.recalcLeaveBatch(txCtx, tx, recalcKeys, actorLabel)
	}); txErr != nil {
		return fmt.Errorf("commit bulk booking: %w", txErr)
	}
	return nil
}

func (s *Service) recalcLeaveBatch(ctx context.Context, tx *sql.Tx, keys map[empYearKey]bool, actorLabel string) error {
	if s.leaveSvc == nil {
		return nil
	}
	for k := range keys {
		if _, err := s.leaveSvc.Recalculate(ctx, tx, k.emp, k.year, actorLabel, true); err != nil {
			return fmt.Errorf("recalculate vacation balance: %w", err)
		}
	}
	return nil
}

type empYearKey struct {
	emp  domain.EmployeeKey
	year int
}

func (s *Service) planBulkChanges(ctx context.Context, spec domain.BulkBookingSpec) ([]BulkBookingChange, error) {
	start := dateOnly(spec.FromDate)
	end := dateOnly(spec.ToDate)
	newCode := strings.TrimSpace(spec.BookingCode)
	replaceCode := strings.TrimSpace(spec.ReplaceCode)

	var changes []BulkBookingChange
	for _, emp := range spec.Employees {
		cal, err := s.st.ListCalendarRange(ctx, nil, emp, start, end)
		if err != nil {
			return nil, fmt.Errorf("load calendar for bulk preview: %w", err)
		}
		byDate := make(map[time.Time]string, len(cal))
		for _, ce := range cal {
			byDate[dateOnly(ce.Date)] = ce.Code1
		}
		for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
			if spec.OnlyTargetDays && (d.Weekday() == time.Saturday || d.Weekday() == time.Sunday) {
				continue
			}
			cur := byDate[d]
			if spec.SkipHolidays && strings.EqualFold(cur, "FG") {
				continue
			}
			if !matchesBulkMode(spec.Mode, cur, replaceCode) {
				continue
			}
			changes = append(changes, BulkBookingChange{
				Employee: emp,
				Date:     d,
				OldCode:  cur,
				NewCode:  newCode,
			})
		}
	}
	return changes, nil
}

func matchesBulkMode(mode domain.BulkBookingMode, currentCode, replaceCode string) bool {
	if mode == domain.BulkFillEmpty {
		return currentCode == ""
	}
	return strings.EqualFold(currentCode, replaceCode)
}

// CorrectDay performs an HR Einzelkorrektur: atomically saves BUCHUNGEN/BUZEITEN/BUPAUSEN,
// updates PERSONENKALENDER when calendar codes are set, and enqueues TARIFBEARBEITUNGEN.
func (s *Service) CorrectDay(ctx context.Context, actor auth.Identity, day domain.BookingDay) error {
	if !actor.Role.AtLeast(auth.RoleHR) {
		return domain.ErrForbidden
	}
	if err := day.Employee.Validate(); err != nil {
		return fmt.Errorf("validate employee key: %w", err)
	}
	stamp := fmt.Sprintf("%s / %s", actor.ActorLabel(), s.now().UTC().Format(stampTimeFormat))

	if txErr := s.st.WithTx(ctx, func(txCtx context.Context, tx *sql.Tx) error {
		if err := s.st.SaveBookingDay(txCtx, tx, day, stamp); err != nil {
			return fmt.Errorf("save booking day: %w", err)
		}
		if day.CalendarCode1 != "" || day.CalendarCode2 != "" {
			if err := s.st.UpsertCalendarDay(txCtx, tx, day.Employee, day.Date, day.CalendarCode1, day.CalendarCode2); err != nil {
				return fmt.Errorf("sync calendar day: %w", err)
			}
		}
		if err := s.st.EnqueueTariffRecalc(txCtx, tx, day.Employee, day.Date); err != nil {
			return fmt.Errorf("enqueue tariff recalc: %w", err)
		}
		return nil
	}); txErr != nil {
		return fmt.Errorf("correct day tx: %w", txErr)
	}

	s.recordAudit(ctx, actor, "hr.day_correction",
		fmt.Sprintf("%d/%d@%s", day.Employee.CompanyID, day.Employee.EmployeeNo, day.Date.Format("2006-01-02")),
		fmt.Sprintf("intervals=%d breaks=%d err=%d", len(day.Intervals), len(day.Breaks), day.ErrorCode))
	return nil
}

// ListBookingErrors returns open BUCHUNGEN rows with BUFEHLER != 0 for HR error triage.
func (s *Service) ListBookingErrors(
	ctx context.Context,
	actor auth.Identity,
	from, to time.Time,
	page store.PageRequest,
) ([]domain.BookingDay, error) {
	if !actor.Role.AtLeast(auth.RoleHR) {
		return nil, domain.ErrForbidden
	}
	rows, err := s.st.ListBookingErrorDays(ctx, nil, from, to, page)
	if err != nil {
		return nil, fmt.Errorf("list booking errors: %w", err)
	}
	return rows, nil
}

// ApplyManualAccountOverride writes an HR manual monthly input on ZEITKONTENWERTE
// (e.g. account 105 payout, 102 correction, 131/151 cap) and queues tariff recalculation.
func (s *Service) ApplyManualAccountOverride(
	ctx context.Context,
	actor auth.Identity,
	ov domain.ManualAccountOverride,
) error {
	if !actor.Role.AtLeast(auth.RoleHR) {
		return domain.ErrForbidden
	}
	if err := ov.Validate(); err != nil {
		return fmt.Errorf("validate manual account override: %w", err)
	}
	monthStart := time.Date(ov.Year, time.Month(ov.Month), 1, 0, 0, 0, 0, time.UTC)

	if txErr := s.st.WithTx(ctx, func(txCtx context.Context, tx *sql.Tx) error {
		if err := s.st.UpsertManualAccountOverride(txCtx, tx, ov); err != nil {
			return fmt.Errorf("upsert manual account override: %w", err)
		}
		if err := s.st.EnqueueTariffRecalc(txCtx, tx, ov.Employee, monthStart); err != nil {
			return fmt.Errorf("enqueue tariff recalc: %w", err)
		}
		return nil
	}); txErr != nil {
		return fmt.Errorf("manual account override tx: %w", txErr)
	}

	s.recordAudit(ctx, actor, "hr.account_override",
		fmt.Sprintf("%d/%d@%04d-%02d", ov.Employee.CompanyID, ov.Employee.EmployeeNo, ov.Year, ov.Month),
		fmt.Sprintf("acct=%d val=%s reason=%s", ov.AccountID, ov.Value.FormatHHMM(), ov.Reason))
	return nil
}

// UpsertEmployee creates or updates an effective-dated PERSONAL slice, atomically enqueuing
// AUSWEISWARTESCHLANGE when syncBadge is true, and optionally notifying seki post-commit.
func (s *Service) UpsertEmployee(
	ctx context.Context,
	actor auth.Identity,
	emp domain.Employee,
	syncBadge bool,
) error {
	if !actor.Role.AtLeast(auth.RoleHR) {
		return domain.ErrForbidden
	}
	if err := emp.Validate(); err != nil {
		return fmt.Errorf("validate employee: %w", err)
	}

	if txErr := s.st.WithTx(ctx, func(txCtx context.Context, tx *sql.Tx) error {
		if err := s.st.UpsertEmployeeSlice(txCtx, tx, emp); err != nil {
			return fmt.Errorf("upsert employee slice: %w", err)
		}
		if syncBadge {
			if err := s.st.EnqueueBadgeSync(txCtx, tx, emp.Key); err != nil {
				return fmt.Errorf("enqueue badge sync: %w", err)
			}
		}
		return nil
	}); txErr != nil {
		return fmt.Errorf("upsert employee tx: %w", txErr)
	}

	if syncBadge && s.seki != nil && s.seki.Enabled() {
		_ = s.seki.TriggerDBSync(ctx, actor.ActorLabel())
	}
	s.recordAudit(ctx, actor, "hr.employee.upsert",
		fmt.Sprintf("%d/%d", emp.Key.CompanyID, emp.Key.EmployeeNo),
		fmt.Sprintf("valid_from=%s sync_badge=%v", emp.ValidFrom.Format("2006-01-02"), syncBadge))
	return nil
}

// OffboardEmployee marks an employee terminated on exitDate, optionally removes all
// post-termination bookings strictly after exitDate, recalculates pro-rata final leave,
// and enqueues badge revocation inside one transaction.
func (s *Service) OffboardEmployee(
	ctx context.Context,
	actor auth.Identity,
	empKey domain.EmployeeKey,
	exitDate time.Time,
	deletePostExit bool,
) error {
	if !actor.Role.AtLeast(auth.RoleHR) {
		return domain.ErrForbidden
	}
	exitDay := dateOnly(exitDate)
	emp, err := s.st.GetCurrentEmployee(ctx, nil, empKey, exitDay)
	if err != nil {
		return fmt.Errorf("load employee for offboarding: %w", err)
	}
	emp.TerminationDate = &exitDay
	emp.Active = false

	actorLabel := actor.ActorLabel()
	if txErr := s.st.WithTx(ctx, func(txCtx context.Context, tx *sql.Tx) error {
		if err := s.st.UpsertEmployeeSlice(txCtx, tx, emp); err != nil {
			return fmt.Errorf("update offboarded employee: %w", err)
		}
		if deletePostExit {
			if err := s.st.DeletePostExitBookings(txCtx, tx, empKey, exitDay); err != nil {
				return fmt.Errorf("delete post-exit bookings: %w", err)
			}
		}
		if s.leaveSvc != nil {
			if _, lErr := s.leaveSvc.Recalculate(txCtx, tx, empKey, exitDay.Year(), actorLabel, true); lErr != nil {
				return fmt.Errorf("recalculate final leave: %w", lErr)
			}
		}
		if err := s.st.EnqueueBadgeSync(txCtx, tx, empKey); err != nil {
			return fmt.Errorf("enqueue badge revocation: %w", err)
		}
		return nil
	}); txErr != nil {
		return fmt.Errorf("offboard employee tx: %w", txErr)
	}

	s.recordAudit(ctx, actor, "hr.employee.offboard",
		fmt.Sprintf("%d/%d", empKey.CompanyID, empKey.EmployeeNo),
		fmt.Sprintf("exit=%s delete_post_exit=%v", exitDay.Format("2006-01-02"), deletePostExit))
	return nil
}

// AddVacationAdjustment records an audited URLAUBSKORREKTUR row and recalculates URLAUB atomically.
func (s *Service) AddVacationAdjustment(
	ctx context.Context,
	actor auth.Identity,
	adj domain.VacationAdjustment,
) (domain.VacationBalance, error) {
	if !actor.Role.AtLeast(auth.RoleHR) {
		return domain.VacationBalance{}, domain.ErrForbidden
	}
	adj.Actor = actor.ActorLabel()
	if adj.Timestamp.IsZero() {
		adj.Timestamp = s.now().UTC()
	}
	if err := adj.Validate(); err != nil {
		return domain.VacationBalance{}, fmt.Errorf("validate vacation adjustment: %w", err)
	}

	var updated domain.VacationBalance
	if txErr := s.st.WithTx(ctx, func(txCtx context.Context, tx *sql.Tx) error {
		if err := s.st.InsertVacationAdjustment(txCtx, tx, adj); err != nil {
			return fmt.Errorf("insert vacation adjustment: %w", err)
		}
		if s.leaveSvc != nil {
			res, lErr := s.leaveSvc.Recalculate(txCtx, tx, adj.Employee, adj.Year, adj.Actor, true)
			if lErr != nil {
				return fmt.Errorf("recalculate vacation after adjustment: %w", lErr)
			}
			updated = res.Balance
		}
		return nil
	}); txErr != nil {
		return domain.VacationBalance{}, fmt.Errorf("add vacation adjustment tx: %w", txErr)
	}

	s.recordAudit(ctx, actor, "hr.leave.adjust",
		fmt.Sprintf("%d/%d@%d", adj.Employee.CompanyID, adj.Employee.EmployeeNo, adj.Year),
		fmt.Sprintf("delta=%s reason=%s", adj.Delta, adj.Reason))
	return updated, nil
}

// UpdateApprovalChain replaces WEBFREIGABENEU rules for (emp, mod) inside a transaction.
func (s *Service) UpdateApprovalChain(
	ctx context.Context,
	actor auth.Identity,
	emp domain.EmployeeKey,
	mod domain.ApprovalModule,
	rules []domain.ApprovalRule,
) error {
	if !actor.Role.AtLeast(auth.RoleHR) {
		return domain.ErrForbidden
	}
	if txErr := s.st.WithTx(ctx, func(txCtx context.Context, tx *sql.Tx) error {
		return s.st.ReplaceApprovalRules(txCtx, tx, emp, mod, rules)
	}); txErr != nil {
		return fmt.Errorf("update approval chain tx: %w", txErr)
	}
	s.recordAudit(ctx, actor, "hr.approval_chain.update",
		fmt.Sprintf("%d/%d", emp.CompanyID, emp.EmployeeNo),
		fmt.Sprintf("module=%d levels=%d", mod, len(rules)))
	return nil
}

// ListAZGAlerts returns Working-Hours Act alerts from AZGBEARBEITUNGEN for HR compliance review.
func (s *Service) ListAZGAlerts(
	ctx context.Context,
	actor auth.Identity,
	from, to time.Time,
	page store.PageRequest,
) ([]domain.AZGAlert, error) {
	if !actor.Role.AtLeast(auth.RoleHR) {
		return nil, domain.ErrForbidden
	}
	alerts, err := s.st.ListAZGAlerts(ctx, nil, from, to, page)
	if err != nil {
		return nil, fmt.Errorf("list AZG alerts: %w", err)
	}
	return alerts, nil
}

func (s *Service) recordAudit(ctx context.Context, actor auth.Identity, action, target, detail string) {
	if s.auditor == nil {
		return
	}
	s.auditor.Record(ctx, audit.Event{
		Actor:   actor.ActorLabel(),
		Role:    actor.Role.String(),
		Action:  action,
		Target:  target,
		Outcome: audit.OutcomeSuccess,
		Detail:  detail,
	})
}

func dateOnly(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}
