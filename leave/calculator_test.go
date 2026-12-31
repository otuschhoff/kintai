package leave_test

import (
	"context"
	"testing"
	"time"

	"github.com/otuschhoff/kintai/config"
	"github.com/otuschhoff/kintai/db"
	"github.com/otuschhoff/kintai/domain"
	"github.com/otuschhoff/kintai/leave"
	"github.com/otuschhoff/kintai/store"
)

func standardBookingKeys() map[string]domain.BookingKey {
	return map[string]domain.BookingKey{
		"UG": {Code: "UG", UnitMode: "G", CalendarBucket: "U"},
		"UH": {Code: "UH", UnitMode: "H", CalendarBucket: "U"},
		"V":  {Code: "V", UnitMode: "G", CalendarBucket: "U"},
		"VH": {Code: "VH", UnitMode: "H", CalendarBucket: "U"},
		"FG": {Code: "FG", UnitMode: "G", CalendarBucket: "F"},
		"KG": {Code: "KG", UnitMode: "G", CalendarBucket: "K"},
	}
}

func deGroup30(expiryDDMM string) domain.VacationGroup {
	exp, _ := domain.ParseExpiryDDMM(expiryDDMM)
	return domain.VacationGroup{
		ID:     17,
		Name:   "DE 30d",
		Expiry: exp,
		Rules: []domain.VacationRule{
			{GroupID: 17, Threshold: 1, IsTenure: false, Days: 3000},
			{GroupID: 17, Threshold: 97, IsTenure: true, CutoffParam: 1},
			{GroupID: 17, Threshold: 98, IsTenure: true, CutoffParam: 99},
		},
	}
}

func ukGroup25WithTenure() domain.VacationGroup {
	exp, _ := domain.ParseExpiryDDMM("2802")
	return domain.VacationGroup{
		ID:     1,
		Name:   "UK 5d",
		Expiry: exp,
		Rules: []domain.VacationRule{
			{GroupID: 1, Threshold: 1, IsTenure: false, Days: 2500},
			{GroupID: 1, Threshold: 5, IsTenure: true, Days: 200},
			{GroupID: 1, Threshold: 10, IsTenure: true, Days: 300},
			{GroupID: 1, Threshold: 97, IsTenure: false, CutoffParam: 3},
			{GroupID: 1, Threshold: 98, IsTenure: false, CutoffParam: 99},
		},
	}
}

func TestCalculateTenureBonusesAndProRataBoundaries(t *testing.T) {
	t.Parallel()

	birth := time.Date(1985, time.June, 1, 0, 0, 0, 0, time.UTC)
	today := time.Date(2026, time.June, 15, 0, 0, 0, 0, time.UTC)

	// 1. UK employee with 11 years tenure -> 25 + 2 + 3 = 30.00 days.
	res, err := leave.Calculate(leave.CalculationInput{
		Employee: domain.Employee{
			Key:       domain.EmployeeKey{CompanyID: 2, EmployeeNo: 10},
			HireDate:  time.Date(2015, time.March, 1, 0, 0, 0, 0, time.UTC),
			BirthDate: &birth,
		},
		Group:       ukGroup25WithTenure(),
		Year:        2026,
		Today:       today,
		BookingKeys: standardBookingKeys(),
	})
	if err != nil || res.Balance.BaseEntitlement != 3000 {
		t.Fatalf("UK 11y tenure got (%s, %v), want 30.00", res.Balance.BaseEntitlement, err)
	}

	// 2. DE mid-year join on May 1 (day <= 1 -> counts May..Dec = 8 months -> 30 * 8/12 = 20.00).
	res, err = leave.Calculate(leave.CalculationInput{
		Employee: domain.Employee{
			Key:       domain.EmployeeKey{CompanyID: 1, EmployeeNo: 11},
			HireDate:  time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC),
			BirthDate: &birth,
		},
		Group:       deGroup30("3112"),
		Year:        2026,
		Today:       today,
		BookingKeys: standardBookingKeys(),
	})
	if err != nil || res.Balance.BaseEntitlement != 2000 {
		t.Fatalf("DE join May 1 got (%s, %v), want 20.00", res.Balance.BaseEntitlement, err)
	}

	// 3. DE mid-year join on May 2 (day > 1 -> counts Jun..Dec = 7 months -> 30 * 7/12 = 17.50).
	res, err = leave.Calculate(leave.CalculationInput{
		Employee: domain.Employee{
			Key:       domain.EmployeeKey{CompanyID: 1, EmployeeNo: 12},
			HireDate:  time.Date(2026, time.May, 2, 0, 0, 0, 0, time.UTC),
			BirthDate: &birth,
		},
		Group:       deGroup30("3112"),
		Year:        2026,
		Today:       today,
		BookingKeys: standardBookingKeys(),
	})
	if err != nil || res.Balance.BaseEntitlement != 1750 {
		t.Fatalf("DE join May 2 got (%s, %v), want 17.50", res.Balance.BaseEntitlement, err)
	}

	// 4. UK join on April 3 (cutoff=3 -> counts Apr..Dec = 9 months -> 25 * 9/12 = 18.75, no half-day round).
	res, err = leave.Calculate(leave.CalculationInput{
		Employee: domain.Employee{
			Key:       domain.EmployeeKey{CompanyID: 2, EmployeeNo: 13},
			HireDate:  time.Date(2026, time.April, 3, 0, 0, 0, 0, time.UTC),
			BirthDate: &birth,
		},
		Group:       ukGroup25WithTenure(),
		Year:        2026,
		Today:       today,
		BookingKeys: standardBookingKeys(),
	})
	if err != nil || res.Balance.BaseEntitlement != 1875 {
		t.Fatalf("UK join Apr 3 got (%s, %v), want 18.75", res.Balance.BaseEntitlement, err)
	}

	// 5. DE leave on June 30 (last day of month, cutoff=99 -> counts Jan..Jun = 6 months -> 15.00).
	termJun30 := time.Date(2026, time.June, 30, 0, 0, 0, 0, time.UTC)
	res, err = leave.Calculate(leave.CalculationInput{
		Employee: domain.Employee{
			Key:             domain.EmployeeKey{CompanyID: 1, EmployeeNo: 14},
			HireDate:        time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC),
			TerminationDate: &termJun30,
			BirthDate:       &birth,
		},
		Group:       deGroup30("3112"),
		Year:        2026,
		Today:       today,
		BookingKeys: standardBookingKeys(),
	})
	if err != nil || res.Balance.BaseEntitlement != 1500 {
		t.Fatalf("DE leave Jun 30 got (%s, %v), want 15.00", res.Balance.BaseEntitlement, err)
	}
}

func TestCalculateCarryOverExpiryAndUrlaubBlock(t *testing.T) {
	t.Parallel()

	birth := time.Date(1990, time.January, 1, 0, 0, 0, 0, time.UTC)
	emp := domain.Employee{
		Key:       domain.EmployeeKey{CompanyID: 1, EmployeeNo: 20},
		HireDate:  time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC),
		BirthDate: &birth,
	}
	// Carry-over = 4.00 days, expiry = 3103 (March 31).
	// Employee takes vacation Mon Mar 30, Tue Mar 31, Wed Apr 1, Thu Apr 2 (4 continuous days crossing Mar 31).
	entries := []store.CalendarEntry{
		{Date: time.Date(2026, time.March, 30, 0, 0, 0, 0, time.UTC), Code1: "UG"},
		{Date: time.Date(2026, time.March, 31, 0, 0, 0, 0, time.UTC), Code1: "UG"},
		{Date: time.Date(2026, time.April, 1, 0, 0, 0, 0, time.UTC), Code1: "UG"},
		{Date: time.Date(2026, time.April, 2, 0, 0, 0, 0, time.UTC), Code1: "UG"},
	}
	today := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)

	// Without UrlaubBlock: only Mar 30 + Mar 31 (2.00d) count against carry-over -> 2.00d expire.
	resNoBlock, err := leave.Calculate(leave.CalculationInput{
		Employee:           emp,
		Group:              deGroup30("3103"),
		Year:               2026,
		Today:              today,
		PriorYearCarryOver: 400,
		CalendarEntries:    entries,
		BookingKeys:        standardBookingKeys(),
		UrlaubBlockEnabled: false,
	})
	if err != nil || resNoBlock.Balance.Expired != 200 {
		t.Fatalf("without UrlaubBlock expired = (%s, %v), want 2.00", resNoBlock.Balance.Expired, err)
	}

	// With UrlaubBlock: continuous block Mar 30..Apr 2 consumes all 4.00d -> 0.00 expire!
	resWithBlock, err := leave.Calculate(leave.CalculationInput{
		Employee:           emp,
		Group:              deGroup30("3103"),
		Year:               2026,
		Today:              today,
		PriorYearCarryOver: 400,
		CalendarEntries:    entries,
		BookingKeys:        standardBookingKeys(),
		UrlaubBlockEnabled: true,
	})
	if err != nil || resWithBlock.Balance.Expired != 0 {
		t.Fatalf("with UrlaubBlock expired = (%s, %v), want 0.00", resWithBlock.Balance.Expired, err)
	}

	// Special 0101 expiry + UrlaubBlock + prior year ended on vacation (Jan 1 = FG holiday, Jan 2 = Fri UG).
	resJan1, err := leave.Calculate(leave.CalculationInput{
		Employee:           emp,
		Group:              deGroup30("0101"),
		Year:               2026,
		Today:              today,
		PriorYearCarryOver: 200,
		CalendarEntries: []store.CalendarEntry{
			{Date: time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC), Code1: "FG"},
			{Date: time.Date(2026, time.January, 2, 0, 0, 0, 0, time.UTC), Code1: "UG"},
			{Date: time.Date(2026, time.January, 5, 0, 0, 0, 0, time.UTC), Code1: "UG"}, // Monday after weekend!
		},
		BookingKeys:              standardBookingKeys(),
		UrlaubBlockEnabled:       true,
		PriorYearEndedOnVacation: true,
	})
	if err != nil || resJan1.Balance.Expired != 0 {
		t.Fatalf("0101 UrlaubBlock expired = (%s, %v), want 0.00", resJan1.Balance.Expired, err)
	}
}

func TestCalculateHalfDaysAdjustmentsAndNegativeWarning(t *testing.T) {
	t.Parallel()

	birth := time.Date(1992, time.March, 10, 0, 0, 0, 0, time.UTC)
	today := time.Date(2026, time.June, 10, 0, 0, 0, 0, time.UTC)
	emp := domain.Employee{
		Key:       domain.EmployeeKey{CompanyID: 1, EmployeeNo: 30},
		HireDate:  time.Date(2022, time.January, 1, 0, 0, 0, 0, time.UTC),
		BirthDate: &birth,
	}

	// Small 2-day group with -1.00 adjustment -> 1.00 entitlement; takes 0.50 (UH) and plans 1.00 (UG) -> -0.50 remaining.
	smallGroup := domain.VacationGroup{
		ID:    99,
		Name:  "Small",
		Rules: []domain.VacationRule{{GroupID: 99, Threshold: 1, Days: 200}},
	}
	res, err := leave.Calculate(leave.CalculationInput{
		Employee: emp,
		Group:    smallGroup,
		Year:     2026,
		Today:    today,
		Adjustments: []domain.VacationAdjustment{
			{Employee: emp.Key, Year: 2026, Delta: -100, Reason: "Manual correction"},
		},
		CalendarEntries: []store.CalendarEntry{
			{Date: time.Date(2026, time.June, 5, 0, 0, 0, 0, time.UTC), Code1: "UH"},
			{Date: time.Date(2026, time.July, 1, 0, 0, 0, 0, time.UTC), Code1: "UG"},
		},
		BookingKeys: standardBookingKeys(),
	})
	if err != nil {
		t.Fatalf("Calculate failed: %v", err)
	}
	if res.Balance.Taken != 50 || res.Balance.Planned != 100 || res.Balance.Remaining != -50 || !res.NegativeBalanceWarning {
		t.Fatalf("unexpected balance/warning: %+v", res)
	}

	// Missing BirthDate must still receive base entitlement (UGAB <= 1).
	noBirthRes, err := leave.Calculate(leave.CalculationInput{
		Employee: domain.Employee{
			Key:      domain.EmployeeKey{CompanyID: 1, EmployeeNo: 31},
			HireDate: time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC),
		},
		Group:       deGroup30("3112"),
		Year:        2026,
		Today:       today,
		BookingKeys: standardBookingKeys(),
	})
	if err != nil || noBirthRes.Balance.BaseEntitlement != 3000 {
		t.Fatalf("missing BirthDate got (%s, %v), want 30.00", noBirthRes.Balance.BaseEntitlement, err)
	}
}

func TestServiceRecalculatePersistAndProject(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	h, err := db.OpenSQLite(ctx, config.SQLiteConfig{Path: ":memory:"})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = h.Close() }()

	const miniSchema = `
CREATE TABLE PERSONAL (PEFINR INTEGER, PENR REAL, PEGUELTIG_AB TEXT, PEVNAME TEXT, PENAME TEXT, PEEMAIL TEXT, PEAKTIV INTEGER, PEEIN TEXT, PEAUS TEXT, PEGEB TEXT, PEABT TEXT, PEKST TEXT, PEGRP TEXT, PEAUSWEIS TEXT, PETERMINAL TEXT, PETARIF INTEGER, PEUG INTEGER, PEFEIER INTEGER);
CREATE TABLE URLAUB (URFINR INTEGER, URPENR REAL, URJAHR INTEGER, URRVJ REAL, URVG REAL, URKO REAL, URAN REAL, URVERFR REAL, URGE REAL, URGP REAL, URREST REAL, URAEND TEXT);
CREATE TABLE URLAUBSGRUPPENBEZ (UBLNR INTEGER PRIMARY KEY, UBBEZGR TEXT, UBVERFALL TEXT);
CREATE TABLE URLAUBSGRUPPEN (UGLNR INTEGER, UGAB INTEGER, UGDA INTEGER, UGTAGE REAL, UGHART INTEGER);
CREATE TABLE URLAUBSKORREKTUR (FINR INTEGER, PENR INTEGER, Jahr INTEGER, Wert REAL, Benutzer TEXT, Datum TEXT, Bemerkung TEXT);
CREATE TABLE PERSONENKALENDER (PKFINR INTEGER, PKPENR REAL, PKDATUM TEXT, PKBS1 TEXT, PKBS2 TEXT);
CREATE TABLE BSCHLUESSEL (BSKN TEXT PRIMARY KEY, BSBEZ TEXT, BSEIN TEXT, BSART TEXT, BSPK TEXT, BSORUNDUNG INTEGER, BSOPAUSE INTEGER);
CREATE TABLE EINSTELLUNGEN (EIM TEXT, EIP TEXT, EIE TEXT);
INSERT INTO BSCHLUESSEL VALUES ('UG','Vacation','G','U','U',0,1), ('UH','Half','H','U','U',0,1);
INSERT INTO URLAUBSGRUPPENBEZ VALUES (17, 'DE 30d', '3112');
INSERT INTO URLAUBSGRUPPEN VALUES (17, 1, 0, 30, 0);
INSERT INTO EINSTELLUNGEN VALUES ('Terminal', 'UrlaubBlock', 'True');
`
	if _, execErr := h.Writer().ExecContext(ctx, miniSchema); execErr != nil {
		t.Fatalf("seed mini schema: %v", execErr)
	}
	st, err := store.New(h)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}

	empKey := domain.EmployeeKey{CompanyID: 1, EmployeeNo: 77}
	jan1 := time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC)
	if upErr := st.UpsertEmployeeSlice(ctx, nil, domain.Employee{
		Key: empKey, ValidFrom: jan1, LastName: "Test", Active: true, HireDate: jan1, VacationGroupID: 17,
	}); upErr != nil {
		t.Fatalf("upsert emp: %v", upErr)
	}
	if prevErr := st.UpsertVacationBalance(ctx, nil, domain.VacationBalance{
		Employee: empKey, Year: 2025, Remaining: 250,
	}); prevErr != nil {
		t.Fatalf("seed 2025 balance: %v", prevErr)
	}
	if calErr := st.UpsertCalendarDay(ctx, nil, empKey, time.Date(2026, time.February, 10, 0, 0, 0, 0, time.UTC), "UG", ""); calErr != nil {
		t.Fatalf("seed calendar: %v", calErr)
	}

	svc := leave.NewService(st, func() time.Time { return time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC) })
	res, err := svc.Recalculate(ctx, nil, empKey, 2026, "hr@corp.example.com", true)
	if err != nil {
		t.Fatalf("Service.Recalculate: %v", err)
	}
	// 2.50 carry-over + 30.00 base - 1.00 taken = 31.50 remaining.
	if res.Balance.Remaining != 3150 {
		t.Fatalf("Remaining = %s, want 31.50", res.Balance.Remaining)
	}
	persisted, err := st.GetVacationBalance(ctx, nil, empKey, 2026)
	if err != nil || persisted.Remaining != 3150 {
		t.Fatalf("persisted URLAUB = (%+v, %v), want 31.50", persisted, err)
	}

	proj, neg, err := svc.ProjectAfterRequest(ctx, nil, empKey, 2026, 3500)
	if err != nil || proj != -350 || !neg {
		t.Fatalf("ProjectAfterRequest(35.00) = (%s, neg=%v, err=%v), want (-3.50, true)", proj, neg, err)
	}
}
