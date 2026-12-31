// Package leave implements kintai's deterministic, fixed-point CentiDays vacation
// entitlement, tenure-bonus, mid-year pro-rata, carry-over expiry (with UrlaubBlock
// continuous-block protection), and taken/planned leave calculation engine.
package leave

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/otuschhoff/kintai/domain"
	"github.com/otuschhoff/kintai/store"
)

const (
	leaveMonthOffset   = 13
	lastMonthOfYear    = time.December
	lastDayOfYear      = 31
	firstMonthOfYear   = time.January
	firstDayOfYear     = 1
	calendarBucketHol  = "F"
	calendarBucketSick = "K"
)

// CalculationInput bundles all deterministic inputs required to compute an employee's
// annual vacation balance for a single calendar year with zero I/O or float64 math.
type CalculationInput struct {
	Employee                 domain.Employee
	Group                    domain.VacationGroup
	Year                     int
	Today                    time.Time
	PriorYearCarryOver       domain.CentiDays
	Adjustments              []domain.VacationAdjustment
	CalendarEntries          []store.CalendarEntry
	BookingKeys              map[string]domain.BookingKey
	UrlaubBlockEnabled       bool
	PriorYearEndedOnVacation bool
}

// CalculationResult pairs the computed [domain.VacationBalance] with advisory flags.
type CalculationResult struct {
	Balance                domain.VacationBalance `json:"balance"`
	NegativeBalanceWarning bool                   `json:"negative_balance_warning"`
}

// Calculate computes an employee's full annual vacation balance in exact [domain.CentiDays].
func Calculate(in CalculationInput) (CalculationResult, error) {
	if err := in.Employee.Key.Validate(); err != nil {
		return CalculationResult{}, fmt.Errorf("validate employee key: %w", err)
	}
	if in.Year <= 0 {
		return CalculationResult{}, domain.ValidationError{Field: "year", Reason: "must be > 0"}
	}

	today := dateOnlyUTC(in.Today)
	if today.IsZero() {
		today = dateOnlyUTC(time.Now().UTC())
	}

	annual, err := computeAnnualGroupEntitlement(in.Employee, in.Group.Rules, in.Year)
	if err != nil {
		return CalculationResult{}, err
	}
	months, roundHalf := computeProRataMonths(in.Employee, in.Group.Rules, in.Year)
	base, err := annual.ProRata(months)
	if err != nil {
		return CalculationResult{}, fmt.Errorf("pro-rata entitlement: %w", err)
	}
	if roundHalf {
		base = base.RoundHalfDay()
	}

	adjTotal, err := sumAdjustments(in.Adjustments, in.Year)
	if err != nil {
		return CalculationResult{}, err
	}
	annualEnt, err := base.Add(adjTotal)
	if err != nil {
		return CalculationResult{}, fmt.Errorf("sum base and adjustments: %w", err)
	}

	taken, planned, vacDays, holidaySet, err := classifyCalendar(in.CalendarEntries, in.BookingKeys, in.Year, today)
	if err != nil {
		return CalculationResult{}, err
	}

	expired := computeCarryOverExpiry(
		in.Group.Expiry,
		in.Year,
		today,
		in.PriorYearCarryOver,
		vacDays,
		holidaySet,
		in.UrlaubBlockEnabled,
		in.PriorYearEndedOnVacation,
	)

	bal := domain.VacationBalance{
		Employee:          in.Employee.Key,
		Year:              in.Year,
		CarryOver:         in.PriorYearCarryOver,
		BaseEntitlement:   base,
		Adjustments:       adjTotal,
		AnnualEntitlement: annualEnt,
		Expired:           expired,
		Taken:             taken,
		Planned:           planned,
	}
	rem, err := bal.ComputeRemaining()
	if err != nil {
		return CalculationResult{}, fmt.Errorf("compute remaining balance: %w", err)
	}
	bal.Remaining = rem

	return CalculationResult{
		Balance:                bal,
		NegativeBalanceWarning: bal.IsNegative(),
	}, nil
}

func computeAnnualGroupEntitlement(emp domain.Employee, rules []domain.VacationRule, year int) (domain.CentiDays, error) {
	refDate := time.Date(year, lastMonthOfYear, lastDayOfYear, 0, 0, 0, 0, time.UTC)
	if emp.TerminationDate != nil && emp.TerminationDate.Before(refDate) {
		refDate = dateOnlyUTC(*emp.TerminationDate)
	}
	hasBirthDate := emp.BirthDate != nil && !emp.BirthDate.IsZero()
	age := 0
	if hasBirthDate {
		age = completedYears(dateOnlyUTC(*emp.BirthDate), refDate)
	}
	tenure := 0
	if !emp.HireDate.IsZero() {
		tenure = completedYears(dateOnlyUTC(emp.HireDate), refDate)
	}

	var total domain.CentiDays
	for _, r := range rules {
		if r.Threshold >= domain.MaxStandardRuleThreshold {
			continue
		}
		if ruleApplies(r, emp.HireDate, age, hasBirthDate, tenure, year) {
			next, err := total.Add(r.Days)
			if err != nil {
				return 0, fmt.Errorf("accumulate entitlement rule %d: %w", r.Threshold, err)
			}
			total = next
		}
	}
	return total, nil
}

func ruleApplies(r domain.VacationRule, hireDate time.Time, age int, hasBirthDate bool, tenure, year int) bool {
	if r.IsTenure {
		effTenure := tenure
		if r.HardCutoff && effTenure > 0 && !hireDate.IsZero() {
			jan1 := time.Date(year, firstMonthOfYear, firstDayOfYear, 0, 0, 0, 0, time.UTC)
			effTenure = completedYears(dateOnlyUTC(hireDate), jan1)
		}
		return effTenure >= r.Threshold
	}
	// Base rules (UGAB <= 1) apply even when BirthDate is not populated in legacy master data.
	if !hasBirthDate && r.Threshold <= 1 {
		return true
	}
	effAge := age
	if r.HardCutoff && effAge > 0 {
		effAge--
	}
	return effAge >= r.Threshold
}

func computeProRataMonths(emp domain.Employee, rules []domain.VacationRule, year int) (int, bool) {
	months := domain.MonthsPerYear
	roundHalf := false

	months, joinRound := applyJoinProRata(months, emp.HireDate, rules, year)
	months, leaveRound := applyLeaveProRata(months, emp.TerminationDate, rules, year)
	roundHalf = joinRound || leaveRound

	if months < 0 {
		return 0, roundHalf
	}
	if months > domain.MonthsPerYear {
		return domain.MonthsPerYear, roundHalf
	}
	return months, roundHalf
}

func applyJoinProRata(months int, hireDate time.Time, rules []domain.VacationRule, year int) (int, bool) {
	joinRule, ok := findSpecialRule(rules, domain.SpecialRuleJoinProRata)
	hire := dateOnlyUTC(hireDate)
	if !ok || hire.IsZero() || hire.Year() != year {
		return months, false
	}
	months -= int(hire.Month())
	if joinRule.CutoffParam > 0 && hire.Day() <= joinRule.CutoffParam {
		months++
	}
	return months, joinRule.IsTenure
}

func applyLeaveProRata(months int, termDate *time.Time, rules []domain.VacationRule, year int) (int, bool) {
	leaveRule, ok := findSpecialRule(rules, domain.SpecialRuleLeaveProRata)
	if !ok || termDate == nil {
		return months, false
	}
	term := dateOnlyUTC(*termDate)
	if term.IsZero() || term.Year() != year {
		return months, false
	}
	months = months - leaveMonthOffset + int(term.Month())
	if leaveRule.CutoffParam > 0 && matchesLeaveCutoff(term, leaveRule.CutoffParam) {
		months++
	}
	return months, leaveRule.IsTenure
}

func findSpecialRule(rules []domain.VacationRule, threshold int) (domain.VacationRule, bool) {
	for _, r := range rules {
		if r.Threshold == threshold {
			return r, true
		}
	}
	return domain.VacationRule{}, false
}

func matchesLeaveCutoff(term time.Time, cutoff int) bool {
	if cutoff == domain.SpecialRuleLastDayOfMonth {
		return isLastDayOfMonth(term)
	}
	return term.Day() >= cutoff
}

func isLastDayOfMonth(d time.Time) bool {
	return d.AddDate(0, 0, 1).Month() != d.Month()
}

func sumAdjustments(adjs []domain.VacationAdjustment, year int) (domain.CentiDays, error) {
	var total domain.CentiDays
	for _, a := range adjs {
		if a.Year != year {
			continue
		}
		next, err := total.Add(a.Delta)
		if err != nil {
			return 0, fmt.Errorf("sum vacation adjustments: %w", err)
		}
		total = next
	}
	return total, nil
}

type vacationDay struct {
	date   time.Time
	amount domain.CentiDays
}

func classifyCalendar(
	entries []store.CalendarEntry,
	keys map[string]domain.BookingKey,
	year int,
	today time.Time,
) (domain.CentiDays, domain.CentiDays, []vacationDay, map[time.Time]bool, error) {
	var taken, planned domain.CentiDays
	vacDays := make([]vacationDay, 0, len(entries))
	holidaySet := make(map[time.Time]bool)

	for _, e := range entries {
		d := dateOnlyUTC(e.Date)
		if d.IsZero() || d.Year() != year {
			continue
		}
		dayVac, isHol, err := classifyDayCodes(e.Code1, e.Code2, keys)
		if err != nil {
			return 0, 0, nil, nil, err
		}
		if isHol {
			holidaySet[d] = true
		}
		if dayVac == 0 {
			continue
		}
		vacDays = append(vacDays, vacationDay{date: d, amount: dayVac})
		if !d.After(today) {
			taken, err = taken.Add(dayVac)
		} else {
			planned, err = planned.Add(dayVac)
		}
		if err != nil {
			return 0, 0, nil, nil, fmt.Errorf("accumulate vacation days: %w", err)
		}
	}

	slices.SortFunc(vacDays, func(a, b vacationDay) int {
		return a.date.Compare(b.date)
	})
	return taken, planned, vacDays, holidaySet, nil
}

func classifyDayCodes(code1, code2 string, keys map[string]domain.BookingKey) (domain.CentiDays, bool, error) {
	var dayVac domain.CentiDays
	isHol := false
	for _, code := range []string{code1, code2} {
		bk, ok := keys[strings.TrimSpace(code)]
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(bk.CalendarBucket), calendarBucketHol) {
			isHol = true
		}
		if !bk.IsVacation() {
			continue
		}
		amt := domain.FullDay
		if bk.IsHalfDay() {
			amt = domain.HalfDay
		}
		next, err := dayVac.Add(amt)
		if err != nil {
			return 0, false, fmt.Errorf("accumulate day vacation: %w", err)
		}
		dayVac = next
	}
	return dayVac, isHol, nil
}

func computeCarryOverExpiry(
	expiry domain.ExpiryDate,
	year int,
	today time.Time,
	carryOver domain.CentiDays,
	vacDays []vacationDay,
	holidaySet map[time.Time]bool,
	urlaubBlock bool,
	priorYearEndedOnVac bool,
) domain.CentiDays {
	if !expiry.Active || carryOver <= 0 {
		return 0
	}
	cutoff := expiry.OnYear(year, time.UTC)
	if !today.After(cutoff) {
		return 0
	}

	remainingCarry := carryOver
	inContinuousBlock := false
	var prevVacDate time.Time

	isJan1Expiry := expiry.Month == firstMonthOfYear && expiry.Day == firstDayOfYear
	firstWorkday := firstWorkdayOfYear(year, holidaySet)

	for _, vd := range vacDays {
		if remainingCarry <= 0 {
			return 0
		}
		if !vd.date.After(cutoff) {
			remainingCarry -= vd.amount
			prevVacDate = vd.date
			inContinuousBlock = true
			continue
		}
		if !urlaubBlock {
			break
		}
		if isJan1Expiry && !inContinuousBlock && priorYearEndedOnVac && vd.date.Equal(firstWorkday) {
			inContinuousBlock = true
			prevVacDate = vd.date
			remainingCarry -= vd.amount
			continue
		}
		if inContinuousBlock && isNextWorkday(prevVacDate, vd.date, holidaySet) {
			remainingCarry -= vd.amount
			prevVacDate = vd.date
			continue
		}
		break
	}

	if remainingCarry <= 0 {
		return 0
	}
	return remainingCarry
}

func firstWorkdayOfYear(year int, holidaySet map[time.Time]bool) time.Time {
	d := time.Date(year, firstMonthOfYear, firstDayOfYear, 0, 0, 0, 0, time.UTC)
	for isNonWorkday(d, holidaySet) {
		d = d.AddDate(0, 0, 1)
	}
	return d
}

func isNextWorkday(prev, cur time.Time, holidaySet map[time.Time]bool) bool {
	if !cur.After(prev) {
		return false
	}
	d := prev.AddDate(0, 0, 1)
	for d.Before(cur) {
		if !isNonWorkday(d, holidaySet) {
			return false
		}
		d = d.AddDate(0, 0, 1)
	}
	return true
}

func isNonWorkday(d time.Time, holidaySet map[time.Time]bool) bool {
	wd := d.Weekday()
	return wd == time.Saturday || wd == time.Sunday || holidaySet[d]
}

func completedYears(start, end time.Time) int {
	if end.Before(start) {
		return 0
	}
	years := end.Year() - start.Year()
	if end.Month() < start.Month() || (end.Month() == start.Month() && end.Day() < start.Day()) {
		years--
	}
	if years < 0 {
		return 0
	}
	return years
}

func dateOnlyUTC(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}
