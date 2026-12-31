package approval_test

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/otuschhoff/kintai/approval"
	"github.com/otuschhoff/kintai/audit"
	"github.com/otuschhoff/kintai/auth"
	"github.com/otuschhoff/kintai/config"
	"github.com/otuschhoff/kintai/db"
	"github.com/otuschhoff/kintai/domain"
	"github.com/otuschhoff/kintai/leave"
	"github.com/otuschhoff/kintai/notify"
	"github.com/otuschhoff/kintai/store"
)

const approvalSchema = `
CREATE TABLE PERSONAL (PEFINR INTEGER, PENR REAL, PEGUELTIG_AB TEXT, PEVNAME TEXT, PENAME TEXT, PEEMAIL TEXT, PEAKTIV INTEGER, PEEIN TEXT, PEAUS TEXT, PEGEB TEXT, PEABT TEXT, PEKST TEXT, PEGRP TEXT, PEAUSWEIS TEXT, PETERMINAL TEXT, PETARIF INTEGER, PEUG INTEGER, PEFEIER INTEGER);
CREATE TABLE WEBFREIGABENEU (WBFFINR INTEGER, WBFPENR INTEGER, WBFMODUL INTEGER, WBFEBENE INTEGER, WBFVORGESETZTER INTEGER, WBFVERTRETER INTEGER, WBFNURANTRAEGE INTEGER, WBFSOLLZEITPRUEFEN INTEGER);
CREATE TABLE PERSONENKALENDER (PKFINR INTEGER, PKPENR REAL, PKDATUM TEXT, PKBS1 TEXT, PKBS2 TEXT);
CREATE TABLE BSCHLUESSEL (BSKN TEXT PRIMARY KEY, BSBEZ TEXT, BSEIN TEXT, BSART TEXT, BSPK TEXT, BSORUNDUNG INTEGER, BSOPAUSE INTEGER);
CREATE TABLE FEIERTAGE (FELNR INTEGER, FEDATUM TEXT, FEBEZ TEXT, FEHT INTEGER);
CREATE TABLE URLAUB (URFINR INTEGER, URPENR REAL, URJAHR INTEGER, URRVJ REAL, URVG REAL, URKO REAL, URAN REAL, URVERFR REAL, URGE REAL, URGP REAL, URREST REAL, URAEND TEXT);
CREATE TABLE URLAUBSGRUPPENBEZ (UBLNR INTEGER PRIMARY KEY, UBBEZGR TEXT, UBVERFALL TEXT);
CREATE TABLE URLAUBSGRUPPEN (UGLNR INTEGER, UGAB INTEGER, UGDA INTEGER, UGTAGE REAL, UGHART INTEGER);
CREATE TABLE URLAUBSKORREKTUR (FINR INTEGER, PENR INTEGER, Jahr INTEGER, Wert REAL, Benutzer TEXT, Datum TEXT, Bemerkung TEXT);
CREATE TABLE EINSTELLUNGEN (EIM TEXT, EIP TEXT, EIE TEXT);
CREATE TABLE ANTRAEGE (ANID INTEGER PRIMARY KEY AUTOINCREMENT, ANFINR INTEGER, ANPENR REAL, ANDATUMVON TEXT, ANDATUMBIS TEXT, ANBUCHUNGSSCHLUESSEL TEXT, ANAKTUELLEEBENE INTEGER, ANZIELEBENE INTEGER, ANSTORNID INTEGER, ANKOMMENTAR TEXT, ANSOLLZEIT INTEGER, ANFEIERTAG INTEGER, ANSAMSTAG INTEGER, ANSONNTAG INTEGER);
CREATE TABLE ANTRAGBEARBEITUNGHISTORY (ABHANTRAGSID INTEGER, ABHBEARBEITER INTEGER, ABHEBENE INTEGER, ABHDATUM TEXT, ABHKOMMENTAR TEXT);
CREATE TABLE BUCHUNGSANTRAEGE (BAID INTEGER PRIMARY KEY AUTOINCREMENT, BAFINR INTEGER, BAPENR REAL, BATAG TEXT, BAAKTUELLEEBENE INTEGER, BAKOMMENTAR TEXT);
CREATE TABLE BUCHUNGSANTRAEGETAG (BATBAID INTEGER, BATORIGLNR INTEGER, BATLKZ INTEGER, BATFT INTEGER, BATAK TEXT, BATAG TEXT, BATBS TEXT, BATBEM TEXT);
CREATE TABLE BUCHUNGSANTRAEGEPAUSE (BAPBAID INTEGER, BAPORIGLNR INTEGER, BAPLKZ INTEGER, BAPVON TEXT, BAPBIS TEXT, BAPBEM TEXT);
CREATE TABLE BUCHUNGSANTRAEGEHISTORY (BAHBAID INTEGER, BAHBEARBEITER INTEGER, BAHEBENE INTEGER, BAHDATUM TEXT, BAHKOMMENTAR TEXT);
CREATE TABLE SAMMELEMAIL (SEID INTEGER PRIMARY KEY AUTOINCREMENT, SEANTRAGSID INTEGER, SEISTABWESENHEIT INTEGER);
CREATE TABLE SAMMELEMAILEMPFAENGER (SEESEID INTEGER, SEEWBID INTEGER);
INSERT INTO BSCHLUESSEL VALUES ('UG','Vacation','G','U','U',0,1), ('UH','Half Vac','H','U','U',0,1), ('FG','Holiday','G','V','F',0,1);
INSERT INTO URLAUBSGRUPPENBEZ VALUES (17, 'DE 30d', '3112');
INSERT INTO URLAUBSGRUPPEN VALUES (17, 1, 0, 30, 0);
INSERT INTO FEIERTAGE VALUES (1, '2026-05-01', 'Labour Day', 0);
`

func newApprovalFixture(t *testing.T) (*store.Store, *approval.Service) {
	t.Helper()
	ctx := context.Background()
	h, err := db.OpenSQLite(ctx, config.SQLiteConfig{Path: ":memory:"})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, execErr := h.Writer().ExecContext(ctx, approvalSchema); execErr != nil {
		t.Fatalf("seed schema: %v", execErr)
	}
	st, err := store.New(h)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	now := time.Date(2026, time.April, 20, 9, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return now }
	leaveSvc := leave.NewService(st, nowFn)
	notifier, err := notify.New(config.NotifyModeQueueDB, "", st, nil)
	if err != nil {
		t.Fatalf("notify.New: %v", err)
	}
	var auditBuf bytes.Buffer
	svc := approval.NewService(st, leaveSvc, notifier, audit.New(&auditBuf), nowFn)
	return st, svc
}

func TestMultiLevelAbsenceApprovalSubstituteAndRBAC(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, svc := newApprovalFixture(t)

	empKey := domain.EmployeeKey{CompanyID: 1, EmployeeNo: 100}
	jan1 := time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC)
	if err := st.UpsertEmployeeSlice(ctx, nil, domain.Employee{
		Key: empKey, ValidFrom: jan1, LastName: "Worker", Active: true, HireDate: jan1,
		VacationGroupID: 17, HolidayGroupID: 1,
	}); err != nil {
		t.Fatalf("seed emp: %v", err)
	}
	// Two-level approval chain: Level 1 (mgr=50, sub=51), Level 2 (dir=60).
	if err := st.ReplaceApprovalRules(ctx, nil, empKey, domain.ModuleAbsence, []domain.ApprovalRule{
		{Employee: empKey, Module: domain.ModuleAbsence, Level: 1, ApproverID: 50, SubstituteID: 51},
		{Employee: empKey, Module: domain.ModuleAbsence, Level: 2, ApproverID: 60},
	}); err != nil {
		t.Fatalf("seed approval rules: %v", err)
	}

	empActor := auth.Identity{Principal: "worker@corp.example.com", Role: auth.RoleEmployee, CompanyID: 1, EmployeeNo: 100, WebUserID: 10}
	// Thu Apr 30 .. Mon May 4 (Fri May 1 is holiday, Sat/Sun weekend -> 2.00 workdays).
	subRes, err := svc.SubmitAbsenceRequest(ctx, empActor, domain.AbsenceRequest{
		Employee:    empKey,
		FromDate:    time.Date(2026, time.April, 30, 0, 0, 0, 0, time.UTC),
		ToDate:      time.Date(2026, time.May, 4, 0, 0, 0, 0, time.UTC),
		BookingCode: "UG",
		Comment:     "Long weekend",
	})
	if err != nil {
		t.Fatalf("SubmitAbsenceRequest: %v", err)
	}
	if subRes.RequestedDays != 200 || subRes.InitialLevel != domain.LevelFirstApprover || subRes.ProjectedRemaining != 2800 {
		t.Fatalf("unexpected submit result: %+v", subRes)
	}

	// Unrelated manager (webID=99) -> ErrForbidden.
	outsider := auth.Identity{Principal: "other@corp.example.com", Role: auth.RoleManager, WebUserID: 99}
	if _, actErr := svc.ActOnAbsenceRequest(ctx, outsider, subRes.RequestID, approval.ActionApprove, ""); !errors.Is(actErr, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for unrelated manager, got %v", actErr)
	}

	// Substitute approver (webID=51) approves Level 1 -> advances to Level 2.
	subApprover := auth.Identity{Principal: "sub@corp.example.com", Role: auth.RoleManager, WebUserID: 51}
	nextLvl, err := svc.ActOnAbsenceRequest(ctx, subApprover, subRes.RequestID, approval.ActionApprove, "L1 OK")
	if err != nil || nextLvl != domain.WorkflowLevel(2) {
		t.Fatalf("L1 approve = (%d, %v), want 2", nextLvl, err)
	}

	// Director (webID=60) approves Level 2 -> advances to LevelQueuedToBook (-1).
	director := auth.Identity{Principal: "dir@corp.example.com", Role: auth.RoleManager, WebUserID: 60}
	finalLvl, err := svc.ActOnAbsenceRequest(ctx, director, subRes.RequestID, approval.ActionApprove, "L2 OK")
	if err != nil || finalLvl != domain.LevelQueuedToBook {
		t.Fatalf("L2 approve = (%d, %v), want -1", finalLvl, err)
	}

	// Further approval on queued request fails with ErrInvalidStateTransition.
	if _, actErr := svc.ActOnAbsenceRequest(ctx, director, subRes.RequestID, approval.ActionApprove, "Again"); !errors.Is(actErr, domain.ErrInvalidStateTransition) {
		t.Fatalf("expected ErrInvalidStateTransition on non-open request, got %v", actErr)
	}

	// Simulate seki portal_workflow booking (-1 -> -100), then employee submits cancellation.
	if bookErr := st.TransitionAbsenceRequest(ctx, nil, subRes.RequestID, domain.LevelQueuedToBook, domain.LevelBooked, -1, "Booked", jan1); bookErr != nil {
		t.Fatalf("simulate commit to -100: %v", bookErr)
	}
	cancelRes, err := svc.SubmitAbsenceCancellation(ctx, empActor, subRes.RequestID, "Plans changed")
	if err != nil || cancelRes.RequestID == subRes.RequestID || cancelRes.InitialLevel != domain.LevelFirstApprover {
		t.Fatalf("SubmitAbsenceCancellation = (%+v, %v)", cancelRes, err)
	}
}

func TestBookingCorrectionRejectRequiresCommentAndWithdraw(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, svc := newApprovalFixture(t)

	empKey := domain.EmployeeKey{CompanyID: 1, EmployeeNo: 101}
	if err := st.ReplaceApprovalRules(ctx, nil, empKey, domain.ModuleBookingCorrection, []domain.ApprovalRule{
		{Employee: empKey, Module: domain.ModuleBookingCorrection, Level: 1, ApproverID: 50},
	}); err != nil {
		t.Fatalf("seed correction rules: %v", err)
	}

	empActor := auth.Identity{Principal: "emp@corp.example.com", Role: auth.RoleEmployee, CompanyID: 1, EmployeeNo: 101, WebUserID: 11}
	id, lvl, err := svc.SubmitBookingCorrection(ctx, empActor, domain.BookingCorrectionRequest{
		Employee:  empKey,
		Day:       time.Date(2026, time.April, 19, 0, 0, 0, 0, time.UTC),
		Intervals: []domain.BookingIntervalEdit{{OrigSeqNo: 1, CalcIn: "08:00", CalcOut: "16:30", BookingCode: "A"}},
	})
	if err != nil || lvl != domain.LevelFirstApprover {
		t.Fatalf("SubmitBookingCorrection = (%d, %d, %v)", id, lvl, err)
	}

	// Reject without comment -> ErrValidation.
	mgr := auth.Identity{Principal: "mgr@corp.example.com", Role: auth.RoleManager, WebUserID: 50}
	if _, actErr := svc.ActOnBookingCorrection(ctx, mgr, id, approval.ActionReject, "   "); !errors.Is(actErr, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation on empty reject comment, got %v", actErr)
	}

	// Owner withdraws -> LevelWithdrawn (-4).
	nextLvl, err := svc.ActOnBookingCorrection(ctx, empActor, id, approval.ActionWithdraw, "Fixed")
	if err != nil || nextLvl != domain.LevelWithdrawn {
		t.Fatalf("Withdraw = (%d, %v), want -4", nextLvl, err)
	}
}
