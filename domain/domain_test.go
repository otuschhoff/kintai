package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/otuschhoff/kintai/domain"
)

func TestWorkflowTransitions(t *testing.T) {
	t.Parallel()

	allowed := [][2]domain.WorkflowLevel{
		{domain.LevelSubmitted, domain.LevelFirstApprover},
		{domain.LevelSubmitted, domain.LevelQueuedToBook},
		{domain.LevelFirstApprover, domain.WorkflowLevel(2)},
		{domain.LevelFirstApprover, domain.LevelQueuedToBook},
		{domain.LevelFirstApprover, domain.LevelRejected},
		{domain.LevelFirstApprover, domain.LevelWithdrawn},
		{domain.LevelFirstApprover, domain.LevelExpired},
		{domain.LevelQueuedToBook, domain.LevelBooked},
	}
	for _, pair := range allowed {
		if err := domain.ValidateTransition(pair[0], pair[1]); err != nil {
			t.Fatalf("expected transition %d -> %d to succeed, got %v", pair[0], pair[1], err)
		}
	}

	denied := [][2]domain.WorkflowLevel{
		{domain.LevelBooked, domain.LevelWithdrawn},
		{domain.LevelRejected, domain.LevelFirstApprover},
		{domain.LevelWithdrawn, domain.LevelQueuedToBook},
		{domain.LevelExpired, domain.LevelFirstApprover},
		{domain.LevelQueuedToBook, domain.LevelRejected},
		{domain.WorkflowLevel(2), domain.LevelFirstApprover},
	}
	for _, pair := range denied {
		if err := domain.ValidateTransition(pair[0], pair[1]); !errors.Is(err, domain.ErrInvalidStateTransition) {
			t.Fatalf("expected ErrInvalidStateTransition for %d -> %d, got %v", pair[0], pair[1], err)
		}
	}
}

func TestExpiryDateParsing(t *testing.T) {
	t.Parallel()

	empty, err := domain.ParseExpiryDDMM("")
	if err != nil || empty.Active {
		t.Fatalf("empty expiry got (%+v, %v)", empty, err)
	}
	mar31, err := domain.ParseExpiryDDMM("3103")
	if err != nil || !mar31.Active || mar31.Month != time.March || mar31.Day != 31 {
		t.Fatalf("3103 got (%+v, %v)", mar31, err)
	}
	if _, err := domain.ParseExpiryDDMM("3102"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for 3102, got %v", err)
	}
	if _, err := domain.ParseExpiryDDMM("313"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for 313, got %v", err)
	}
}

func TestVacationBalanceRemaining(t *testing.T) {
	t.Parallel()

	bal := domain.VacationBalance{
		Employee:          domain.EmployeeKey{CompanyID: 1, EmployeeNo: 42},
		Year:              2026,
		CarryOver:         500,  // 5.00
		Expired:           150,  // 1.50
		AnnualEntitlement: 3000, // 30.00
		Taken:             1250, // 12.50
		Planned:           400,  // 4.00
	}
	rem, err := bal.ComputeRemaining()
	if err != nil {
		t.Fatalf("ComputeRemaining err = %v", err)
	}
	if rem != 1700 { // 5.00 - 1.50 + 30.00 - 12.50 - 4.00 = 17.00
		t.Fatalf("ComputeRemaining = %s, want 17.00", rem)
	}
}

func TestEntityValidation(t *testing.T) {
	t.Parallel()

	hire := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)
	termBefore := time.Date(2026, time.April, 1, 0, 0, 0, 0, time.UTC)
	emp := domain.Employee{
		Key:             domain.EmployeeKey{CompanyID: 1, EmployeeNo: 100},
		ValidFrom:       hire,
		LastName:        "Example",
		HireDate:        hire,
		TerminationDate: &termBefore,
	}
	if err := emp.Validate(); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for termination before hire, got %v", err)
	}

	bulk := domain.BulkBookingSpec{
		Employees:   []domain.EmployeeKey{{CompanyID: 1, EmployeeNo: 100}},
		FromDate:    hire,
		ToDate:      hire,
		BookingCode: "KG",
		Mode:        domain.BulkReplaceCode,
	}
	if err := bulk.Validate(); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation when replace_code missing, got %v", err)
	}
	bulk.ReplaceCode = "UG"
	if err := bulk.Validate(); err != nil {
		t.Fatalf("valid BulkBookingSpec failed: %v", err)
	}
}
