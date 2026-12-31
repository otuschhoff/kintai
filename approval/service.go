// Package approval implements multi-level absence and time-booking correction
// request workflows, workday counting, substitute approver RBAC, optimistic
// concurrency transitions, atomic history logging, and workflow notifications.
package approval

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
	"github.com/otuschhoff/kintai/notify"
	"github.com/otuschhoff/kintai/store"
)

// DecisionAction represents a user's action on an open workflow request.
type DecisionAction string

const (
	// ActionApprove advances the request to the next approval level or queues it for commit (-1).
	ActionApprove DecisionAction = "approve"
	// ActionReject terminates the request as rejected (-3); requires a non-empty comment.
	ActionReject DecisionAction = "reject"
	// ActionWithdraw allows the requesting employee (or HR) to withdraw an open request (-4).
	ActionWithdraw DecisionAction = "withdraw"
)

// SubmitAbsenceResult returns the created request ID, counted leave days, and projected balance.
type SubmitAbsenceResult struct {
	RequestID            int64                `json:"request_id"`
	InitialLevel         domain.WorkflowLevel `json:"initial_level"`
	RequestedDays        domain.CentiDays     `json:"requested_days"`
	ProjectedRemaining   domain.CentiDays     `json:"projected_remaining"`
	NegativeLeaveWarning bool                 `json:"negative_leave_warning"`
}

// Service orchestrates absence and booking-correction approval state machines.
type Service struct {
	st       *store.Store
	leaveSvc *leave.Service
	notifier *notify.Notifier
	auditor  *audit.Logger
	now      func() time.Time
}

// NewService constructs an approval [Service].
func NewService(
	st *store.Store,
	leaveSvc *leave.Service,
	notifier *notify.Notifier,
	auditor *audit.Logger,
	now func() time.Time,
) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{
		st:       st,
		leaveSvc: leaveSvc,
		notifier: notifier,
		auditor:  auditor,
		now:      now,
	}
}

// CountRequestDays counts eligible workdays in [req.FromDate .. req.ToDate] in exact [domain.CentiDays],
// respecting weekends, public holidays (FEIERTAGE / PERSONENKALENDER FG), and half-day booking keys.
func (s *Service) CountRequestDays(ctx context.Context, req domain.AbsenceRequest) (domain.CentiDays, domain.BookingKey, error) {
	if err := req.Validate(); err != nil {
		return 0, domain.BookingKey{}, fmt.Errorf("validate absence request: %w", err)
	}
	bk, err := s.lookupBookingKey(ctx, req.BookingCode)
	if err != nil {
		return 0, domain.BookingKey{}, err
	}
	holSet, err := s.loadHolidaySet(ctx, req.Employee, req.FromDate, req.ToDate)
	if err != nil {
		return 0, domain.BookingKey{}, err
	}

	perDay := domain.FullDay
	if bk.IsHalfDay() {
		perDay = domain.HalfDay
	}

	var total domain.CentiDays
	start := dateOnly(req.FromDate)
	end := dateOnly(req.ToDate)
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Saturday && !req.IncludeSaturday {
			continue
		}
		if d.Weekday() == time.Sunday && !req.IncludeSunday {
			continue
		}
		if holSet[d] && !req.IncludeHolidays {
			continue
		}
		next, addErr := total.Add(perDay)
		if addErr != nil {
			return 0, domain.BookingKey{}, fmt.Errorf("accumulate request days: %w", addErr)
		}
		total = next
	}
	return total, bk, nil
}

// SubmitAbsenceRequest validates, counts workdays, projects vacation balance, resolves the
// employee's approval chain (WEBFREIGABENEU WBFMODUL=0), persists ANTRAEGE, and notifies approvers.
func (s *Service) SubmitAbsenceRequest(
	ctx context.Context,
	actor auth.Identity,
	req domain.AbsenceRequest,
) (SubmitAbsenceResult, error) {
	days, bk, err := s.CountRequestDays(ctx, req)
	if err != nil {
		return SubmitAbsenceResult{}, err
	}

	var projRem domain.CentiDays
	var negWarn bool
	if bk.IsVacation() && s.leaveSvc != nil {
		projRem, negWarn, err = s.leaveSvc.ProjectAfterRequest(ctx, nil, req.Employee, req.FromDate.Year(), days)
		if err != nil {
			return SubmitAbsenceResult{}, fmt.Errorf("project vacation balance: %w", err)
		}
	}

	rules, err := s.st.ListApprovalRules(ctx, nil, req.Employee, domain.ModuleAbsence)
	if err != nil {
		return SubmitAbsenceResult{}, fmt.Errorf("load absence approval chain: %w", err)
	}
	initialLevel, notifyIDs := resolveInitialLevel(rules)
	req.CurrentLevel = initialLevel
	req.TargetLevel = domain.LevelBooked
	req.RequestedDays = days

	var createdID int64
	if txErr := s.st.WithTx(ctx, func(txCtx context.Context, tx *sql.Tx) error {
		id, createErr := s.st.CreateAbsenceRequest(txCtx, tx, req)
		if createErr != nil {
			return fmt.Errorf("create absence request: %w", createErr)
		}
		createdID = id
		if s.notifier != nil && len(notifyIDs) > 0 {
			if nErr := s.notifier.Notify(txCtx, tx, notify.WorkflowNotice{
				RequestID:       id,
				IsAbsence:       true,
				RecipientWebIDs: notifyIDs,
				Subject:         fmt.Sprintf("Absence request #%d awaiting approval", id),
				Body:            fmt.Sprintf("Employee %d/%d requested %s (%s days).", req.Employee.CompanyID, req.Employee.EmployeeNo, req.BookingCode, days),
			}); nErr != nil {
				return fmt.Errorf("notify approvers: %w", nErr)
			}
		}
		return nil
	}); txErr != nil {
		return SubmitAbsenceResult{}, fmt.Errorf("submit absence request tx: %w", txErr)
	}

	s.recordAudit(ctx, actor, "approval.absence.submit", fmt.Sprintf("antrag:%d", createdID),
		fmt.Sprintf("code=%s days=%s level=%d", req.BookingCode, days, initialLevel))

	return SubmitAbsenceResult{
		RequestID:            createdID,
		InitialLevel:         initialLevel,
		RequestedDays:        days,
		ProjectedRemaining:   projRem,
		NegativeLeaveWarning: negWarn,
	}, nil
}

// SubmitAbsenceCancellation submits a cancellation request referencing a booked (-100) absence.
func (s *Service) SubmitAbsenceCancellation(
	ctx context.Context,
	actor auth.Identity,
	originalID int64,
	comment string,
) (SubmitAbsenceResult, error) {
	orig, err := s.st.GetAbsenceRequest(ctx, nil, originalID)
	if err != nil {
		return SubmitAbsenceResult{}, fmt.Errorf("load original absence %d: %w", originalID, err)
	}
	if !isOwnerOrHR(actor, orig.Employee) {
		return SubmitAbsenceResult{}, domain.ErrForbidden
	}
	if orig.CurrentLevel != domain.LevelBooked {
		return SubmitAbsenceResult{}, domain.ValidationError{Field: "original_id", Reason: "only booked (-100) requests can be cancelled"}
	}
	cancelReq := orig
	cancelReq.ID = 0
	cancelReq.CancelTargetID = &originalID
	cancelReq.Comment = strings.TrimSpace(comment)
	return s.SubmitAbsenceRequest(ctx, actor, cancelReq)
}

// ActOnAbsenceRequest executes approve, reject, or withdraw on an open ANTRAEGE row,
// enforcing multi-level & substitute approver RBAC and optimistic concurrency.
func (s *Service) ActOnAbsenceRequest(
	ctx context.Context,
	actor auth.Identity,
	requestID int64,
	action DecisionAction,
	comment string,
) (domain.WorkflowLevel, error) {
	return s.actOnRequest(ctx, actor, domain.ModuleAbsence, requestID, action, comment)
}

// SubmitBookingCorrection creates a new BUCHUNGSANTRAEGE request and routes it to WBFMODUL=1 approvers.
func (s *Service) SubmitBookingCorrection(
	ctx context.Context,
	actor auth.Identity,
	req domain.BookingCorrectionRequest,
) (int64, domain.WorkflowLevel, error) {
	if err := req.Validate(); err != nil {
		return 0, 0, fmt.Errorf("validate booking correction: %w", err)
	}
	rules, err := s.st.ListApprovalRules(ctx, nil, req.Employee, domain.ModuleBookingCorrection)
	if err != nil {
		return 0, 0, fmt.Errorf("load booking correction approval chain: %w", err)
	}
	initialLevel, notifyIDs := resolveInitialLevel(rules)
	req.CurrentLevel = initialLevel

	var createdID int64
	if txErr := s.st.WithTx(ctx, func(txCtx context.Context, tx *sql.Tx) error {
		id, createErr := s.st.CreateBookingCorrection(txCtx, tx, req)
		if createErr != nil {
			return fmt.Errorf("create booking correction: %w", createErr)
		}
		createdID = id
		if s.notifier != nil && len(notifyIDs) > 0 {
			if nErr := s.notifier.Notify(txCtx, tx, notify.WorkflowNotice{
				RequestID:       id,
				IsAbsence:       false,
				RecipientWebIDs: notifyIDs,
				Subject:         fmt.Sprintf("Booking correction #%d awaiting approval", id),
				Body:            fmt.Sprintf("Booking correction #%d submitted for %s.", id, req.Day.Format("2006-01-02")),
			}); nErr != nil {
				return fmt.Errorf("notify correction approvers: %w", nErr)
			}
		}
		return nil
	}); txErr != nil {
		return 0, 0, fmt.Errorf("submit booking correction tx: %w", txErr)
	}

	s.recordAudit(ctx, actor, "approval.correction.submit", fmt.Sprintf("buchungsantrag:%d", createdID),
		fmt.Sprintf("day=%s level=%d", req.Day.Format("2006-01-02"), initialLevel))
	return createdID, initialLevel, nil
}

// ActOnBookingCorrection executes approve, reject, or withdraw on an open BUCHUNGSANTRAEGE row.
func (s *Service) ActOnBookingCorrection(
	ctx context.Context,
	actor auth.Identity,
	requestID int64,
	action DecisionAction,
	comment string,
) (domain.WorkflowLevel, error) {
	return s.actOnRequest(ctx, actor, domain.ModuleBookingCorrection, requestID, action, comment)
}

func (s *Service) actOnRequest(
	ctx context.Context,
	actor auth.Identity,
	mod domain.ApprovalModule,
	requestID int64,
	action DecisionAction,
	comment string,
) (domain.WorkflowLevel, error) {
	spec, err := s.loadDecisionSpec(ctx, actor, mod, requestID, action, comment)
	if err != nil {
		return 0, err
	}
	return s.executeDecision(ctx, spec)
}

func (s *Service) loadDecisionSpec(
	ctx context.Context,
	actor auth.Identity,
	mod domain.ApprovalModule,
	requestID int64,
	action DecisionAction,
	comment string,
) (decisionSpec, error) {
	spec := decisionSpec{
		actor:     actor,
		module:    mod,
		requestID: requestID,
		action:    action,
		comment:   comment,
	}
	if mod == domain.ModuleAbsence {
		req, err := s.st.GetAbsenceRequest(ctx, nil, requestID)
		if err != nil {
			return decisionSpec{}, fmt.Errorf("load absence request %d: %w", requestID, err)
		}
		spec.owner = req.Employee
		spec.currentLevel = req.CurrentLevel
		spec.isAbsence = true
		spec.auditAction = "approval.absence." + string(action)
		spec.auditTarget = fmt.Sprintf("antrag:%d", requestID)
		spec.subjectLabel = "Absence request"
		spec.transition = s.st.TransitionAbsenceRequest
		return spec, nil
	}
	req, err := s.st.GetBookingCorrection(ctx, nil, requestID)
	if err != nil {
		return decisionSpec{}, fmt.Errorf("load booking correction %d: %w", requestID, err)
	}
	spec.owner = req.Employee
	spec.currentLevel = req.CurrentLevel
	spec.auditAction = "approval.correction." + string(action)
	spec.auditTarget = fmt.Sprintf("buchungsantrag:%d", requestID)
	spec.subjectLabel = "Booking correction"
	spec.transition = s.st.TransitionBookingCorrection
	return spec, nil
}

type transitionFn func(
	ctx context.Context,
	tx store.Executor,
	id int64,
	expectedFrom, nextLevel domain.WorkflowLevel,
	actorWebID int,
	comment string,
	at time.Time,
) error

type decisionSpec struct {
	actor        auth.Identity
	owner        domain.EmployeeKey
	module       domain.ApprovalModule
	requestID    int64
	currentLevel domain.WorkflowLevel
	action       DecisionAction
	comment      string
	isAbsence    bool
	auditAction  string
	auditTarget  string
	subjectLabel string
	transition   transitionFn
}

func (s *Service) executeDecision(ctx context.Context, spec decisionSpec) (domain.WorkflowLevel, error) {
	rules, err := s.st.ListApprovalRules(ctx, nil, spec.owner, spec.module)
	if err != nil {
		return 0, fmt.Errorf("load approval rules: %w", err)
	}
	nextLevel, notifyIDs, err := evaluateDecision(spec.actor, spec.owner, spec.currentLevel, rules, spec.action, spec.comment)
	if err != nil {
		return 0, err
	}

	now := s.now().UTC()
	trimmedComment := strings.TrimSpace(spec.comment)
	if txErr := s.st.WithTx(ctx, func(txCtx context.Context, tx *sql.Tx) error {
		if tErr := spec.transition(txCtx, tx, spec.requestID, spec.currentLevel, nextLevel, spec.actor.WebUserID, trimmedComment, now); tErr != nil {
			return fmt.Errorf("transition workflow request: %w", tErr)
		}
		if s.notifier != nil && len(notifyIDs) > 0 {
			if nErr := s.notifier.Notify(txCtx, tx, notify.WorkflowNotice{
				RequestID:       spec.requestID,
				IsAbsence:       spec.isAbsence,
				RecipientWebIDs: notifyIDs,
				Subject:         fmt.Sprintf("%s #%d updated (%s)", spec.subjectLabel, spec.requestID, spec.action),
				Body:            fmt.Sprintf("%s #%d transitioned to level %d.", spec.subjectLabel, spec.requestID, nextLevel),
			}); nErr != nil {
				return fmt.Errorf("notify workflow decision: %w", nErr)
			}
		}
		return nil
	}); txErr != nil {
		return 0, fmt.Errorf("workflow decision tx: %w", txErr)
	}

	s.recordAudit(ctx, spec.actor, spec.auditAction, spec.auditTarget,
		fmt.Sprintf("%d->%d", spec.currentLevel, nextLevel))
	return nextLevel, nil
}

func evaluateDecision(
	actor auth.Identity,
	owner domain.EmployeeKey,
	currentLevel domain.WorkflowLevel,
	rules []domain.ApprovalRule,
	action DecisionAction,
	comment string,
) (domain.WorkflowLevel, []int, error) {
	if !currentLevel.IsOpen() {
		return 0, nil, fmt.Errorf("%w: request at level %d is not open", domain.ErrInvalidStateTransition, currentLevel)
	}
	switch action {
	case ActionWithdraw:
		if !isOwnerOrHR(actor, owner) {
			return 0, nil, domain.ErrForbidden
		}
		return domain.LevelWithdrawn, nil, nil
	case ActionReject:
		if !canApproveLevel(actor, currentLevel, rules) {
			return 0, nil, domain.ErrForbidden
		}
		if strings.TrimSpace(comment) == "" {
			return 0, nil, domain.ValidationError{Field: "comment", Reason: "rejection comment is required"}
		}
		return domain.LevelRejected, nil, nil
	case ActionApprove:
		if !canApproveLevel(actor, currentLevel, rules) {
			return 0, nil, domain.ErrForbidden
		}
		nextLvl, recipients := resolveNextLevel(currentLevel, rules)
		return nextLvl, recipients, nil
	default:
		return 0, nil, domain.ValidationError{Field: "action", Reason: "unsupported decision action"}
	}
}

func resolveInitialLevel(rules []domain.ApprovalRule) (domain.WorkflowLevel, []int) {
	for _, r := range rules {
		if r.Level >= int(domain.LevelFirstApprover) {
			return domain.WorkflowLevel(r.Level), collectRuleRecipients(rules, r.Level)
		}
	}
	return domain.LevelQueuedToBook, nil
}

func resolveNextLevel(current domain.WorkflowLevel, rules []domain.ApprovalRule) (domain.WorkflowLevel, []int) {
	for _, r := range rules {
		if r.Level > int(current) {
			return domain.WorkflowLevel(r.Level), collectRuleRecipients(rules, r.Level)
		}
	}
	return domain.LevelQueuedToBook, nil
}

func collectRuleRecipients(rules []domain.ApprovalRule, level int) []int {
	var ids []int
	for _, r := range rules {
		if r.Level != level {
			continue
		}
		if r.ApproverID > 0 {
			ids = append(ids, r.ApproverID)
		}
		if r.SubstituteID > 0 && r.SubstituteID != r.ApproverID {
			ids = append(ids, r.SubstituteID)
		}
	}
	return ids
}

func canApproveLevel(actor auth.Identity, current domain.WorkflowLevel, rules []domain.ApprovalRule) bool {
	if actor.Role.AtLeast(auth.RoleHR) {
		return true
	}
	if actor.WebUserID <= 0 {
		return false
	}
	for _, r := range rules {
		if r.Level == int(current) && (r.ApproverID == actor.WebUserID || r.SubstituteID == actor.WebUserID) {
			return true
		}
	}
	return false
}

func isOwnerOrHR(actor auth.Identity, owner domain.EmployeeKey) bool {
	if actor.Role.AtLeast(auth.RoleHR) {
		return true
	}
	return actor.CompanyID == owner.CompanyID && actor.EmployeeNo == owner.EmployeeNo
}

func (s *Service) lookupBookingKey(ctx context.Context, code string) (domain.BookingKey, error) {
	keys, err := s.st.ListBookingKeysCached(ctx, nil)
	if err != nil {
		return domain.BookingKey{}, fmt.Errorf("load booking keys: %w", err)
	}
	target := strings.TrimSpace(code)
	for _, k := range keys {
		if strings.EqualFold(k.Code, target) {
			return k, nil
		}
	}
	return domain.BookingKey{}, fmt.Errorf("%w: unknown booking key %q", domain.ErrValidation, code)
}

func (s *Service) loadHolidaySet(ctx context.Context, emp domain.EmployeeKey, from, to time.Time) (map[time.Time]bool, error) {
	holSet := make(map[time.Time]bool)
	cal, err := s.st.ListCalendarRange(ctx, nil, emp, from, to)
	if err != nil {
		return nil, fmt.Errorf("load calendar for holiday check: %w", err)
	}
	for _, e := range cal {
		if strings.EqualFold(e.Code1, "FG") || strings.EqualFold(e.Code2, "FG") {
			holSet[dateOnly(e.Date)] = true
		}
	}
	if employee, empErr := s.st.GetCurrentEmployee(ctx, nil, emp, to); empErr == nil && employee.HolidayGroupID > 0 {
		if hols, hErr := s.st.ListHolidays(ctx, nil, employee.HolidayGroupID, from, to); hErr == nil {
			for _, h := range hols {
				if !h.HalfDay {
					holSet[dateOnly(h.Date)] = true
				}
			}
		}
	}
	return holSet, nil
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
