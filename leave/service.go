package leave

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/otuschhoff/kintai/domain"
	"github.com/otuschhoff/kintai/store"
)

const (
	settingSectionTerminal = "Terminal"
	settingKeyUrlaubBlock  = "UrlaubBlock"
	priorYearLookbackDays  = 14
)

// Service orchestrates database-backed vacation recalculations and pre-request leave projections.
type Service struct {
	st  *store.Store
	now func() time.Time
}

// NewService constructs a leave [Service] backed by st.
func NewService(st *store.Store, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{st: st, now: now}
}

// Recalculate loads all inputs for (emp, year) from st, computes the balance in exact CentiDays,
// and optionally persists the updated URLAUB row when persist is true.
func (s *Service) Recalculate(
	ctx context.Context,
	tx store.Executor,
	emp domain.EmployeeKey,
	year int,
	actor string,
	persist bool,
) (CalculationResult, error) {
	if s == nil || s.st == nil {
		return CalculationResult{}, domain.ErrValidation
	}
	today := dateOnlyUTC(s.now().UTC())
	asOf := time.Date(year, lastMonthOfYear, lastDayOfYear, 0, 0, 0, 0, time.UTC)

	employee, err := s.st.GetCurrentEmployee(ctx, tx, emp, asOf)
	if err != nil {
		return CalculationResult{}, fmt.Errorf("load employee for leave calc: %w", err)
	}
	var grp domain.VacationGroup
	if employee.VacationGroupID > 0 {
		grp, err = s.st.GetVacationGroup(ctx, tx, employee.VacationGroupID)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return CalculationResult{}, fmt.Errorf("load vacation group %d: %w", employee.VacationGroupID, err)
		}
	}

	var carryOver domain.CentiDays
	if prevBal, pErr := s.st.GetVacationBalance(ctx, tx, emp, year-1); pErr == nil {
		carryOver = prevBal.Remaining
	} else if !errors.Is(pErr, domain.ErrNotFound) {
		return CalculationResult{}, fmt.Errorf("load prior-year balance: %w", pErr)
	}

	adjs, err := s.st.ListVacationAdjustments(ctx, tx, emp, year)
	if err != nil {
		return CalculationResult{}, fmt.Errorf("load vacation adjustments: %w", err)
	}

	yearStart := time.Date(year, firstMonthOfYear, firstDayOfYear, 0, 0, 0, 0, time.UTC)
	cal, err := s.st.ListCalendarRange(ctx, tx, emp, yearStart, asOf)
	if err != nil {
		return CalculationResult{}, fmt.Errorf("load calendar entries: %w", err)
	}

	bkList, err := s.st.ListBookingKeysCached(ctx, tx)
	if err != nil {
		return CalculationResult{}, fmt.Errorf("load booking keys: %w", err)
	}
	bkMap := make(map[string]domain.BookingKey, len(bkList))
	for _, bk := range bkList {
		bkMap[bk.Code] = bk
	}

	urlaubBlock := s.readUrlaubBlockSetting(ctx, tx)
	priorEndedOnVac := s.checkPriorYearEndedOnVacation(ctx, tx, emp, year, bkMap)

	res, err := Calculate(CalculationInput{
		Employee:                 employee,
		Group:                    grp,
		Year:                     year,
		Today:                    today,
		PriorYearCarryOver:       carryOver,
		Adjustments:              adjs,
		CalendarEntries:          cal,
		BookingKeys:              bkMap,
		UrlaubBlockEnabled:       urlaubBlock,
		PriorYearEndedOnVacation: priorEndedOnVac,
	})
	if err != nil {
		return CalculationResult{}, err
	}

	if persist {
		res.Balance.ModifiedBy = strings.TrimSpace(actor)
		if err := s.st.UpsertVacationBalance(ctx, tx, res.Balance); err != nil {
			return CalculationResult{}, fmt.Errorf("persist vacation balance: %w", err)
		}
	}
	return res, nil
}

// ProjectAfterRequest computes the projected remaining balance if additionalDays were approved,
// returning the projected remaining CentiDays and whether it would go negative.
func (s *Service) ProjectAfterRequest(
	ctx context.Context,
	tx store.Executor,
	emp domain.EmployeeKey,
	year int,
	additionalDays domain.CentiDays,
) (domain.CentiDays, bool, error) {
	res, err := s.Recalculate(ctx, tx, emp, year, "", false)
	if err != nil {
		return 0, false, err
	}
	projected, err := res.Balance.Remaining.Sub(additionalDays)
	if err != nil {
		return 0, false, fmt.Errorf("project remaining leave: %w", err)
	}
	return projected, projected < 0, nil
}

func (s *Service) readUrlaubBlockSetting(ctx context.Context, tx store.Executor) bool {
	val, err := s.st.GetSetting(ctx, tx, settingSectionTerminal, settingKeyUrlaubBlock)
	if err != nil {
		return false
	}
	return strings.EqualFold(val, "true") || val == "1"
}

func (s *Service) checkPriorYearEndedOnVacation(
	ctx context.Context,
	tx store.Executor,
	emp domain.EmployeeKey,
	year int,
	bkMap map[string]domain.BookingKey,
) bool {
	endPrev := time.Date(year-1, lastMonthOfYear, lastDayOfYear, 0, 0, 0, 0, time.UTC)
	startPrev := endPrev.AddDate(0, 0, -priorYearLookbackDays)
	entries, err := s.st.ListCalendarRange(ctx, tx, emp, startPrev, endPrev)
	if err != nil {
		return false
	}
	byDate := make(map[time.Time]store.CalendarEntry, len(entries))
	hols := make(map[time.Time]bool)
	for _, e := range entries {
		d := dateOnlyUTC(e.Date)
		byDate[d] = e
		for _, c := range []string{e.Code1, e.Code2} {
			if bk, ok := bkMap[c]; ok && strings.EqualFold(strings.TrimSpace(bk.CalendarBucket), calendarBucketHol) {
				hols[d] = true
			}
		}
	}
	for d := endPrev; !d.Before(startPrev); d = d.AddDate(0, 0, -1) {
		if isNonWorkday(d, hols) {
			continue
		}
		entry, ok := byDate[d]
		if !ok {
			return false
		}
		for _, c := range []string{entry.Code1, entry.Code2} {
			if bk, found := bkMap[c]; found && bk.IsVacation() {
				return true
			}
		}
		return false
	}
	return false
}
