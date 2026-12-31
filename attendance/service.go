// Package attendance implements employee dashboards, monthly timesheets, annual
// calendars, validated virtual-terminal PC clock-in/out, and the privacy-respecting,
// singleflight-cached Presence Board.
package attendance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/otuschhoff/kintai/audit"
	"github.com/otuschhoff/kintai/auth"
	"github.com/otuschhoff/kintai/domain"
	"github.com/otuschhoff/kintai/leave"
	"github.com/otuschhoff/kintai/store"
)

const (
	defaultDuplicateWindow = 2 * time.Minute
	defaultVirtualTerminal = 2001
	maxLastPunchEntries    = 2048
	presenceCacheTTL       = 60 * time.Second
	presenceCacheMax       = 1024
	returnScanMaxDays      = 366
	flextimeAccountDE      = 100
	flextimeAccountUK      = 3100
	maskedAbsenceLabel     = "Absent"
	remoteCodeHAF          = "HAF"
	remoteCodeMW           = "MW"
	remoteCodeHA           = "HA"
	clockInMinYear         = 1900
)

// Dashboard bundles an employee's current-day overview.
type Dashboard struct {
	Employee      domain.Employee        `json:"employee"`
	Date          time.Time              `json:"date"`
	Status        domain.PresenceStatus  `json:"status"`
	LiveElapsed   domain.Minutes         `json:"live_elapsed_minutes"`
	Today         domain.BookingDay      `json:"today"`
	FlextimeTotal domain.Minutes         `json:"flextime_total_minutes"`
	Vacation      domain.VacationBalance `json:"vacation"`
	NegativeLeave bool                   `json:"negative_leave_warning"`
}

// MonthlyTimesheet aggregates one calendar month of attendance for an employee.
type MonthlyTimesheet struct {
	Employee     domain.EmployeeKey  `json:"employee"`
	Year         int                 `json:"year"`
	Month        int                 `json:"month"`
	Days         []domain.BookingDay `json:"days"`
	TotalTarget  domain.Minutes      `json:"total_target_minutes"`
	TotalActual  domain.Minutes      `json:"total_actual_minutes"`
	TotalBreak   domain.Minutes      `json:"total_break_minutes"`
	TotalBalance domain.Minutes      `json:"total_balance_minutes"`
	ErrorDays    int                 `json:"error_days"`
}

// AnnualCalendar holds an employee's yearly calendar entries and site holidays.
type AnnualCalendar struct {
	Employee domain.EmployeeKey    `json:"employee"`
	Year     int                   `json:"year"`
	Entries  []store.CalendarEntry `json:"entries"`
	Holidays []domain.Holiday      `json:"holidays"`
}

type lastPunchRecord struct {
	action domain.ClockAction
	at     time.Time
}

type returnDateInfo struct {
	absentUntil    *time.Time
	expectedReturn *time.Time
	longAbsence    bool
	expiresAt      time.Time
}

// Service implements attendance, virtual clock-in, and presence-board business logic.
type Service struct {
	st        *store.Store
	leaveSvc  *leave.Service
	auditor   *audit.Logger
	dupWindow time.Duration
	now       func() time.Time

	punchMu   sync.Mutex
	lastPunch map[domain.EmployeeKey]lastPunchRecord

	sf      singleflight.Group
	retMu   sync.Mutex
	retInfo map[domain.EmployeeKey]returnDateInfo
}

// NewService constructs an attendance [Service].
func NewService(
	st *store.Store,
	leaveSvc *leave.Service,
	auditor *audit.Logger,
	now func() time.Time,
) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{
		st:        st,
		leaveSvc:  leaveSvc,
		auditor:   auditor,
		dupWindow: defaultDuplicateWindow,
		now:       now,
		lastPunch: make(map[domain.EmployeeKey]lastPunchRecord),
		retInfo:   make(map[domain.EmployeeKey]returnDateInfo),
	}
}

// GetDashboard assembles today's status, live elapsed time, flextime, and vacation summary.
func (s *Service) GetDashboard(ctx context.Context, emp domain.EmployeeKey) (Dashboard, error) {
	now := s.now().UTC()
	today := dateOnly(now)

	employee, err := s.st.GetCurrentEmployee(ctx, nil, emp, today)
	if err != nil {
		return Dashboard{}, fmt.Errorf("load dashboard employee: %w", err)
	}

	day, err := s.st.GetBookingDay(ctx, nil, emp, today)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return Dashboard{}, fmt.Errorf("load today bookings: %w", err)
	}
	if errors.Is(err, domain.ErrNotFound) {
		day = domain.BookingDay{Employee: emp, Date: today}
	}

	liveElapsed := computeLiveElapsed(day.Intervals, now)
	status := classifyTodayStatus(day.Intervals, "", now)

	flextime, err := s.loadFlextimeTotal(ctx, emp, today.Year(), int(today.Month()))
	if err != nil {
		return Dashboard{}, err
	}

	var vac domain.VacationBalance
	var negWarn bool
	if s.leaveSvc != nil {
		if res, lErr := s.leaveSvc.Recalculate(ctx, nil, emp, today.Year(), "", false); lErr == nil {
			vac = res.Balance
			negWarn = res.NegativeBalanceWarning
		}
	}

	return Dashboard{
		Employee:      employee,
		Date:          today,
		Status:        status,
		LiveElapsed:   liveElapsed,
		Today:         day,
		FlextimeTotal: flextime,
		Vacation:      vac,
		NegativeLeave: negWarn,
	}, nil
}

// GetMonthlyTimesheet returns merged BUCHUNGEN + PERSONENKALENDER rows and exact minute totals for a month.
func (s *Service) GetMonthlyTimesheet(
	ctx context.Context,
	emp domain.EmployeeKey,
	year, month int,
) (MonthlyTimesheet, error) {
	if err := emp.Validate(); err != nil {
		return MonthlyTimesheet{}, fmt.Errorf("validate employee key: %w", err)
	}
	if month < 1 || month > domain.MonthsPerYear {
		return MonthlyTimesheet{}, domain.ValidationError{Field: "month", Reason: "must be between 1 and 12"}
	}
	start := time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, -1)

	days, err := s.st.ListBookingDays(ctx, nil, emp, start, end)
	if err != nil {
		return MonthlyTimesheet{}, fmt.Errorf("list month bookings: %w", err)
	}
	calEntries, err := s.st.ListCalendarRange(ctx, nil, emp, start, end)
	if err != nil {
		return MonthlyTimesheet{}, fmt.Errorf("list month calendar: %w", err)
	}
	calByDate := make(map[time.Time]store.CalendarEntry, len(calEntries))
	for _, ce := range calEntries {
		calByDate[dateOnly(ce.Date)] = ce
	}

	ts := MonthlyTimesheet{
		Employee: emp,
		Year:     year,
		Month:    month,
		Days:     make([]domain.BookingDay, 0, len(days)),
	}
	for _, d := range days {
		if ce, ok := calByDate[dateOnly(d.Date)]; ok {
			d.CalendarCode1 = ce.Code1
			d.CalendarCode2 = ce.Code2
		}
		ts.Days = append(ts.Days, d)
		ts.TotalTarget += d.Target
		ts.TotalActual += d.Actual
		ts.TotalBreak += d.BreakTotal
		ts.TotalBalance += d.Balance
		if d.ErrorCode != 0 {
			ts.ErrorDays++
		}
	}
	return ts, nil
}

// GetAnnualCalendar returns PERSONENKALENDER entries and FEIERTAGE holidays for (emp, year).
func (s *Service) GetAnnualCalendar(ctx context.Context, emp domain.EmployeeKey, year int) (AnnualCalendar, error) {
	if err := emp.Validate(); err != nil {
		return AnnualCalendar{}, fmt.Errorf("validate employee key: %w", err)
	}
	start := time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(year, time.December, 31, 0, 0, 0, 0, time.UTC)

	employee, err := s.st.GetCurrentEmployee(ctx, nil, emp, end)
	if err != nil {
		return AnnualCalendar{}, fmt.Errorf("load employee for annual calendar: %w", err)
	}
	entries, err := s.st.ListCalendarRange(ctx, nil, emp, start, end)
	if err != nil {
		return AnnualCalendar{}, fmt.Errorf("list annual calendar: %w", err)
	}
	var hols []domain.Holiday
	if employee.HolidayGroupID > 0 {
		hols, err = s.st.ListHolidays(ctx, nil, employee.HolidayGroupID, start, end)
		if err != nil {
			return AnnualCalendar{}, fmt.Errorf("list holidays: %w", err)
		}
	}
	return AnnualCalendar{
		Employee: emp,
		Year:     year,
		Entries:  entries,
		Holidays: hols,
	}, nil
}

// SubmitClockEvent validates an employee's virtual-terminal web clock-in/out (server-side timestamp,
// active employment check, and duplicate-punch guard) and inserts it into STEMPELUNGEN.
func (s *Service) SubmitClockEvent(
	ctx context.Context,
	actor auth.Identity,
	emp domain.EmployeeKey,
	action domain.ClockAction,
	terminalID int,
) (domain.ClockEvent, error) {
	if !action.IsValid() {
		return domain.ClockEvent{}, domain.ValidationError{Field: "action", Reason: "unsupported clock action"}
	}
	if terminalID <= 0 {
		terminalID = defaultVirtualTerminal
	}
	now := s.now().UTC()
	today := dateOnly(now)

	employee, err := s.st.GetCurrentEmployee(ctx, nil, emp, today)
	if err != nil {
		return domain.ClockEvent{}, fmt.Errorf("load employee for clock event: %w", err)
	}
	if !employee.Active {
		return domain.ClockEvent{}, fmt.Errorf("%w: employee is inactive", domain.ErrForbidden)
	}
	if !employee.HireDate.IsZero() && today.Before(dateOnly(employee.HireDate)) {
		return domain.ClockEvent{}, fmt.Errorf("%w: clock date precedes hire date", domain.ErrForbidden)
	}
	if employee.TerminationDate != nil && employee.TerminationDate.Year() > clockInMinYear && today.After(dateOnly(*employee.TerminationDate)) {
		return domain.ClockEvent{}, fmt.Errorf("%w: employee is terminated", domain.ErrForbidden)
	}
	if err := s.checkDuplicatePunch(emp, action, now); err != nil {
		return domain.ClockEvent{}, err
	}

	ev := domain.ClockEvent{
		Employee:   emp,
		TerminalID: terminalID,
		Action:     action,
		Timestamp:  now,
	}
	if err := s.st.InsertClockEvent(ctx, nil, employee.BadgeNo, ev); err != nil {
		return domain.ClockEvent{}, fmt.Errorf("persist clock event: %w", err)
	}
	s.recordPunch(emp, action, now)
	if s.auditor != nil {
		s.auditor.Record(ctx, audit.Event{
			Actor:   actor.ActorLabel(),
			Role:    actor.Role.String(),
			Action:  "attendance.clock",
			Target:  fmt.Sprintf("%d/%d", emp.CompanyID, emp.EmployeeNo),
			Outcome: audit.OutcomeSuccess,
			Detail:  fmt.Sprintf("action=%s terminal=%d", action, terminalID),
		})
	}
	return ev, nil
}

// GetPresenceBoard returns live presence entries scoped to caller's RBAC role, masking
// medical/sickness booking keys (BSPK='K') for non-HR/Admin viewers.
func (s *Service) GetPresenceBoard(
	ctx context.Context,
	caller auth.Identity,
) ([]domain.PresenceEntry, error) {
	now := s.now().UTC()
	today := dateOnly(now)

	employees, err := s.resolvePresenceEmployees(ctx, caller, today)
	if err != nil {
		return nil, err
	}
	bkMap, err := s.loadBookingKeyMap(ctx)
	if err != nil {
		return nil, err
	}

	canSeeMedical := caller.Role.AtLeast(auth.RoleHR)
	out := make([]domain.PresenceEntry, 0, len(employees))
	for _, emp := range employees {
		entry := s.buildPresenceEntry(ctx, emp, today, now, bkMap, canSeeMedical)
		out = append(out, entry)
	}
	return out, nil
}

func (s *Service) resolvePresenceEmployees(
	ctx context.Context,
	caller auth.Identity,
	today time.Time,
) ([]domain.Employee, error) {
	if caller.Role.AtLeast(auth.RoleHR) {
		emps, err := s.st.ListEmployees(ctx, nil, store.EmployeeFilter{
			ActiveOnly: true,
			Page:       store.PageRequest{Limit: store.MaxPageLimit},
		}, today)
		if err != nil {
			return nil, fmt.Errorf("list all active employees for presence: %w", err)
		}
		return emps, nil
	}

	seen := make(map[domain.EmployeeKey]bool)
	keys := make([]domain.EmployeeKey, 0, 16)
	if caller.CompanyID > 0 && caller.EmployeeNo > 0 {
		selfKey := domain.EmployeeKey{CompanyID: caller.CompanyID, EmployeeNo: caller.EmployeeNo}
		seen[selfKey] = true
		keys = append(keys, selfKey)
	}
	if caller.Role.AtLeast(auth.RoleManager) && caller.WebUserID > 0 {
		managed, err := s.st.ListManagedEmployees(ctx, nil, caller.WebUserID, domain.ModuleAbsence)
		if err != nil {
			return nil, fmt.Errorf("list managed employees for presence: %w", err)
		}
		for _, k := range managed {
			if !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}

	emps := make([]domain.Employee, 0, len(keys))
	for _, k := range keys {
		emp, err := s.st.GetCurrentEmployee(ctx, nil, k, today)
		if err != nil || !emp.Active {
			continue
		}
		emps = append(emps, emp)
	}
	return emps, nil
}

func (s *Service) buildPresenceEntry(
	ctx context.Context,
	emp domain.Employee,
	today, now time.Time,
	bkMap map[string]domain.BookingKey,
	canSeeMedical bool,
) domain.PresenceEntry {
	displayName := strings.TrimSpace(emp.FirstName + " " + emp.LastName)
	entry := domain.PresenceEntry{
		Employee:    emp.Key,
		DisplayName: displayName,
		Department:  emp.Department,
		Status:      domain.PresenceClockedOut,
	}

	day, dayErr := s.st.GetBookingDay(ctx, nil, emp.Key, today)
	cal, _ := s.st.ListCalendarRange(ctx, nil, emp.Key, today, today)
	calCode := ""
	if len(cal) > 0 {
		calCode = cal[0].Code1
	}

	if dayErr == nil {
		entry.Status = classifyTodayStatus(day.Intervals, calCode, now)
		if openIn := findOpenIntervalIn(day.Intervals); openIn != "" {
			entry.SinceHHMM = openIn
		}
	} else {
		entry.Status = classifyTodayStatus(nil, calCode, now)
	}

	if entry.Status == domain.PresenceAbsent && calCode != "" {
		entry.StatusLabel = formatAbsenceLabel(calCode, bkMap, canSeeMedical)
		ret := s.resolveReturnDatesCached(ctx, emp.Key, today, bkMap)
		entry.AbsentUntil = ret.absentUntil
		entry.ExpectedReturn = ret.expectedReturn
		entry.LongAbsence = ret.longAbsence
	}
	return entry
}

func formatAbsenceLabel(code string, bkMap map[string]domain.BookingKey, canSeeMedical bool) string {
	bk, ok := bkMap[code]
	if ok && bk.IsMedicalPrivacy() && !canSeeMedical {
		return maskedAbsenceLabel
	}
	if ok && strings.TrimSpace(bk.Label) != "" {
		return bk.Label
	}
	return code
}

func (s *Service) resolveReturnDatesCached(
	ctx context.Context,
	emp domain.EmployeeKey,
	today time.Time,
	bkMap map[string]domain.BookingKey,
) returnDateInfo {
	now := s.now().UTC()
	s.retMu.Lock()
	if hit, ok := s.retInfo[emp]; ok && now.Before(hit.expiresAt) {
		s.retMu.Unlock()
		return hit
	}
	s.retMu.Unlock()

	sfKey := fmt.Sprintf("ret:%d:%d:%s", emp.CompanyID, emp.EmployeeNo, today.Format("20060102"))
	val, _, _ := s.sf.Do(sfKey, func() (any, error) {
		info := s.scanReturnDates(ctx, emp, today, bkMap)
		info.expiresAt = s.now().UTC().Add(presenceCacheTTL)
		s.retMu.Lock()
		if len(s.retInfo) >= presenceCacheMax {
			clear(s.retInfo)
		}
		s.retInfo[emp] = info
		s.retMu.Unlock()
		return info, nil
	})
	if res, ok := val.(returnDateInfo); ok {
		return res
	}
	return returnDateInfo{}
}

func (s *Service) scanReturnDates(
	ctx context.Context,
	emp domain.EmployeeKey,
	today time.Time,
	bkMap map[string]domain.BookingKey,
) returnDateInfo {
	end := today.AddDate(0, 0, returnScanMaxDays)
	entries, err := s.st.ListCalendarRange(ctx, nil, emp, today, end)
	if err != nil {
		return returnDateInfo{}
	}
	byDate := make(map[time.Time]string, len(entries))
	for _, e := range entries {
		byDate[dateOnly(e.Date)] = e.Code1
	}
	var lastAbsent *time.Time
	for d := today; !d.After(end); d = d.AddDate(0, 0, 1) {
		wd := d.Weekday()
		if wd == time.Saturday || wd == time.Sunday {
			continue
		}
		code := byDate[d]
		if code == "" {
			ret := d
			return returnDateInfo{absentUntil: lastAbsent, expectedReturn: &ret}
		}
		if bk, ok := bkMap[code]; ok && strings.EqualFold(bk.CalendarBucket, "F") {
			continue
		}
		cp := d
		lastAbsent = &cp
	}
	return returnDateInfo{absentUntil: lastAbsent, longAbsence: lastAbsent != nil}
}

func (s *Service) checkDuplicatePunch(emp domain.EmployeeKey, action domain.ClockAction, now time.Time) error {
	s.punchMu.Lock()
	defer s.punchMu.Unlock()
	if prev, ok := s.lastPunch[emp]; ok && prev.action == action && now.Sub(prev.at) < s.dupWindow {
		return fmt.Errorf("%w: duplicate %s punch within %s", domain.ErrConflict, action, s.dupWindow)
	}
	return nil
}

func (s *Service) recordPunch(emp domain.EmployeeKey, action domain.ClockAction, now time.Time) {
	s.punchMu.Lock()
	defer s.punchMu.Unlock()
	if len(s.lastPunch) >= maxLastPunchEntries {
		clear(s.lastPunch)
	}
	s.lastPunch[emp] = lastPunchRecord{action: action, at: now}
}

func (s *Service) loadFlextimeTotal(ctx context.Context, emp domain.EmployeeKey, year, month int) (domain.Minutes, error) {
	accts, err := s.st.ListTimeAccounts(ctx, nil, emp, year, month)
	if err != nil {
		return 0, fmt.Errorf("load flextime accounts: %w", err)
	}
	for _, a := range accts {
		if a.AccountID == flextimeAccountDE || a.AccountID == flextimeAccountUK {
			return a.MonthTotal, nil
		}
	}
	return 0, nil
}

func (s *Service) loadBookingKeyMap(ctx context.Context) (map[string]domain.BookingKey, error) {
	list, err := s.st.ListBookingKeysCached(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("load booking keys: %w", err)
	}
	m := make(map[string]domain.BookingKey, len(list))
	for _, bk := range list {
		m[bk.Code] = bk
	}
	return m, nil
}

func classifyTodayStatus(intervals []domain.BookingInterval, calCode string, now time.Time) domain.PresenceStatus {
	for _, iv := range intervals {
		if iv.Deleted {
			continue
		}
		if strings.TrimSpace(iv.CalcIn) != "" && strings.TrimSpace(iv.CalcOut) == "" {
			if iv.BookingCode == remoteCodeHAF || iv.BookingCode == remoteCodeMW {
				return domain.PresenceRemote
			}
			return domain.PresenceOnSite
		}
	}
	if calCode == remoteCodeHA {
		return domain.PresenceRemote
	}
	if calCode != "" {
		return domain.PresenceAbsent
	}
	if now.Weekday() == time.Saturday || now.Weekday() == time.Sunday {
		return domain.PresenceOffSchedule
	}
	return domain.PresenceClockedOut
}

func findOpenIntervalIn(intervals []domain.BookingInterval) string {
	for _, iv := range intervals {
		if !iv.Deleted && strings.TrimSpace(iv.CalcIn) != "" && strings.TrimSpace(iv.CalcOut) == "" {
			return strings.TrimSpace(iv.CalcIn)
		}
	}
	return ""
}

func computeLiveElapsed(intervals []domain.BookingInterval, now time.Time) domain.Minutes {
	openIn := findOpenIntervalIn(intervals)
	if openIn == "" {
		return 0
	}
	inMin, err := domain.ParseHHMM(openIn)
	if err != nil {
		return 0
	}
	nowMin := domain.Minutes(now.Hour()*domain.MinutesPerHour + now.Minute()) //nolint:gosec // G115: bounded 0..1439
	if nowMin < inMin {
		return 0
	}
	return nowMin - inMin
}

func dateOnly(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}
