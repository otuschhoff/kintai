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

// CreateAbsenceRequest inserts a new ANTRAEGE row and returns its assigned ANID.
func (s *Store) CreateAbsenceRequest(ctx context.Context, tx Executor, req domain.AbsenceRequest) (int64, error) {
	if err := req.Validate(); err != nil {
		return 0, fmt.Errorf("validate absence request: %w", err)
	}
	var cancelID any
	if req.CancelTargetID != nil {
		cancelID = *req.CancelTargetID
	}
	const q = `
		INSERT INTO ANTRAEGE (
			ANFINR, ANPENR, ANDATUMVON, ANDATUMBIS, ANBUCHUNGSSCHLUESSEL,
			ANAKTUELLEEBENE, ANZIELEBENE, ANSTORNID, ANKOMMENTAR,
			ANSOLLZEIT, ANFEIERTAG, ANSAMSTAG, ANSONNTAG
		) VALUES (
			@p1, @p2, @p3, @p4, @p5,
			@p6, @p7, @p8, @p9,
			@p10, @p11, @p12, @p13
		)`
	id, err := s.insertReturningID(
		ctx, tx, q,
		req.Employee.CompanyID, req.Employee.EmployeeNo,
		formatSQLDate(req.FromDate), formatSQLDate(req.ToDate),
		strings.TrimSpace(req.BookingCode),
		int(req.CurrentLevel), int(req.TargetLevel),
		cancelID, req.Comment,
		boolToSmallInt(req.OnlyTargetDays), boolToSmallInt(req.IncludeHolidays),
		boolToSmallInt(req.IncludeSaturday), boolToSmallInt(req.IncludeSunday),
	)
	if err != nil {
		return 0, fmt.Errorf("insert ANTRAEGE: %w", err)
	}
	return id, nil
}

// GetAbsenceRequest fetches one ANTRAEGE record by ANID.
func (s *Store) GetAbsenceRequest(ctx context.Context, tx Executor, id int64) (domain.AbsenceRequest, error) {
	const q = `
		SELECT ANID, ANFINR, ANPENR, ANDATUMVON, ANDATUMBIS, COALESCE(ANBUCHUNGSSCHLUESSEL, ''),
		       ANAKTUELLEEBENE, ANZIELEBENE, ANSTORNID, COALESCE(ANKOMMENTAR, ''),
		       COALESCE(ANSOLLZEIT, 1), COALESCE(ANFEIERTAG, 0), COALESCE(ANSAMSTAG, 0), COALESCE(ANSONNTAG, 0)
		FROM ANTRAEGE
		WHERE ANID = @p1`
	var r domain.AbsenceRequest
	var penr sql.NullFloat64
	var fromRaw, toRaw any
	var curLvl, tgtLvl int
	var cancelID sql.NullInt64
	var soll, hol, sat, sun int
	err := s.queryRow(ctx, tx, q, id).Scan(
		&r.ID, &r.Employee.CompanyID, &penr, &fromRaw, &toRaw, &r.BookingCode,
		&curLvl, &tgtLvl, &cancelID, &r.Comment,
		&soll, &hol, &sat, &sun,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.AbsenceRequest{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.AbsenceRequest{}, fmt.Errorf("query ANTRAEGE %d: %w", id, err)
	}
	r.Employee.EmployeeNo = floatToInt(penr)
	r.FromDate = parseSQLTime(fromRaw)
	r.ToDate = parseSQLTime(toRaw)
	r.BookingCode = strings.TrimSpace(r.BookingCode)
	r.CurrentLevel = domain.WorkflowLevel(curLvl)
	r.TargetLevel = domain.WorkflowLevel(tgtLvl)
	if cancelID.Valid {
		v := cancelID.Int64
		r.CancelTargetID = &v
	}
	r.OnlyTargetDays = soll != 0
	r.IncludeHolidays = hol != 0
	r.IncludeSaturday = sat != 0
	r.IncludeSunday = sun != 0
	return r, nil
}

// TransitionAbsenceRequest atomically advances ANAKTUELLEEBENE using optimistic locking
// (returning [domain.ErrConflict] if the current level changed concurrently) and appends
// an audit row to ANTRAGBEARBEITUNGHISTORY.
func (s *Store) TransitionAbsenceRequest(
	ctx context.Context,
	tx Executor,
	id int64,
	expectedFrom, nextLevel domain.WorkflowLevel,
	actorWebID int,
	comment string,
	at time.Time,
) error {
	const upd = `UPDATE ANTRAEGE SET ANAKTUELLEEBENE = @p1 WHERE ANID = @p2 AND ANAKTUELLEEBENE = @p3`
	const hist = `INSERT INTO ANTRAGBEARBEITUNGHISTORY (ABHANTRAGSID, ABHBEARBEITER, ABHEBENE, ABHDATUM, ABHKOMMENTAR) VALUES (@p1, @p2, @p3, @p4, @p5)`
	return s.transitionWorkflow(ctx, tx, upd, hist, id, expectedFrom, nextLevel, actorWebID, comment, at)
}

// CreateBookingCorrection inserts a BUCHUNGSANTRAEGE header and its child interval/break edits.
func (s *Store) CreateBookingCorrection(ctx context.Context, tx Executor, req domain.BookingCorrectionRequest) (int64, error) {
	if err := req.Validate(); err != nil {
		return 0, fmt.Errorf("validate booking correction: %w", err)
	}
	const hdr = `
		INSERT INTO BUCHUNGSANTRAEGE (BAFINR, BAPENR, BATAG, BAAKTUELLEEBENE, BAKOMMENTAR)
		VALUES (@p1, @p2, @p3, @p4, @p5)`
	id, err := s.insertReturningID(
		ctx, tx, hdr,
		req.Employee.CompanyID, req.Employee.EmployeeNo,
		formatSQLDate(req.Day), int(req.CurrentLevel), req.Comment,
	)
	if err != nil {
		return 0, fmt.Errorf("insert BUCHUNGSANTRAEGE: %w", err)
	}

	const tagIns = `
		INSERT INTO BUCHUNGSANTRAEGETAG (BATBAID, BATORIGLNR, BATLKZ, BATFT, BATAK, BATAG, BATBS, BATBEM)
		VALUES (@p1, @p2, @p3, @p4, @p5, @p6, @p7, @p8)`
	for _, iv := range req.Intervals {
		if _, err := s.execWrite(
			ctx, tx, tagIns,
			id, iv.OrigSeqNo, boolToSmallInt(iv.Deleted), boolToSmallInt(iv.NextDay),
			iv.CalcIn, iv.CalcOut, iv.BookingCode, iv.Note,
		); err != nil {
			return 0, fmt.Errorf("insert BUCHUNGSANTRAEGETAG: %w", err)
		}
	}

	const pauseIns = `
		INSERT INTO BUCHUNGSANTRAEGEPAUSE (BAPBAID, BAPORIGLNR, BAPLKZ, BAPVON, BAPBIS, BAPBEM)
		VALUES (@p1, @p2, @p3, @p4, @p5, @p6)`
	for _, br := range req.Breaks {
		if _, err := s.execWrite(
			ctx, tx, pauseIns,
			id, br.OrigSeqNo, boolToSmallInt(br.Deleted), br.FromHHMM, br.ToHHMM, br.Note,
		); err != nil {
			return 0, fmt.Errorf("insert BUCHUNGSANTRAEGEPAUSE: %w", err)
		}
	}
	return id, nil
}

// GetBookingCorrection fetches a BUCHUNGSANTRAEGE header by BAID.
func (s *Store) GetBookingCorrection(ctx context.Context, tx Executor, id int64) (domain.BookingCorrectionRequest, error) {
	const q = `
		SELECT BAID, BAFINR, BAPENR, BATAG, BAAKTUELLEEBENE, COALESCE(BAKOMMENTAR, '')
		FROM BUCHUNGSANTRAEGE
		WHERE BAID = @p1`
	var r domain.BookingCorrectionRequest
	var penr sql.NullFloat64
	var dayRaw any
	var lvl int
	err := s.queryRow(ctx, tx, q, id).Scan(&r.ID, &r.Employee.CompanyID, &penr, &dayRaw, &lvl, &r.Comment)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.BookingCorrectionRequest{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.BookingCorrectionRequest{}, fmt.Errorf("query BUCHUNGSANTRAEGE %d: %w", id, err)
	}
	r.Employee.EmployeeNo = floatToInt(penr)
	r.Day = parseSQLTime(dayRaw)
	r.CurrentLevel = domain.WorkflowLevel(lvl)
	return r, nil
}

// TransitionBookingCorrection atomically advances BAAKTUELLEEBENE with optimistic locking
// and appends an audit row to BUCHUNGSANTRAEGEHISTORY.
func (s *Store) TransitionBookingCorrection(
	ctx context.Context,
	tx Executor,
	id int64,
	expectedFrom, nextLevel domain.WorkflowLevel,
	actorWebID int,
	comment string,
	at time.Time,
) error {
	const upd = `UPDATE BUCHUNGSANTRAEGE SET BAAKTUELLEEBENE = @p1 WHERE BAID = @p2 AND BAAKTUELLEEBENE = @p3`
	const hist = `INSERT INTO BUCHUNGSANTRAEGEHISTORY (BAHBAID, BAHBEARBEITER, BAHEBENE, BAHDATUM, BAHKOMMENTAR) VALUES (@p1, @p2, @p3, @p4, @p5)`
	return s.transitionWorkflow(ctx, tx, upd, hist, id, expectedFrom, nextLevel, actorWebID, comment, at)
}

func (s *Store) transitionWorkflow(
	ctx context.Context,
	tx Executor,
	updQuery, histQuery string,
	id int64,
	expectedFrom, nextLevel domain.WorkflowLevel,
	actorWebID int,
	comment string,
	at time.Time,
) error {
	if err := domain.ValidateTransition(expectedFrom, nextLevel); err != nil {
		return fmt.Errorf("validate workflow transition: %w", err)
	}
	if err := s.execAffectingOne(ctx, tx, updQuery, int(nextLevel), id, int(expectedFrom)); err != nil {
		return err
	}
	if _, err := s.execWrite(ctx, tx, histQuery, id, actorWebID, int(nextLevel), formatSQLDateTime(at), comment); err != nil {
		return fmt.Errorf("insert workflow history: %w", err)
	}
	return nil
}
