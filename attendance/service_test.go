package attendance_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/otuschhoff/kintai/attendance"
	"github.com/otuschhoff/kintai/audit"
	"github.com/otuschhoff/kintai/auth"
	"github.com/otuschhoff/kintai/config"
	"github.com/otuschhoff/kintai/db"
	"github.com/otuschhoff/kintai/domain"
	"github.com/otuschhoff/kintai/leave"
	"github.com/otuschhoff/kintai/store"
)

const attendanceSchema = `
CREATE TABLE PERSONAL (PEFINR INTEGER, PENR REAL, PEGUELTIG_AB TEXT, PEVNAME TEXT, PENAME TEXT, PEEMAIL TEXT, PEAKTIV INTEGER, PEEIN TEXT, PEAUS TEXT, PEGEB TEXT, PEABT TEXT, PEKST TEXT, PEGRP TEXT, PEAUSWEIS TEXT, PETERMINAL TEXT, PETARIF INTEGER, PEUG INTEGER, PEFEIER INTEGER);
CREATE TABLE WEBFREIGABENEU (WBFFINR INTEGER, WBFPENR INTEGER, WBFMODUL INTEGER, WBFEBENE INTEGER, WBFVORGESETZTER INTEGER, WBFVERTRETER INTEGER, WBFNURANTRAEGE INTEGER, WBFSOLLZEITPRUEFEN INTEGER);
CREATE TABLE STEMPELUNGEN (STFK INTEGER, STAUS TEXT, STFO TEXT, STZEIT TEXT, STTI INTEGER, STKZ TEXT);
CREATE TABLE BUCHUNGEN (BUFINR INTEGER, BUPENR REAL, BUTAG TEXT, BUTP1 INTEGER, BUSOLL TEXT, BUIST TEXT, BUPAUSE TEXT, BUSALDO TEXT, BUNV TEXT, BUFEHLER INTEGER);
CREATE TABLE BUZEITEN (BZFINR INTEGER, BZPENR REAL, BZTAG TEXT, BZLNR INTEGER, BZUK TEXT, BZUG TEXT, BZAK TEXT, BZAG TEXT, BZIST TEXT, BZPAUSE TEXT, BZNV TEXT, BZBS TEXT, BZFT INTEGER, BZLKZ INTEGER, BZBEM TEXT, BZAEND TEXT);
CREATE TABLE BUPAUSEN (BPFINR INTEGER, BPPENR REAL, BPTAG TEXT, BPLNR INTEGER, BPVON TEXT, BPBIS TEXT, BPZEIT TEXT, BPLKZ INTEGER, BPBEM TEXT, BPAEND TEXT);
CREATE TABLE PERSONENKALENDER (PKFINR INTEGER, PKPENR REAL, PKDATUM TEXT, PKBS1 TEXT, PKBS2 TEXT);
CREATE TABLE ZEITKONTENWERTE (ZWFINR INTEGER, ZWPENR REAL, ZWJAHR INTEGER, ZWMON INTEGER, ZWZKT INTEGER, ZWWV TEXT, ZWM TEXT, ZWMK TEXT);
CREATE TABLE BSCHLUESSEL (BSKN TEXT PRIMARY KEY, BSBEZ TEXT, BSEIN TEXT, BSART TEXT, BSPK TEXT, BSORUNDUNG INTEGER, BSOPAUSE INTEGER);
CREATE TABLE FEIERTAGE (FELNR INTEGER, FEDATUM TEXT, FEBEZ TEXT, FEHT INTEGER);
CREATE TABLE URLAUB (URFINR INTEGER, URPENR REAL, URJAHR INTEGER, URRVJ REAL, URVG REAL, URKO REAL, URAN REAL, URVERFR REAL, URGE REAL, URGP REAL, URREST REAL, URAEND TEXT);
CREATE TABLE URLAUBSGRUPPENBEZ (UBLNR INTEGER PRIMARY KEY, UBBEZGR TEXT, UBVERFALL TEXT);
CREATE TABLE URLAUBSGRUPPEN (UGLNR INTEGER, UGAB INTEGER, UGDA INTEGER, UGTAGE REAL, UGHART INTEGER);
CREATE TABLE URLAUBSKORREKTUR (FINR INTEGER, PENR INTEGER, Jahr INTEGER, Wert REAL, Benutzer TEXT, Datum TEXT, Bemerkung TEXT);
CREATE TABLE EINSTELLUNGEN (EIM TEXT, EIP TEXT, EIE TEXT);
INSERT INTO BSCHLUESSEL VALUES ('UG','Vacation','G','U','U',0,1), ('KG','Sickness','G','K','K',0,1), ('FG','Holiday','G','V','F',0,1);
INSERT INTO URLAUBSGRUPPENBEZ VALUES (17, 'DE 30d', '3112');
INSERT INTO URLAUBSGRUPPEN VALUES (17, 1, 0, 30, 0);
`

func newAttendanceFixture(t *testing.T, now time.Time) (*store.Store, *attendance.Service, *bytes.Buffer) {
	t.Helper()
	ctx := context.Background()
	h, err := db.OpenSQLite(ctx, config.SQLiteConfig{Path: ":memory:"})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, execErr := h.Writer().ExecContext(ctx, attendanceSchema); execErr != nil {
		t.Fatalf("seed schema: %v", execErr)
	}
	st, err := store.New(h)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	var auditBuf bytes.Buffer
	leaveSvc := leave.NewService(st, func() time.Time { return now })
	svc := attendance.NewService(st, leaveSvc, audit.New(&auditBuf), func() time.Time { return now })
	return st, svc, &auditBuf
}

func TestVirtualClockInValidationAndDuplicateGuard(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 10, 9, 30, 0, 0, time.UTC)
	st, svc, auditBuf := newAttendanceFixture(t, now)
	ctx := context.Background()

	activeKey := domain.EmployeeKey{CompanyID: 1, EmployeeNo: 10}
	inactiveKey := domain.EmployeeKey{CompanyID: 1, EmployeeNo: 11}
	jan1 := time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC)
	if err := st.UpsertEmployeeSlice(ctx, nil, domain.Employee{
		Key: activeKey, ValidFrom: jan1, FirstName: "Alice", LastName: "Active",
		Active: true, HireDate: jan1, BadgeNo: "5001", VacationGroupID: 17,
	}); err != nil {
		t.Fatalf("seed active emp: %v", err)
	}
	if err := st.UpsertEmployeeSlice(ctx, nil, domain.Employee{
		Key: inactiveKey, ValidFrom: jan1, FirstName: "Bob", LastName: "Inactive",
		Active: false, HireDate: jan1, BadgeNo: "5002",
	}); err != nil {
		t.Fatalf("seed inactive emp: %v", err)
	}

	actor := auth.Identity{Principal: "alice@corp.example.com", Role: auth.RoleEmployee}
	if _, err := svc.SubmitClockEvent(ctx, actor, activeKey, domain.ActionMobileWork, 2305); err != nil {
		t.Fatalf("first clock-in failed: %v", err)
	}
	if !strings.Contains(auditBuf.String(), "attendance.clock") {
		t.Fatalf("expected audit log entry, got %q", auditBuf.String())
	}

	// Duplicate punch within 2-minute window -> ErrConflict.
	if _, err := svc.SubmitClockEvent(ctx, actor, activeKey, domain.ActionMobileWork, 2305); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate punch, got %v", err)
	}

	// Inactive employee -> ErrForbidden.
	if _, err := svc.SubmitClockEvent(ctx, actor, inactiveKey, domain.ActionClockIn, 2305); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for inactive employee, got %v", err)
	}
}

func TestPresenceBoardMedicalPrivacyMaskingAndReturnDate(t *testing.T) {
	t.Parallel()

	// Wednesday June 10, 2026
	now := time.Date(2026, time.June, 10, 10, 15, 0, 0, time.UTC)
	st, svc, _ := newAttendanceFixture(t, now)
	ctx := context.Background()

	mgrKey := domain.EmployeeKey{CompanyID: 1, EmployeeNo: 1}
	sickKey := domain.EmployeeKey{CompanyID: 1, EmployeeNo: 2}
	jan1 := time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC)
	for _, emp := range []domain.Employee{
		{Key: mgrKey, ValidFrom: jan1, FirstName: "Mona", LastName: "Manager", Active: true, HireDate: jan1, Department: "ENG"},
		{Key: sickKey, ValidFrom: jan1, FirstName: "Sam", LastName: "Sick", Active: true, HireDate: jan1, Department: "ENG"},
	} {
		if err := st.UpsertEmployeeSlice(ctx, nil, emp); err != nil {
			t.Fatalf("seed emp: %v", err)
		}
	}
	if err := st.ReplaceApprovalRules(ctx, nil, sickKey, domain.ModuleAbsence, []domain.ApprovalRule{
		{Employee: sickKey, Module: domain.ModuleAbsence, Level: 1, ApproverID: 500},
	}); err != nil {
		t.Fatalf("seed approval rule: %v", err)
	}

	// Sick employee is absent Wed Jun 10 & Thu Jun 11 -> expected back Fri Jun 12.
	if err := st.UpsertCalendarDay(ctx, nil, sickKey, time.Date(2026, time.June, 10, 0, 0, 0, 0, time.UTC), "KG", ""); err != nil {
		t.Fatalf("seed KG jun10: %v", err)
	}
	if err := st.UpsertCalendarDay(ctx, nil, sickKey, time.Date(2026, time.June, 11, 0, 0, 0, 0, time.UTC), "KG", ""); err != nil {
		t.Fatalf("seed KG jun11: %v", err)
	}

	// Manager sees masked "Absent" label (not "Sickness" / "KG") and expected return Jun 12.
	mgrID := auth.Identity{Principal: "mona@corp.example.com", Role: auth.RoleManager, CompanyID: 1, EmployeeNo: 1, WebUserID: 500}
	mgrBoard, err := svc.GetPresenceBoard(ctx, mgrID)
	if err != nil || len(mgrBoard) != 2 {
		t.Fatalf("manager board = (%+v, %v), want 2 entries", mgrBoard, err)
	}
	var sickEntry domain.PresenceEntry
	for _, e := range mgrBoard {
		if e.Employee == sickKey {
			sickEntry = e
		}
	}
	if sickEntry.Status != domain.PresenceAbsent || sickEntry.StatusLabel != "Absent" {
		t.Fatalf("manager saw %+v, want masked Absent", sickEntry)
	}
	if sickEntry.ExpectedReturn == nil || sickEntry.ExpectedReturn.Day() != 12 {
		t.Fatalf("expected return Jun 12, got %v", sickEntry.ExpectedReturn)
	}

	// HR sees full "Sickness" label.
	hrID := auth.Identity{Principal: "hr@corp.example.com", Role: auth.RoleHR}
	hrBoard, err := svc.GetPresenceBoard(ctx, hrID)
	if err != nil {
		t.Fatalf("hr board: %v", err)
	}
	for _, e := range hrBoard {
		if e.Employee == sickKey && e.StatusLabel != "Sickness" {
			t.Fatalf("HR saw %q, want Sickness", e.StatusLabel)
		}
	}
}

func TestDashboardTimesheetAndAnnualCalendar(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 10, 10, 15, 0, 0, time.UTC)
	st, svc, _ := newAttendanceFixture(t, now)
	ctx := context.Background()

	empKey := domain.EmployeeKey{CompanyID: 1, EmployeeNo: 55}
	jan1 := time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC)
	if err := st.UpsertEmployeeSlice(ctx, nil, domain.Employee{
		Key: empKey, ValidFrom: jan1, FirstName: "Clara", LastName: "Clock",
		Active: true, HireDate: jan1, VacationGroupID: 17, HolidayGroupID: 1,
	}); err != nil {
		t.Fatalf("seed emp: %v", err)
	}

	const seedSQL = `
INSERT INTO BUCHUNGEN VALUES (1, 55, '2026-06-10', 1, '08:00', '00:00', '00:00', '-08:00', '00:00', 0);
INSERT INTO BUZEITEN VALUES (1, 55, '2026-06-10', 1, '08:00', '', '08:00', '', '00:00', '00:00', '00:00', 'MW', 0, 0, '', '');
INSERT INTO ZEITKONTENWERTE VALUES (1, 55, 2026, 6, 100, '05:00', '06:30', '06:30');
INSERT INTO FEIERTAGE VALUES (1, '2026-01-01', 'New Year', 0);
`
	if _, execErr := st.Handle().Writer().ExecContext(ctx, seedSQL); execErr != nil {
		t.Fatalf("seed attendance rows: %v", execErr)
	}

	dash, err := svc.GetDashboard(ctx, empKey)
	if err != nil {
		t.Fatalf("GetDashboard: %v", err)
	}
	if dash.Status != domain.PresenceRemote || dash.LiveElapsed != 135 || dash.FlextimeTotal != 390 || dash.Vacation.Remaining != 3000 {
		t.Fatalf("unexpected dashboard: status=%s elapsed=%d flex=%d vac=%s", dash.Status, dash.LiveElapsed, dash.FlextimeTotal, dash.Vacation.Remaining)
	}

	ts, err := svc.GetMonthlyTimesheet(ctx, empKey, 2026, 6)
	if err != nil || len(ts.Days) != 1 || ts.TotalTarget != 480 {
		t.Fatalf("GetMonthlyTimesheet = (%+v, %v)", ts, err)
	}

	cal, err := svc.GetAnnualCalendar(ctx, empKey, 2026)
	if err != nil || len(cal.Holidays) != 1 || cal.Holidays[0].Name != "New Year" {
		t.Fatalf("GetAnnualCalendar = (%+v, %v)", cal, err)
	}
}
