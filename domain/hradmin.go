package domain

import (
	"strings"
	"time"
)

// SyncFlag identifies well-known dbo.FLAGS rows shared with seki's sync_trigger worker.
type SyncFlag int

const (
	// FlagRegenerate requests a full terminal master-data regeneration and push (FLNR = 5555).
	FlagRegenerate SyncFlag = 5555
	// FlagSendStaged requests pushing staged terminal updates (FLNR = 5556).
	FlagSendStaged SyncFlag = 5556
)

// BulkBookingMode controls how HR bulk or direct absence entries handle pre-existing calendar codes.
type BulkBookingMode string

const (
	// BulkFillEmpty writes the booking code only on days without an existing calendar absence (nurleer).
	BulkFillEmpty BulkBookingMode = "fill_empty"
	// BulkReplaceCode replaces matching existing codes (e.g. replacing UG vacation with KG sickness).
	BulkReplaceCode BulkBookingMode = "replace_code"
)

// BulkBookingSpec defines an HR batch absence or direct sickness/restricted-absence operation.
type BulkBookingSpec struct {
	Employees      []EmployeeKey   `json:"employees"`
	FromDate       time.Time       `json:"from_date"`
	ToDate         time.Time       `json:"to_date"`
	BookingCode    string          `json:"booking_code"`
	Mode           BulkBookingMode `json:"mode"`
	ReplaceCode    string          `json:"replace_code,omitempty"`
	OnlyTargetDays bool            `json:"only_target_days"`
	SkipHolidays   bool            `json:"skip_holidays"`
	DryRun         bool            `json:"dry_run"`
	Comment        string          `json:"comment"`
}

// Validate checks bulk booking specification invariants before preview or commit.
func (s BulkBookingSpec) Validate() error {
	if len(s.Employees) == 0 {
		return ValidationError{Field: "employees", Reason: "at least one employee is required"}
	}
	for _, emp := range s.Employees {
		if err := emp.Validate(); err != nil {
			return err
		}
	}
	if s.FromDate.IsZero() || s.ToDate.IsZero() {
		return ValidationError{Field: "date_range", Reason: "from_date and to_date are required"}
	}
	if s.ToDate.Before(s.FromDate) {
		return ValidationError{Field: "to_date", Reason: "must not precede from_date"}
	}
	if strings.TrimSpace(s.BookingCode) == "" {
		return ValidationError{Field: "booking_code", Reason: reasonRequired}
	}
	if s.Mode != BulkFillEmpty && s.Mode != BulkReplaceCode {
		return ValidationError{Field: "mode", Reason: "must be fill_empty or replace_code"}
	}
	if s.Mode == BulkReplaceCode && strings.TrimSpace(s.ReplaceCode) == "" {
		return ValidationError{Field: "replace_code", Reason: "required when mode is replace_code"}
	}
	return nil
}

// ManualAccountOverride records an HR manual monthly input on ZEITKONTENWERTE
// (e.g. account 105 overtime payout, 102 manual flextime correction, 131/151 cap overrides).
type ManualAccountOverride struct {
	Employee  EmployeeKey `json:"employee"`
	Year      int         `json:"year"`
	Month     int         `json:"month"`
	AccountID int         `json:"account_id"`
	Value     Minutes     `json:"value_minutes"`
	Reason    string      `json:"reason"`
}

// Validate checks required fields on a manual time-account override.
func (o ManualAccountOverride) Validate() error {
	if err := o.Employee.Validate(); err != nil {
		return err
	}
	if o.Year <= 0 {
		return ValidationError{Field: "year", Reason: reasonPositive}
	}
	if o.Month < minCalendarMonth || o.Month > maxCalendarMonth {
		return ValidationError{Field: "month", Reason: "must be between 1 and 12"}
	}
	if o.AccountID <= 0 {
		return ValidationError{Field: "account_id", Reason: reasonPositive}
	}
	if strings.TrimSpace(o.Reason) == "" {
		return ValidationError{Field: "reason", Reason: reasonRequired}
	}
	return nil
}

// AZGAlert represents a Working-Hours Act compliance violation record (AZGBEARBEITUNGEN).
type AZGAlert struct {
	Employee    EmployeeKey `json:"employee"`
	DisplayName string      `json:"display_name,omitempty"`
	Day         time.Time   `json:"day"`
	RecordedAt  time.Time   `json:"recorded_at"`
	Worked      Minutes     `json:"worked_minutes,omitempty"`
	Threshold   Minutes     `json:"threshold_minutes,omitempty"`
}

// TimeAccountRow represents one monthly time-account row from ZEITKONTENWERTE.
type TimeAccountRow struct {
	Employee     EmployeeKey `json:"employee"`
	Year         int         `json:"year"`
	Month        int         `json:"month"`
	AccountID    int         `json:"account_id"`
	AccountLabel string      `json:"account_label,omitempty"`
	CarryOver    Minutes     `json:"carry_over_minutes"`
	MonthTotal   Minutes     `json:"month_total_minutes"`
	CappedTotal  Minutes     `json:"capped_total_minutes"`
}
