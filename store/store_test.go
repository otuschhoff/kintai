package store_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/otuschhoff/kintai/domain"
	"github.com/otuschhoff/kintai/store"
)

func TestEmployeeEffectiveSlicesApprovalRulesAndSyncHooks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := newTestStore(t)

	empKey := domain.EmployeeKey{CompanyID: 1, EmployeeNo: 101}
	jan1 := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	jul1 := time.Date(2026, time.July, 1, 0, 0, 0, 0, time.UTC)

	if err := st.UpsertEmployeeSlice(ctx, nil, domain.Employee{
		Key: empKey, ValidFrom: jan1, FirstName: "Alice", LastName: "Example",
		Email: "alice@corp.example.com", Active: true, HireDate: jan1,
		Department: "ENG", VacationGroupID: 17, TariffID: 1, BadgeNo: "10042",
	}); err != nil {
		t.Fatalf("upsert jan1 slice: %v", err)
	}
	if err := st.UpsertEmployeeSlice(ctx, nil, domain.Employee{
		Key: empKey, ValidFrom: jul1, FirstName: "Alice", LastName: "Example",
		Email: "alice@corp.example.com", Active: true, HireDate: jan1,
		Department: "R&D", VacationGroupID: 30, TariffID: 1, BadgeNo: "10042",
	}); err != nil {
		t.Fatalf("upsert jul1 slice: %v", err)
	}

	gotMar, err := st.GetCurrentEmployee(ctx, nil, empKey, time.Date(2026, time.March, 15, 0, 0, 0, 0, time.UTC))
	if err != nil || gotMar.Department != "ENG" || gotMar.VacationGroupID != 17 {
		t.Fatalf("March slice = (%+v, %v), want ENG / 17", gotMar, err)
	}
	gotDec, err := st.GetCurrentEmployee(ctx, nil, empKey, time.Date(2026, time.December, 15, 0, 0, 0, 0, time.UTC))
	if err != nil || gotDec.Department != "R&D" || gotDec.VacationGroupID != 30 {
		t.Fatalf("December slice = (%+v, %v), want R&D / 30", gotDec, err)
	}

	listed, err := st.ListEmployees(ctx, nil, store.EmployeeFilter{
		ActiveOnly: true,
		Search:     "alice",
		Page:       store.PageRequest{Limit: 10, SortBy: "employee_no", SortDir: "DESC"},
	}, time.Date(2026, time.December, 15, 0, 0, 0, 0, time.UTC))
	if err != nil || len(listed) != 1 || listed[0].Department != "R&D" {
		t.Fatalf("ListEmployees = (%+v, %v)", listed, err)
	}

	// Approval rules & managed employee scoping.
	if repErr := st.ReplaceApprovalRules(ctx, nil, empKey, domain.ModuleAbsence, []domain.ApprovalRule{
		{Employee: empKey, Module: domain.ModuleAbsence, Level: 1, ApproverID: 50, SubstituteID: 51},
	}); repErr != nil {
		t.Fatalf("ReplaceApprovalRules: %v", repErr)
	}
	managed, err := st.ListManagedEmployees(ctx, nil, 51, domain.ModuleAbsence)
	if err != nil || len(managed) != 1 || managed[0] != empKey {
		t.Fatalf("ListManagedEmployees(sub=51) = (%+v, %v)", managed, err)
	}

	// Badge sync queue & FLAGS 5555.
	if err := st.EnqueueBadgeSync(ctx, nil, empKey); err != nil {
		t.Fatalf("EnqueueBadgeSync: %v", err)
	}
	if err := st.SetSyncFlag(ctx, nil, domain.FlagRegenerate); err != nil {
		t.Fatalf("SetSyncFlag: %v", err)
	}
}

func TestRequestsOptimisticConcurrency(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := newTestStore(t)

	empKey := domain.EmployeeKey{CompanyID: 1, EmployeeNo: 202}
	day := time.Date(2026, time.August, 10, 0, 0, 0, 0, time.UTC)

	reqID, err := st.CreateAbsenceRequest(ctx, nil, domain.AbsenceRequest{
		Employee:     empKey,
		FromDate:     day,
		ToDate:       day.AddDate(0, 0, 2),
		BookingCode:  "UG",
		CurrentLevel: domain.LevelFirstApprover,
		TargetLevel:  domain.LevelBooked,
		Comment:      "Summer break",
	})
	if err != nil || reqID <= 0 {
		t.Fatalf("CreateAbsenceRequest = (%d, %v)", reqID, err)
	}

	// First manager approval succeeds (1 -> -1).
	if txErr := st.WithTx(ctx, func(txCtx context.Context, tx *sql.Tx) error {
		return st.TransitionAbsenceRequest(txCtx, tx, reqID, domain.LevelFirstApprover, domain.LevelQueuedToBook, 50, "Approved", day)
	}); txErr != nil {
		t.Fatalf("first TransitionAbsenceRequest: %v", txErr)
	}

	// Concurrent second approval with stale expected level (1 -> -1) must return ErrConflict.
	err = st.TransitionAbsenceRequest(ctx, nil, reqID, domain.LevelFirstApprover, domain.LevelQueuedToBook, 51, "Duplicate", day)
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict on stale transition, got %v", err)
	}

	got, err := st.GetAbsenceRequest(ctx, nil, reqID)
	if err != nil || got.CurrentLevel != domain.LevelQueuedToBook {
		t.Fatalf("GetAbsenceRequest = (%+v, %v), want level -1", got, err)
	}

	// Booking correction optimistic concurrency.
	corrID, err := st.CreateBookingCorrection(ctx, nil, domain.BookingCorrectionRequest{
		Employee:     empKey,
		Day:          day,
		CurrentLevel: domain.LevelFirstApprover,
		Intervals:    []domain.BookingIntervalEdit{{OrigSeqNo: 1, CalcIn: "08:00", CalcOut: "16:30", BookingCode: "A"}},
	})
	if err != nil || corrID <= 0 {
		t.Fatalf("CreateBookingCorrection = (%d, %v)", corrID, err)
	}
	if err := st.TransitionBookingCorrection(ctx, nil, corrID, domain.LevelFirstApprover, domain.LevelQueuedToBook, 50, "OK", day); err != nil {
		t.Fatalf("TransitionBookingCorrection: %v", err)
	}
	if err := st.TransitionBookingCorrection(ctx, nil, corrID, domain.LevelFirstApprover, domain.LevelRejected, 51, "Stale", day); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict on stale correction transition, got %v", err)
	}
}

func TestLeaveAttendanceAndHRAdminRepositories(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := newTestStore(t)

	empKey := domain.EmployeeKey{CompanyID: 1, EmployeeNo: 303}
	d1 := time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC)
	d2 := time.Date(2026, time.October, 2, 0, 0, 0, 0, time.UTC)

	// Vacation balance round-trip in exact CentiDays.
	bal := domain.VacationBalance{
		Employee: empKey, Year: 2026, CarryOver: 350, BaseEntitlement: 3000,
		Adjustments: -150, AnnualEntitlement: 2850, Taken: 1000, Planned: 500, Remaining: 1700,
		ModifiedBy: "hr@corp.example.com",
	}
	if err := st.UpsertVacationBalance(ctx, nil, bal); err != nil {
		t.Fatalf("UpsertVacationBalance: %v", err)
	}
	gotBal, err := st.GetVacationBalance(ctx, nil, empKey, 2026)
	if err != nil || gotBal.Remaining != 1700 || gotBal.Adjustments != -150 {
		t.Fatalf("GetVacationBalance = (%+v, %v)", gotBal, err)
	}

	// Vacation adjustment audit row.
	if adjErr := st.InsertVacationAdjustment(ctx, nil, domain.VacationAdjustment{
		Employee: empKey, Year: 2026, Delta: -150, Actor: "hr@corp.example.com", Timestamp: d1, Reason: "Part-time change",
	}); adjErr != nil {
		t.Fatalf("InsertVacationAdjustment: %v", adjErr)
	}
	adjs, err := st.ListVacationAdjustments(ctx, nil, empKey, 2026)
	if err != nil || len(adjs) != 1 || adjs[0].Delta != -150 {
		t.Fatalf("ListVacationAdjustments = (%+v, %v)", adjs, err)
	}

	// Calendar upsert + post-exit deletion (> d1 deletes d2 only).
	if calErr := st.UpsertCalendarDay(ctx, nil, empKey, d1, "UG", ""); calErr != nil {
		t.Fatalf("UpsertCalendarDay d1: %v", calErr)
	}
	if calErr := st.UpsertCalendarDay(ctx, nil, empKey, d2, "UG", ""); calErr != nil {
		t.Fatalf("UpsertCalendarDay d2: %v", calErr)
	}
	if delErr := st.DeletePostExitBookings(ctx, nil, empKey, d1); delErr != nil {
		t.Fatalf("DeletePostExitBookings: %v", delErr)
	}
	cal, err := st.ListCalendarRange(ctx, nil, empKey, d1, d2)
	if err != nil || len(cal) != 1 || !cal[0].Date.Equal(d1) {
		t.Fatalf("post-exit calendar = (%+v, %v), want only d1", cal, err)
	}

	// Manual time-account override + tariff recalc enqueue + digest queue.
	if ovErr := st.UpsertManualAccountOverride(ctx, nil, domain.ManualAccountOverride{
		Employee: empKey, Year: 2026, Month: 10, AccountID: 105, Value: 480, Reason: "Overtime payout",
	}); ovErr != nil {
		t.Fatalf("UpsertManualAccountOverride: %v", ovErr)
	}
	accts, err := st.ListTimeAccounts(ctx, nil, empKey, 2026, 10)
	if err != nil || len(accts) != 1 || accts[0].MonthTotal != 480 {
		t.Fatalf("ListTimeAccounts = (%+v, %v)", accts, err)
	}
	if err := st.EnqueueTariffRecalc(ctx, nil, empKey, d1); err != nil {
		t.Fatalf("EnqueueTariffRecalc: %v", err)
	}
	if err := st.EnqueueDigestNotification(ctx, nil, 99, true, []int{50, 51}); err != nil {
		t.Fatalf("EnqueueDigestNotification: %v", err)
	}
}
