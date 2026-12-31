package domain

import (
	"strings"
	"time"
)

// ApprovalModule identifies which workflow approval chain a rule in WEBFREIGABENEU governs.
type ApprovalModule int

const (
	// ModuleAbsence governs absence, vacation, business-trip, and flextime-off requests (ANTRAEGE).
	ModuleAbsence ApprovalModule = 0
	// ModuleBookingCorrection governs manual time and break correction requests (BUCHUNGSANTRAEGE).
	ModuleBookingCorrection ApprovalModule = 1
)

// EmployeeKey uniquely identifies an employee across companies (PEFINR, PENR).
type EmployeeKey struct {
	CompanyID  int `json:"company_id"`
	EmployeeNo int `json:"employee_no"`
}

// Validate checks that both company and employee identifiers are positive.
func (k EmployeeKey) Validate() error {
	if k.CompanyID <= 0 {
		return ValidationError{Field: "company_id", Reason: reasonPositive}
	}
	if k.EmployeeNo <= 0 {
		return ValidationError{Field: "employee_no", Reason: reasonPositive}
	}
	return nil
}

// Employee represents an effective-dated employee master record (PERSONAL).
type Employee struct {
	Key             EmployeeKey `json:"key"`
	ValidFrom       time.Time   `json:"valid_from"`
	FirstName       string      `json:"first_name"`
	LastName        string      `json:"last_name"`
	Email           string      `json:"email"`
	Active          bool        `json:"active"`
	HireDate        time.Time   `json:"hire_date"`
	TerminationDate *time.Time  `json:"termination_date,omitempty"`
	BirthDate       *time.Time  `json:"birth_date,omitempty"`
	Department      string      `json:"department"`
	CostCenter      string      `json:"cost_center"`
	Group           string      `json:"group"`
	BadgeNo         string      `json:"badge_no"`
	TerminalGroup   string      `json:"terminal_group"`
	TariffID        int         `json:"tariff_id"`
	VacationGroupID int         `json:"vacation_group_id"`
	HolidayGroupID  int         `json:"holiday_group_id"`
}

// Validate checks required employee master-data invariants.
func (e Employee) Validate() error {
	if err := e.Key.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(e.LastName) == "" {
		return ValidationError{Field: "last_name", Reason: reasonRequired}
	}
	if e.ValidFrom.IsZero() {
		return ValidationError{Field: "valid_from", Reason: reasonRequired}
	}
	if e.TerminationDate != nil && !e.HireDate.IsZero() && e.TerminationDate.Before(e.HireDate) {
		return ValidationError{Field: "termination_date", Reason: "must not precede hire_date"}
	}
	return nil
}

// WebUser binds an enterprise identity to a legacy WEBBENUTZER record.
type WebUser struct {
	ID       int         `json:"id"`
	Employee EmployeeKey `json:"employee"`
	Username string      `json:"username"`
	Active   bool        `json:"active"`
	RoleID   int         `json:"role_id"`
}

// ApprovalRule defines one level of a multi-level approval chain (WEBFREIGABENEU).
type ApprovalRule struct {
	Employee      EmployeeKey    `json:"employee"`
	Module        ApprovalModule `json:"module"`
	Level         int            `json:"level"`
	ApproverID    int            `json:"approver_id"`
	SubstituteID  int            `json:"substitute_id"`
	RequestsOnly  bool           `json:"requests_only"`
	CheckTargetHr bool           `json:"check_target_hr"`
}

// Validate checks that an approval rule has valid module, level, and primary approver.
func (r ApprovalRule) Validate() error {
	if err := r.Employee.Validate(); err != nil {
		return err
	}
	if r.Module != ModuleAbsence && r.Module != ModuleBookingCorrection {
		return ValidationError{Field: "module", Reason: "must be 0 (absence) or 1 (booking correction)"}
	}
	if r.Level < 0 {
		return ValidationError{Field: "level", Reason: "must be >= 0"}
	}
	if r.ApproverID <= 0 {
		return ValidationError{Field: "approver_id", Reason: reasonPositive}
	}
	return nil
}

// VisibilityScope defines which employees or org units a user may view (WEBBESCHRAENKUNGENSICHT).
type VisibilityScope struct {
	UserID       int            `json:"user_id"`
	CompanyID    int            `json:"company_id"`
	EmployeeNo   int            `json:"employee_no"`
	Module       ApprovalModule `json:"module"`
	OrgFilterID  int            `json:"org_filter_id"`
	ViewModeCode int            `json:"view_mode_code"`
}
