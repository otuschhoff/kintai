package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/otuschhoff/kintai/domain"
)

const (
	clockStampTimeFmt = "15:04"
)

// CalendarEntry represents one row of PERSONENKALENDER for a calendar date.
type CalendarEntry struct {
	Date  time.Time
	Code1 string
	Code2 string
}

// InsertClockEvent inserts a virtual-terminal booking into STEMPELUNGEN for seki's pc_clock worker.
func (s *Store) InsertClockEvent(ctx context.Context, tx Executor, badgeNo string, ev domain.ClockEvent) error {
	if err := ev.Validate(); err != nil {
		return fmt.Errorf("validate clock event: %w", err)
	}
	const q = `
		INSERT INTO STEMPELUNGEN (STFK, STAUS, STFO, STZEIT, STTI, STKZ)
		VALUES (@p1, @p2, @p3, @p4, @p5, @p6)`
	_, err := s.execWrite(
		ctx, tx, q,
		ev.Employee.CompanyID,
		strings.TrimSpace(badgeNo),
		formatSQLDate(ev.Timestamp),
		ev.Timestamp.Format(clockStampTimeFmt),
		ev.TerminalID,
		string(ev.Action),
	)
	if err != nil {
		return fmt.Errorf("insert STEMPELUNGEN: %w", err)
	}
	return nil
}

// GetBookingDay loads a single BUCHUNGEN day along with its non-deleted BUZEITEN intervals and BUPAUSEN breaks.
func (s *Store) GetBookingDay(
	ctx context.Context,
	tx Executor,
	emp domain.EmployeeKey,
	day time.Time,
) (domain.BookingDay, error) {
	if err := emp.Validate(); err != nil {
		return domain.BookingDay{}, fmt.Errorf("validate employee key: %w", err)
	}
	const q = `
		SELECT BUFINR, BUPENR, BUTAG, COALESCE(BUTP1, 0),
		       BUSOLL, BUIST, BUPAUSE, BUSALDO, BUNV, COALESCE(BUFEHLER, 0)
		FROM BUCHUNGEN
		WHERE BUFINR = @p1 AND BUPENR = @p2 AND BUTAG = @p3`
	out, err := scanBookingDayRow(s.queryRow(ctx, tx, q, emp.CompanyID, emp.EmployeeNo, formatSQLDate(day)))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.BookingDay{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.BookingDay{}, fmt.Errorf("query BUCHUNGEN: %w", err)
	}

	intervals, err := s.listBookingIntervals(ctx, tx, emp, day)
	if err != nil {
		return domain.BookingDay{}, err
	}
	breaks, err := s.listBookingBreaks(ctx, tx, emp, day)
	if err != nil {
		return domain.BookingDay{}, err
	}
	out.Intervals = intervals
	out.Breaks = breaks
	return out, nil
}

// ListBookingDays returns all BUCHUNGEN headers for emp across [from .. to] inclusive.
func (s *Store) ListBookingDays(
	ctx context.Context,
	tx Executor,
	emp domain.EmployeeKey,
	from, to time.Time,
) ([]domain.BookingDay, error) {
	if err := emp.Validate(); err != nil {
		return nil, fmt.Errorf("validate employee key: %w", err)
	}
	const q = `
		SELECT BUFINR, BUPENR, BUTAG, COALESCE(BUTP1, 0),
		       BUSOLL, BUIST, BUPAUSE, BUSALDO, BUNV, COALESCE(BUFEHLER, 0)
		FROM BUCHUNGEN
		WHERE BUFINR = @p1 AND BUPENR = @p2 AND BUTAG >= @p3 AND BUTAG <= @p4
		ORDER BY BUTAG ASC`
	rows, err := s.queryRows(ctx, tx, q, emp.CompanyID, emp.EmployeeNo, formatSQLDate(from), formatSQLDate(to))
	if err != nil {
		return nil, fmt.Errorf("list BUCHUNGEN: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanBookingDays(rows, 0)
}

// ListBookingErrorDays returns BUCHUNGEN rows with BUFEHLER != 0 in [from .. to] for HR error triage.
func (s *Store) ListBookingErrorDays(
	ctx context.Context,
	tx Executor,
	from, to time.Time,
	page PageRequest,
) ([]domain.BookingDay, error) {
	p := page.Normalized()
	q := `SELECT BUFINR, BUPENR, BUTAG, COALESCE(BUTP1, 0),
	             BUSOLL, BUIST, BUPAUSE, BUSALDO, BUNV, COALESCE(BUFEHLER, 0)
	      FROM BUCHUNGEN
	      WHERE BUTAG >= @p1 AND BUTAG <= @p2 AND COALESCE(BUFEHLER, 0) <> 0
	      ORDER BY BUTAG DESC, BUFINR ASC, BUPENR ASC ` +
		s.h.Dialect().PaginationClause(pageOffsetParam3, pageLimitParam4)
	rows, err := s.queryRows(ctx, tx, q, formatSQLDate(from), formatSQLDate(to), p.Offset, p.Limit)
	if err != nil {
		return nil, fmt.Errorf("list booking error days: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanBookingDays(rows, p.Limit)
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanBookingDayRow(sc rowScanner) (domain.BookingDay, error) {
	var d domain.BookingDay
	var penr sql.NullFloat64
	var tagRaw any
	var soll, ist, pause, saldo, nv sql.NullString
	if err := sc.Scan(
		&d.Employee.CompanyID, &penr, &tagRaw, &d.DayPlanID,
		&soll, &ist, &pause, &saldo, &nv, &d.ErrorCode,
	); err != nil {
		return domain.BookingDay{}, fmt.Errorf("scan BUCHUNGEN: %w", err)
	}
	d.Employee.EmployeeNo = floatToInt(penr)
	d.Date = parseSQLTime(tagRaw)
	d.Target = parseHHMMOrZero(soll)
	d.Actual = parseHHMMOrZero(ist)
	d.BreakTotal = parseHHMMOrZero(pause)
	d.Balance = parseHHMMOrZero(saldo)
	d.Uncredited = parseHHMMOrZero(nv)
	return d, nil
}

func scanBookingDays(rows *sql.Rows, capHint int) ([]domain.BookingDay, error) {
	out := make([]domain.BookingDay, 0, capHint)
	for rows.Next() {
		d, err := scanBookingDayRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate BUCHUNGEN: %w", err)
	}
	return out, nil
}

// SaveBookingDay upserts a BUCHUNGEN header and replaces its BUZEITEN intervals and BUPAUSEN breaks
// for (day.Employee, day.Date) inside the caller's transaction (HR Einzelkorrektur).
func (s *Store) SaveBookingDay(ctx context.Context, tx Executor, day domain.BookingDay, stamp string) error {
	if err := day.Employee.Validate(); err != nil {
		return fmt.Errorf("validate employee key: %w", err)
	}
	isoDate := formatSQLDate(day.Date)
	args := []any{
		day.Employee.CompanyID, day.Employee.EmployeeNo, isoDate,
		day.DayPlanID, day.Target.FormatHHMM(), day.Actual.FormatHHMM(),
		day.BreakTotal.FormatHHMM(), day.Balance.FormatHHMM(),
		day.Uncredited.FormatHHMM(), day.ErrorCode,
	}
	const upd = `
		UPDATE BUCHUNGEN
		SET BUTP1 = @p4, BUSOLL = @p5, BUIST = @p6, BUPAUSE = @p7,
		    BUSALDO = @p8, BUNV = @p9, BUFEHLER = @p10
		WHERE BUFINR = @p1 AND BUPENR = @p2 AND BUTAG = @p3`
	res, err := s.execWrite(ctx, tx, upd, args...)
	if err != nil {
		return fmt.Errorf("update BUCHUNGEN: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("BUCHUNGEN rows affected: %w", err)
	}
	if affected == 0 {
		const ins = `
			INSERT INTO BUCHUNGEN (BUFINR, BUPENR, BUTAG, BUTP1, BUSOLL, BUIST, BUPAUSE, BUSALDO, BUNV, BUFEHLER)
			VALUES (@p1, @p2, @p3, @p4, @p5, @p6, @p7, @p8, @p9, @p10)`
		if _, insErr := s.execWrite(ctx, tx, ins, args...); insErr != nil {
			return fmt.Errorf("insert BUCHUNGEN: %w", insErr)
		}
	}

	if _, err := s.execWrite(ctx, tx, `DELETE FROM BUZEITEN WHERE BZFINR = @p1 AND BZPENR = @p2 AND BZTAG = @p3`,
		day.Employee.CompanyID, day.Employee.EmployeeNo, isoDate); err != nil {
		return fmt.Errorf("clear BUZEITEN: %w", err)
	}
	const insBZ = `
		INSERT INTO BUZEITEN (BZFINR, BZPENR, BZTAG, BZLNR, BZUK, BZUG, BZAK, BZAG, BZIST, BZPAUSE, BZNV, BZBS, BZFT, BZLKZ, BZBEM, BZAEND)
		VALUES (@p1, @p2, @p3, @p4, @p5, @p6, @p7, @p8, @p9, @p10, @p11, @p12, @p13, @p14, @p15, @p16)`
	for i, iv := range day.Intervals {
		seq := iv.SeqNo
		if seq <= 0 {
			seq = i + 1
		}
		if _, err := s.execWrite(ctx, tx, insBZ,
			day.Employee.CompanyID, day.Employee.EmployeeNo, isoDate, seq,
			iv.RawIn, iv.RawOut, iv.CalcIn, iv.CalcOut,
			iv.Actual.FormatHHMM(), iv.Break.FormatHHMM(), iv.Uncredited.FormatHHMM(),
			strings.TrimSpace(iv.BookingCode), boolToSmallInt(iv.NextDay), boolToSmallInt(iv.Deleted),
			iv.Note, stamp,
		); err != nil {
			return fmt.Errorf("insert BUZEITEN seq %d: %w", seq, err)
		}
	}

	if _, err := s.execWrite(ctx, tx, `DELETE FROM BUPAUSEN WHERE BPFINR = @p1 AND BPPENR = @p2 AND BPTAG = @p3`,
		day.Employee.CompanyID, day.Employee.EmployeeNo, isoDate); err != nil {
		return fmt.Errorf("clear BUPAUSEN: %w", err)
	}
	const insBP = `
		INSERT INTO BUPAUSEN (BPFINR, BPPENR, BPTAG, BPLNR, BPVON, BPBIS, BPZEIT, BPLKZ, BPBEM, BPAEND)
		VALUES (@p1, @p2, @p3, @p4, @p5, @p6, @p7, @p8, @p9, @p10)`
	for i, br := range day.Breaks {
		seq := br.SeqNo
		if seq <= 0 {
			seq = i + 1
		}
		if _, err := s.execWrite(ctx, tx, insBP,
			day.Employee.CompanyID, day.Employee.EmployeeNo, isoDate, seq,
			br.FromHHMM, br.ToHHMM, br.Duration.FormatHHMM(), boolToSmallInt(br.Deleted),
			br.Note, stamp,
		); err != nil {
			return fmt.Errorf("insert BUPAUSEN seq %d: %w", seq, err)
		}
	}
	return nil
}

// DeletePostExitBookings removes BUZEITEN, BUPAUSEN, BUCHUNGEN, and PERSONENKALENDER rows strictly after exitDate.
func (s *Store) DeletePostExitBookings(
	ctx context.Context,
	tx Executor,
	emp domain.EmployeeKey,
	exitDate time.Time,
) error {
	if err := emp.Validate(); err != nil {
		return fmt.Errorf("validate employee key: %w", err)
	}
	isoDate := formatSQLDate(exitDate)
	pkDate := formatPKDatum(exitDate)
	stmts := []struct {
		query string
		arg3  any
	}{
		{`DELETE FROM BUZEITEN WHERE BZFINR = @p1 AND BZPENR = @p2 AND BZTAG > @p3`, isoDate},
		{`DELETE FROM BUPAUSEN WHERE BPFINR = @p1 AND BPPENR = @p2 AND BPTAG > @p3`, isoDate},
		{`DELETE FROM BUCHUNGEN WHERE BUFINR = @p1 AND BUPENR = @p2 AND BUTAG > @p3`, isoDate},
		{`DELETE FROM PERSONENKALENDER WHERE PKFINR = @p1 AND PKPENR = @p2 AND PKDATUM > @p3`, pkDate},
	}
	for _, st := range stmts {
		if _, err := s.execWrite(ctx, tx, st.query, emp.CompanyID, emp.EmployeeNo, st.arg3); err != nil {
			return fmt.Errorf("delete post-exit bookings: %w", err)
		}
	}
	return nil
}

// ListCalendarRange returns PERSONENKALENDER rows for emp across [from .. to] inclusive.
func (s *Store) ListCalendarRange(
	ctx context.Context,
	tx Executor,
	emp domain.EmployeeKey,
	from, to time.Time,
) ([]CalendarEntry, error) {
	if err := emp.Validate(); err != nil {
		return nil, fmt.Errorf("validate employee key: %w", err)
	}
	const q = `
		SELECT PKDATUM, COALESCE(PKBS1, ''), COALESCE(PKBS2, '')
		FROM PERSONENKALENDER
		WHERE PKFINR = @p1 AND PKPENR = @p2 AND PKDATUM >= @p3 AND PKDATUM <= @p4
		ORDER BY PKDATUM ASC`
	rows, err := s.queryRows(ctx, tx, q, emp.CompanyID, emp.EmployeeNo, formatPKDatum(from), formatPKDatum(to))
	if err != nil {
		return nil, fmt.Errorf("list PERSONENKALENDER: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []CalendarEntry
	for rows.Next() {
		var rawDate string
		var entry CalendarEntry
		if scanErr := rows.Scan(&rawDate, &entry.Code1, &entry.Code2); scanErr != nil {
			return nil, fmt.Errorf("scan PERSONENKALENDER: %w", scanErr)
		}
		entry.Date = parseDateString(rawDate)
		entry.Code1 = strings.TrimSpace(entry.Code1)
		entry.Code2 = strings.TrimSpace(entry.Code2)
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate PERSONENKALENDER: %w", err)
	}
	return out, nil
}

// UpsertCalendarDay inserts or updates PKBS1 and PKBS2 in PERSONENKALENDER for (emp, day).
func (s *Store) UpsertCalendarDay(
	ctx context.Context,
	tx Executor,
	emp domain.EmployeeKey,
	day time.Time,
	code1, code2 string,
) error {
	if err := emp.Validate(); err != nil {
		return fmt.Errorf("validate employee key: %w", err)
	}
	pkDate := formatPKDatum(day)
	const upd = `UPDATE PERSONENKALENDER SET PKBS1 = @p4, PKBS2 = @p5 WHERE PKFINR = @p1 AND PKPENR = @p2 AND PKDATUM = @p3`
	res, err := s.execWrite(ctx, tx, upd, emp.CompanyID, emp.EmployeeNo, pkDate, strings.TrimSpace(code1), strings.TrimSpace(code2))
	if err != nil {
		return fmt.Errorf("update PERSONENKALENDER: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("PERSONENKALENDER rows affected: %w", err)
	}
	if affected > 0 {
		return nil
	}
	const ins = `INSERT INTO PERSONENKALENDER (PKFINR, PKPENR, PKDATUM, PKBS1, PKBS2) VALUES (@p1, @p2, @p3, @p4, @p5)`
	if _, err := s.execWrite(ctx, tx, ins, emp.CompanyID, emp.EmployeeNo, pkDate, strings.TrimSpace(code1), strings.TrimSpace(code2)); err != nil {
		return fmt.Errorf("insert PERSONENKALENDER: %w", err)
	}
	return nil
}

// ListTimeAccounts returns monthly ZEITKONTENWERTE rows for (emp, year, month).
func (s *Store) ListTimeAccounts(
	ctx context.Context,
	tx Executor,
	emp domain.EmployeeKey,
	year, month int,
) ([]domain.TimeAccountRow, error) {
	if err := emp.Validate(); err != nil {
		return nil, fmt.Errorf("validate employee key: %w", err)
	}
	const q = `
		SELECT ZWFINR, ZWPENR, ZWJAHR, ZWMON, ZWZKT, ZWWV, ZWM, ZWMK
		FROM ZEITKONTENWERTE
		WHERE ZWFINR = @p1 AND ZWPENR = @p2 AND ZWJAHR = @p3 AND ZWMON = @p4
		ORDER BY ZWZKT ASC`
	rows, err := s.queryRows(ctx, tx, q, emp.CompanyID, emp.EmployeeNo, year, month)
	if err != nil {
		return nil, fmt.Errorf("list ZEITKONTENWERTE: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []domain.TimeAccountRow
	for rows.Next() {
		var r domain.TimeAccountRow
		var penr sql.NullFloat64
		var wv, m, mk sql.NullString
		if scanErr := rows.Scan(
			&r.Employee.CompanyID, &penr, &r.Year, &r.Month, &r.AccountID, &wv, &m, &mk,
		); scanErr != nil {
			return nil, fmt.Errorf("scan ZEITKONTENWERTE: %w", scanErr)
		}
		r.Employee.EmployeeNo = floatToInt(penr)
		r.CarryOver = parseHHMMOrZero(wv)
		r.MonthTotal = parseHHMMOrZero(m)
		r.CappedTotal = parseHHMMOrZero(mk)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate ZEITKONTENWERTE: %w", err)
	}
	return out, nil
}

// UpsertManualAccountOverride writes an HR manual monthly input value into ZEITKONTENWERTE.
func (s *Store) UpsertManualAccountOverride(ctx context.Context, tx Executor, ov domain.ManualAccountOverride) error {
	if err := ov.Validate(); err != nil {
		return fmt.Errorf("validate manual account override: %w", err)
	}
	valStr := ov.Value.FormatHHMM()
	const upd = `
		UPDATE ZEITKONTENWERTE
		SET ZWM = @p6
		WHERE ZWFINR = @p1 AND ZWPENR = @p2 AND ZWJAHR = @p3 AND ZWMON = @p4 AND ZWZKT = @p5`
	res, err := s.execWrite(ctx, tx, upd, ov.Employee.CompanyID, ov.Employee.EmployeeNo, ov.Year, ov.Month, ov.AccountID, valStr)
	if err != nil {
		return fmt.Errorf("update ZEITKONTENWERTE override: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("ZEITKONTENWERTE rows affected: %w", err)
	}
	if affected > 0 {
		return nil
	}
	const ins = `
		INSERT INTO ZEITKONTENWERTE (ZWFINR, ZWPENR, ZWJAHR, ZWMON, ZWZKT, ZWWV, ZWM, ZWMK)
		VALUES (@p1, @p2, @p3, @p4, @p5, '00:00', @p6, @p6)`
	if _, err := s.execWrite(ctx, tx, ins, ov.Employee.CompanyID, ov.Employee.EmployeeNo, ov.Year, ov.Month, ov.AccountID, valStr); err != nil {
		return fmt.Errorf("insert ZEITKONTENWERTE override: %w", err)
	}
	return nil
}

func (s *Store) listBookingIntervals(
	ctx context.Context,
	tx Executor,
	emp domain.EmployeeKey,
	day time.Time,
) ([]domain.BookingInterval, error) {
	const q = `
		SELECT BZLNR, COALESCE(BZUK, ''), COALESCE(BZUG, ''), COALESCE(BZAK, ''), COALESCE(BZAG, ''),
		       BZIST, BZPAUSE, BZNV, COALESCE(BZBS, ''), COALESCE(BZFT, 0), COALESCE(BZLKZ, 0),
		       COALESCE(BZBEM, ''), COALESCE(BZAEND, '')
		FROM BUZEITEN
		WHERE BZFINR = @p1 AND BZPENR = @p2 AND BZTAG = @p3 AND COALESCE(BZLKZ, 0) = 0
		ORDER BY BZLNR ASC`
	rows, err := s.queryRows(ctx, tx, q, emp.CompanyID, emp.EmployeeNo, formatSQLDate(day))
	if err != nil {
		return nil, fmt.Errorf("list BUZEITEN: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []domain.BookingInterval
	for rows.Next() {
		var iv domain.BookingInterval
		var ist, pause, nv sql.NullString
		var nextDay, deleted int
		if scanErr := rows.Scan(
			&iv.SeqNo, &iv.RawIn, &iv.RawOut, &iv.CalcIn, &iv.CalcOut,
			&ist, &pause, &nv, &iv.BookingCode, &nextDay, &deleted, &iv.Note, &iv.ModifiedBy,
		); scanErr != nil {
			return nil, fmt.Errorf("scan BUZEITEN: %w", scanErr)
		}
		iv.Actual = parseHHMMOrZero(ist)
		iv.Break = parseHHMMOrZero(pause)
		iv.Uncredited = parseHHMMOrZero(nv)
		iv.BookingCode = strings.TrimSpace(iv.BookingCode)
		iv.NextDay = nextDay != 0
		iv.Deleted = deleted != 0
		out = append(out, iv)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate BUZEITEN: %w", err)
	}
	return out, nil
}

func (s *Store) listBookingBreaks(
	ctx context.Context,
	tx Executor,
	emp domain.EmployeeKey,
	day time.Time,
) ([]domain.Break, error) {
	const q = `
		SELECT BPLNR, COALESCE(BPVON, ''), COALESCE(BPBIS, ''), BPZEIT,
		       COALESCE(BPLKZ, 0), COALESCE(BPBEM, ''), COALESCE(BPAEND, '')
		FROM BUPAUSEN
		WHERE BPFINR = @p1 AND BPPENR = @p2 AND BPTAG = @p3 AND COALESCE(BPLKZ, 0) = 0
		ORDER BY BPLNR ASC`
	rows, err := s.queryRows(ctx, tx, q, emp.CompanyID, emp.EmployeeNo, formatSQLDate(day))
	if err != nil {
		return nil, fmt.Errorf("list BUPAUSEN: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []domain.Break
	for rows.Next() {
		var br domain.Break
		var zeit sql.NullString
		var deleted int
		if scanErr := rows.Scan(
			&br.SeqNo, &br.FromHHMM, &br.ToHHMM, &zeit, &deleted, &br.Note, &br.ModifiedBy,
		); scanErr != nil {
			return nil, fmt.Errorf("scan BUPAUSEN: %w", scanErr)
		}
		br.Duration = parseHHMMOrZero(zeit)
		br.Deleted = deleted != 0
		out = append(out, br)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate BUPAUSEN: %w", err)
	}
	return out, nil
}
