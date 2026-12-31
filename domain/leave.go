package domain

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	// SpecialRuleJoinProRata is the URLAUBSGRUPPEN.UGAB code for mid-year join pro-rata rules.
	SpecialRuleJoinProRata = 97
	// SpecialRuleLeaveProRata is the URLAUBSGRUPPEN.UGAB code for mid-year leave pro-rata rules.
	SpecialRuleLeaveProRata = 98
	// SpecialRuleLastDayOfMonth is the UGTAGE sentinel meaning "last calendar day of the month".
	SpecialRuleLastDayOfMonth = 99
	// MaxStandardRuleThreshold is the upper bound (exclusive) for standard age/tenure rules.
	MaxStandardRuleThreshold = 92

	expiryDDMMLength = 4
	fieldExpiryDDMM  = "expiry_ddmm"
	minCalendarMonth = 1
	maxCalendarMonth = 12
	minCalendarDay   = 1
	maxCalendarDay   = 31
)

// ExpiryDate represents an optional annual carry-over expiry month/day parsed from ddMM (UBVERFALL).
type ExpiryDate struct {
	Month  time.Month `json:"month"`
	Day    int        `json:"day"`
	Active bool       `json:"active"`
}

// ParseExpiryDDMM parses a legacy 4-digit "ddMM" expiry string (e.g. "3103", "2802", "0101").
// An empty string returns an inactive ExpiryDate (carry-over does not expire).
func ParseExpiryDDMM(raw string) (ExpiryDate, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ExpiryDate{}, nil
	}
	if len(s) != expiryDDMMLength {
		return ExpiryDate{}, ValidationError{Field: fieldExpiryDDMM, Reason: fmt.Sprintf("expected 4-digit ddMM, got %q", raw)}
	}
	day, err := strconv.Atoi(s[:2])
	if err != nil || day < minCalendarDay || day > maxCalendarDay {
		return ExpiryDate{}, ValidationError{Field: fieldExpiryDDMM, Reason: fmt.Sprintf("invalid day in %q", raw)}
	}
	month, err := strconv.Atoi(s[2:])
	if err != nil || month < minCalendarMonth || month > maxCalendarMonth {
		return ExpiryDate{}, ValidationError{Field: fieldExpiryDDMM, Reason: fmt.Sprintf("invalid month in %q", raw)}
	}
	// Verify calendar validity using a non-leap year for Feb 29 rejection or accept valid dates.
	check := time.Date(2025, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	if check.Month() != time.Month(month) || check.Day() != day {
		return ExpiryDate{}, ValidationError{Field: fieldExpiryDDMM, Reason: fmt.Sprintf("non-existent calendar date %q", raw)}
	}
	return ExpiryDate{Month: time.Month(month), Day: day, Active: true}, nil
}

// OnYear resolves the expiry date in the given calendar year in loc.
func (e ExpiryDate) OnYear(year int, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.UTC
	}
	return time.Date(year, e.Month, e.Day, 0, 0, 0, 0, loc)
}

// VacationGroup defines a leave policy group (URLAUBSGRUPPENBEZ).
type VacationGroup struct {
	ID     int            `json:"id"`
	Name   string         `json:"name"`
	Expiry ExpiryDate     `json:"expiry"`
	Rules  []VacationRule `json:"rules,omitempty"`
}

// VacationRule defines one entitlement, tenure-bonus, or pro-rata rule (URLAUBSGRUPPEN).
type VacationRule struct {
	GroupID     int       `json:"group_id"`
	Threshold   int       `json:"threshold"`    // UGAB (<92: age/tenure; 97: join pro-rata; 98: leave pro-rata)
	IsTenure    bool      `json:"is_tenure"`    // UGDA != 0 (tenure rule or half-day rounding flag on 97/98)
	Days        CentiDays `json:"days"`         // UGTAGE (in CentiDays for standard rules)
	CutoffParam int       `json:"cutoff_param"` // integer UGTAGE parameter for rules 97/98 (e.g. 1, 3, 99)
	HardCutoff  bool      `json:"hard_cutoff"`  // UGHART != 0
}

// VacationAdjustment records an audited manual HR adjustment (URLAUBSKORREKTUR).
type VacationAdjustment struct {
	Employee  EmployeeKey `json:"employee"`
	Year      int         `json:"year"`
	Delta     CentiDays   `json:"delta"`
	Actor     string      `json:"actor"`
	Timestamp time.Time   `json:"timestamp"`
	Reason    string      `json:"reason"`
}

// Validate checks required fields on a manual vacation adjustment.
func (a VacationAdjustment) Validate() error {
	if err := a.Employee.Validate(); err != nil {
		return err
	}
	if a.Year <= 0 {
		return ValidationError{Field: "year", Reason: reasonPositive}
	}
	if a.Delta == 0 {
		return ValidationError{Field: "delta", Reason: "must be non-zero"}
	}
	if strings.TrimSpace(a.Reason) == "" {
		return ValidationError{Field: "reason", Reason: reasonRequired}
	}
	return nil
}

// VacationBalance summarizes an employee's annual leave account (URLAUB) in exact CentiDays.
type VacationBalance struct {
	Employee          EmployeeKey `json:"employee"`
	Year              int         `json:"year"`
	CarryOver         CentiDays   `json:"carry_over"`         // URRVJ
	BaseEntitlement   CentiDays   `json:"base_entitlement"`   // URVG
	Adjustments       CentiDays   `json:"adjustments"`        // URKO
	AnnualEntitlement CentiDays   `json:"annual_entitlement"` // URAN = BaseEntitlement + Adjustments
	Expired           CentiDays   `json:"expired"`            // URVERFR
	Taken             CentiDays   `json:"taken"`              // URGE (<= today)
	Planned           CentiDays   `json:"planned"`            // URGP (> today)
	Remaining         CentiDays   `json:"remaining"`          // URREST
	ModifiedBy        string      `json:"modified_by,omitempty"`
}

// ComputeRemaining returns CarryOver - Expired + AnnualEntitlement - Taken - Planned with overflow checks.
func (b VacationBalance) ComputeRemaining() (CentiDays, error) {
	v, err := b.CarryOver.Sub(b.Expired)
	if err != nil {
		return 0, err
	}
	v, err = v.Add(b.AnnualEntitlement)
	if err != nil {
		return 0, err
	}
	v, err = v.Sub(b.Taken)
	if err != nil {
		return 0, err
	}
	return v.Sub(b.Planned)
}

// IsNegative reports whether the employee's remaining leave balance is below zero.
func (b VacationBalance) IsNegative() bool {
	return b.Remaining < 0
}
