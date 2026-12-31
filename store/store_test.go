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

func TestReferenceCacheBookingDaysAndLookupRepositories(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := newTestStore(t)

	const seed = `
INSERT INTO BSCHLUESSEL VALUES ('UG','Vacation','G','U','U',0,1), ('MW','Mobile','F','I','ZH',0,0);
INSERT INTO FEHLGRUENDE VALUES ('B5','HAF'), ('B6','MW');
INSERT INTO TAGESPLAENE VALUES (1, '2025-01-01', 'Std 8h', '08:00', 1, 2, 0, 0);
INSERT INTO FEIERTAGE VALUES (1, '2026-05-01', 'Labour Day', 0);
INSERT INTO EINSTELLUNGEN VALUES ('Terminal', 'UrlaubBlock', 'True');
INSERT INTO WEBBENUTZER VALUES (10, 1, 101, 'alice@corp.example.com', 1, 44);
INSERT INTO URLAUBSGRUPPENBEZ VALUES (17, 'DE 30d', '3103');
INSERT INTO URLAUBSGRUPPEN VALUES (17, 1, 0, 30, 0), (17, 97, 1, 1, 0);
INSERT INTO AZGBEARBEITUNGEN VALUES (1, 101, '2026-06-10', '2026-06-10 19:30:00');
`
	if _, execErr := st.Handle().Writer().ExecContext(ctx, seed); execErr != nil {
		t.Fatalf("seed reference data: %v", execErr)
	}

	keys1, err := st.ListBookingKeysCached(ctx, nil)
	if err != nil || len(keys1) != 2 {
		t.Fatalf("ListBookingKeysCached = (%d, %v), want 2", len(keys1), err)
	}
	st.InvalidateReferenceCache()
	keys2, err := st.ListBookingKeysCached(ctx, nil)
	if err != nil || len(keys2) != 2 {
		t.Fatalf("ListBookingKeysCached after invalidate = (%d, %v)", len(keys2), err)
	}

	reasons, err := st.ListReasonCodeMap(ctx, nil)
	if err != nil || reasons["B6"] != "MW" {
		t.Fatalf("ListReasonCodeMap = (%+v, %v)", reasons, err)
	}
	dp, err := st.GetDayPlan(ctx, nil, 1, time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || dp.Target != 480 || !dp.HasTarget {
		t.Fatalf("GetDayPlan = (%+v, %v)", dp, err)
	}
	hols, err := st.ListHolidays(ctx, nil, 1, time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, time.December, 31, 0, 0, 0, 0, time.UTC))
	if err != nil || len(hols) != 1 || hols[0].Name != "Labour Day" {
		t.Fatalf("ListHolidays = (%+v, %v)", hols, err)
	}
	val, err := st.GetSetting(ctx, nil, "Terminal", "UrlaubBlock")
	if err != nil || val != "True" {
		t.Fatalf("GetSetting = (%q, %v)", val, err)
	}
	wu, err := st.GetWebUserByUsername(ctx, nil, "ALICE@corp.example.com")
	if err != nil || wu.ID != 10 || !wu.Active {
		t.Fatalf("GetWebUserByUsername = (%+v, %v)", wu, err)
	}
	vg, err := st.GetVacationGroup(ctx, nil, 17)
	if err != nil || !vg.Expiry.Active || len(vg.Rules) != 2 {
		t.Fatalf("GetVacationGroup = (%+v, %v)", vg, err)
	}
}

func TestBookingDaySaveAndErrorQueries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := newTestStore(t)

	if _, execErr := st.Handle().Writer().ExecContext(ctx,
		`INSERT INTO AZGBEARBEITUNGEN VALUES (1, 101, '2026-06-10', '2026-06-10 19:30:00')`,
	); execErr != nil {
		t.Fatalf("seed azg: %v", execErr)
	}

	empKey := domain.EmployeeKey{CompanyID: 1, EmployeeNo: 101}
	day := time.Date(2026, time.June, 10, 0, 0, 0, 0, time.UTC)
	if saveErr := st.SaveBookingDay(ctx, nil, domain.BookingDay{
		Employee: empKey, Date: day, DayPlanID: 1, Target: 480, Actual: 450, BreakTotal: 30, Balance: -30, ErrorCode: 2,
		Intervals: []domain.BookingInterval{{SeqNo: 1, CalcIn: "08:00", CalcOut: "16:00", Actual: 480, BookingCode: "A"}},
		Breaks:    []domain.Break{{SeqNo: 1, FromHHMM: "12:00", ToHHMM: "12:30", Duration: 30}},
	}, "hr / 2026-06-10"); saveErr != nil {
		t.Fatalf("SaveBookingDay: %v", saveErr)
	}
	gotDay, err := st.GetBookingDay(ctx, nil, empKey, day)
	if err != nil || len(gotDay.Intervals) != 1 || len(gotDay.Breaks) != 1 || gotDay.ErrorCode != 2 {
		t.Fatalf("GetBookingDay = (%+v, %v)", gotDay, err)
	}
	errDays, err := st.ListBookingErrorDays(ctx, nil, day.AddDate(0, 0, -1), day.AddDate(0, 0, 1), store.PageRequest{Limit: 10})
	if err != nil || len(errDays) != 1 {
		t.Fatalf("ListBookingErrorDays = (%d, %v)", len(errDays), err)
	}
	azg, err := st.ListAZGAlerts(ctx, nil, day.AddDate(0, 0, -1), day.AddDate(0, 0, 1), store.PageRequest{Limit: 10})
	if err != nil || len(azg) != 1 {
		t.Fatalf("ListAZGAlerts = (%d, %v)", len(azg), err)
	}
}
