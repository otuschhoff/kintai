package hradmin_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/otuschhoff/kintai/audit"
	"github.com/otuschhoff/kintai/auth"
	"github.com/otuschhoff/kintai/config"
	"github.com/otuschhoff/kintai/db"
	"github.com/otuschhoff/kintai/domain"
	"github.com/otuschhoff/kintai/hradmin"
	"github.com/otuschhoff/kintai/leave"
	"github.com/otuschhoff/kintai/store"
)

const hrAdminSchema = `
CREATE TABLE PERSONAL (PEFINR INTEGER, PENR REAL, PEGUELTIG_AB TEXT, PEVNAME TEXT, PENAME TEXT, PEEMAIL TEXT, PEAKTIV INTEGER, PEEIN TEXT, PEAUS TEXT, PEGEB TEXT, PEABT TEXT, PEKST TEXT, PEGRP TEXT, PEAUSWEIS TEXT, PETERMINAL TEXT, PETARIF INTEGER, PEUG INTEGER, PEFEIER INTEGER);
CREATE TABLE WEBFREIGABENEU (WBFFINR INTEGER, WBFPENR INTEGER, WBFMODUL INTEGER, WBFEBENE INTEGER, WBFVORGESETZTER INTEGER, WBFVERTRETER INTEGER, WBFNURANTRAEGE INTEGER, WBFSOLLZEITPRUEFEN INTEGER);
CREATE TABLE AUSWEISWARTESCHLANGE (AWFINR INTEGER, AWPENR REAL);
CREATE TABLE BUCHUNGEN (BUFINR INTEGER, BUPENR REAL, BUTAG TEXT, BUTP1 INTEGER, BUSOLL TEXT, BUIST TEXT, BUPAUSE TEXT, BUSALDO TEXT, BUNV TEXT, BUFEHLER INTEGER);
CREATE TABLE BUZEITEN (BZFINR INTEGER, BZPENR REAL, BZTAG TEXT, BZLNR INTEGER, BZUK TEXT, BZUG TEXT, BZAK TEXT, BZAG TEXT, BZIST TEXT, BZPAUSE TEXT, BZNV TEXT, BZBS TEXT, BZFT INTEGER, BZLKZ INTEGER, BZBEM TEXT, BZAEND TEXT);
CREATE TABLE BUPAUSEN (BPFINR INTEGER, BPPENR REAL, BPTAG TEXT, BPLNR INTEGER, BPVON TEXT, BPBIS TEXT, BPZEIT TEXT, BPLKZ INTEGER, BPBEM TEXT, BPAEND TEXT);
CREATE TABLE PERSONENKALENDER (PKFINR INTEGER, PKPENR REAL, PKDATUM TEXT, PKBS1 TEXT, PKBS2 TEXT);
CREATE TABLE ZEITKONTENWERTE (ZWFINR INTEGER, ZWPENR REAL, ZWJAHR INTEGER, ZWMON INTEGER, ZWZKT INTEGER, ZWWV TEXT, ZWM TEXT, ZWMK TEXT);
CREATE TABLE BSCHLUESSEL (BSKN TEXT PRIMARY KEY, BSBEZ TEXT, BSEIN TEXT, BSART TEXT, BSPK TEXT, BSORUNDUNG INTEGER, BSOPAUSE INTEGER);
CREATE TABLE URLAUB (URFINR INTEGER, URPENR REAL, URJAHR INTEGER, URRVJ REAL, URVG REAL, URKO REAL, URAN REAL, URVERFR REAL, URGE REAL, URGP REAL, URREST REAL, URAEND TEXT);
CREATE TABLE URLAUBSGRUPPENBEZ (UBLNR INTEGER PRIMARY KEY, UBBEZGR TEXT, UBVERFALL TEXT);
CREATE TABLE URLAUBSGRUPPEN (UGLNR INTEGER, UGAB INTEGER, UGDA INTEGER, UGTAGE REAL, UGHART INTEGER);
CREATE TABLE URLAUBSKORREKTUR (FINR INTEGER, PENR INTEGER, Jahr INTEGER, Wert REAL, Benutzer TEXT, Datum TEXT, Bemerkung TEXT);
CREATE TABLE EINSTELLUNGEN (EIM TEXT, EIP TEXT, EIE TEXT);
CREATE TABLE TARIFBEARBEITUNGEN (TBFINR INTEGER, TBPENR REAL, TBTAG TEXT, TBKZ INTEGER);
CREATE TABLE SAMMELBUCHUNGEN (SmbId INTEGER PRIMARY KEY AUTOINCREMENT, SAUSER TEXT, SAFINR INTEGER, SAPENR REAL, SATAG TEXT, SALNR INTEGER, SAALTBS1 TEXT, SANEUBS1 TEXT, SATEXT TEXT);
CREATE TABLE AZGBEARBEITUNGEN (AZGFINR INTEGER, AZGPENR REAL, AZGTAG TEXT, AZGZEIT TEXT);
INSERT INTO BSCHLUESSEL VALUES ('UG','Vacation','G','U','U',0,1), ('KG','Sickness','G','K','K',0,1);
INSERT INTO URLAUBSGRUPPENBEZ VALUES (17, 'DE 30d', '3112');
INSERT INTO URLAUBSGRUPPEN VALUES (17, 1, 0, 30, 0), (17, 98, 1, 99, 0);
`

func newHRFixture(t *testing.T) (*store.Store, *hradmin.Service, *bytes.Buffer) {
	t.Helper()
	ctx := context.Background()
	h, err := db.OpenSQLite(ctx, config.SQLiteConfig{Path: ":memory:"})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, execErr := h.Writer().ExecContext(ctx, hrAdminSchema); execErr != nil {
		t.Fatalf("seed schema: %v", execErr)
	}
	st, err := store.New(h)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	now := time.Date(2026, time.July, 10, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return now }
	leaveSvc := leave.NewService(st, nowFn)
	var auditBuf bytes.Buffer
	svc := hradmin.NewService(st, leaveSvc, nil, audit.New(&auditBuf), nowFn)
	return st, svc, &auditBuf
}

func TestBulkBookingDryRunAndSickOverVacationRestoresLeave(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, svc, auditBuf := newHRFixture(t)

	empKey := domain.EmployeeKey{CompanyID: 1, EmployeeNo: 10}
	jan1 := time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC)
	if err := st.UpsertEmployeeSlice(ctx, nil, domain.Employee{
		Key: empKey, ValidFrom: jan1, LastName: "Employee", Active: true, HireDate: jan1, VacationGroupID: 17,
	}); err != nil {
		t.Fatalf("seed emp: %v", err)
	}
	d1 := time.Date(2026, time.July, 6, 0, 0, 0, 0, time.UTC) // Mon
	d2 := time.Date(2026, time.July, 7, 0, 0, 0, 0, time.UTC) // Tue
	if err := st.UpsertCalendarDay(ctx, nil, empKey, d1, "UG", ""); err != nil {
		t.Fatalf("seed UG d1: %v", err)
	}
	if err := st.UpsertCalendarDay(ctx, nil, empKey, d2, "UG", ""); err != nil {
		t.Fatalf("seed UG d2: %v", err)
	}

	// Non-HR caller -> ErrForbidden.
	mgr := auth.Identity{Principal: "mgr@corp.example.com", Role: auth.RoleManager}
	spec := domain.BulkBookingSpec{
		Employees: []domain.EmployeeKey{empKey}, FromDate: d1, ToDate: d2,
		BookingCode: "KG", Mode: domain.BulkReplaceCode, ReplaceCode: "UG", DryRun: true, Comment: "Sick note",
	}
	if _, err := svc.ApplyBulkBooking(ctx, mgr, spec); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for manager, got %v", err)
	}

	// Dry-run by HR returns 2 planned changes and writes ZERO rows to SAMMELBUCHUNGEN.
	hr := auth.Identity{Principal: "hr@corp.example.com", Role: auth.RoleHR}
	preview, err := svc.ApplyBulkBooking(ctx, hr, spec)
	if err != nil || !preview.DryRun || len(preview.Changes) != 2 {
		t.Fatalf("dry-run preview = (%+v, %v), want 2 changes", preview, err)
	}
	var smbCount int
	if scanErr := st.Handle().Reader().QueryRowContext(ctx, "SELECT COUNT(*) FROM SAMMELBUCHUNGEN").Scan(&smbCount); scanErr != nil || smbCount != 0 {
		t.Fatalf("dry-run wrote %d SAMMELBUCHUNGEN rows, want 0", smbCount)
	}

	// Commit replaces UG with KG and restores vacation balance to full 30.00!
	spec.DryRun = false
	committed, err := svc.ApplyBulkBooking(ctx, hr, spec)
	if err != nil || len(committed.Changes) != 2 {
		t.Fatalf("commit bulk booking = (%+v, %v)", committed, err)
	}
	bal, err := st.GetVacationBalance(ctx, nil, empKey, 2026)
	if err != nil || bal.Taken != 0 || bal.Remaining != 3000 {
		t.Fatalf("vacation after sick-over-vacation = (%+v, %v), want taken=0 remaining=30.00", bal, err)
	}
	if !strings.Contains(auditBuf.String(), "hr.bulk_booking") {
		t.Fatalf("expected audit log entry, got %q", auditBuf.String())
	}
}

func TestOffboardingCleanupAndEinzelkorrekturAndBadgeSync(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, svc, _ := newHRFixture(t)

	hr := auth.Identity{Principal: "hr@corp.example.com", Role: auth.RoleHR}
	empKey := domain.EmployeeKey{CompanyID: 1, EmployeeNo: 20}
	jan1 := time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC)

	// UpsertEmployee with syncBadge=true enqueues AUSWEISWARTESCHLANGE atomically.
	if err := svc.UpsertEmployee(ctx, hr, domain.Employee{
		Key: empKey, ValidFrom: jan1, LastName: "Leaver", Active: true, HireDate: jan1,
		BadgeNo: "9001", VacationGroupID: 17,
	}, true); err != nil {
		t.Fatalf("UpsertEmployee: %v", err)
	}
	var badgeQ int
	if err := st.Handle().Reader().QueryRowContext(ctx, "SELECT COUNT(*) FROM AUSWEISWARTESCHLANGE").Scan(&badgeQ); err != nil || badgeQ != 1 {
		t.Fatalf("AUSWEISWARTESCHLANGE count = (%d, %v), want 1", badgeQ, err)
	}

	// Einzelkorrektur saves day + enqueues TARIFBEARBEITUNGEN.
	jun30 := time.Date(2026, time.June, 30, 0, 0, 0, 0, time.UTC)
	jul05 := time.Date(2026, time.July, 5, 0, 0, 0, 0, time.UTC)
	if err := svc.CorrectDay(ctx, hr, domain.BookingDay{
		Employee: empKey, Date: jun30, Target: 480, Actual: 480,
		Intervals: []domain.BookingInterval{{SeqNo: 1, CalcIn: "08:00", CalcOut: "16:00", Actual: 480, BookingCode: "A"}},
	}); err != nil {
		t.Fatalf("CorrectDay jun30: %v", err)
	}
	if err := st.UpsertCalendarDay(ctx, nil, empKey, jun30, "UG", ""); err != nil {
		t.Fatalf("seed cal jun30: %v", err)
	}
	if err := st.UpsertCalendarDay(ctx, nil, empKey, jul05, "UG", ""); err != nil {
		t.Fatalf("seed cal jul05: %v", err)
	}

	// Offboard on June 30 with deletePostExit=true: deletes jul05 (> jun30), keeps jun30, pro-rates leave to 15.00!
	if err := svc.OffboardEmployee(ctx, hr, empKey, jun30, true); err != nil {
		t.Fatalf("OffboardEmployee: %v", err)
	}
	cal, err := st.ListCalendarRange(ctx, nil, empKey, jun30, jul05)
	if err != nil || len(cal) != 1 || !cal[0].Date.Equal(jun30) {
		t.Fatalf("post-exit calendar = (%+v, %v), want only jun30", cal, err)
	}
	bal, err := st.GetVacationBalance(ctx, nil, empKey, 2026)
	if err != nil || bal.BaseEntitlement != 1500 {
		t.Fatalf("pro-rata final leave base = (%s, %v), want 15.00", bal.BaseEntitlement, err)
	}

	// Manual time-account override (105 overtime payout).
	if ovErr := svc.ApplyManualAccountOverride(ctx, hr, domain.ManualAccountOverride{
		Employee: empKey, Year: 2026, Month: 6, AccountID: 105, Value: 600, Reason: "Final payout",
	}); ovErr != nil {
		t.Fatalf("ApplyManualAccountOverride: %v", ovErr)
	}
	accts, err := st.ListTimeAccounts(ctx, nil, empKey, 2026, 6)
	if err != nil || len(accts) != 1 || accts[0].MonthTotal != 600 {
		t.Fatalf("time accounts = (%+v, %v), want 600", accts, err)
	}

	// Audited vacation adjustment recalculates URLAUB atomically (15.00 - 1.00 taken + 2.50 adj = 16.50).
	updatedBal, err := svc.AddVacationAdjustment(ctx, hr, domain.VacationAdjustment{
		Employee: empKey, Year: 2026, Delta: 250, Reason: "Carry-over bonus",
	})
	if err != nil || updatedBal.Remaining != 1650 {
		t.Fatalf("AddVacationAdjustment = (%+v, %v), want remaining=16.50", updatedBal, err)
	}
}
