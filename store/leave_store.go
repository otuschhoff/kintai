package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/otuschhoff/kintai/domain"
)

// GetVacationBalance returns the URLAUB row for (emp, year) converted to deterministic [domain.CentiDays].
func (s *Store) GetVacationBalance(
	ctx context.Context,
	tx Executor,
	emp domain.EmployeeKey,
	year int,
) (domain.VacationBalance, error) {
	if err := emp.Validate(); err != nil {
		return domain.VacationBalance{}, fmt.Errorf("validate employee key: %w", err)
	}
	const q = `
		SELECT URFINR, URPENR, URJAHR, URRVJ, URVG, URKO, URAN, URVERFR, URGE, URGP, URREST, COALESCE(URAEND, '')
		FROM URLAUB
		WHERE URFINR = @p1 AND URPENR = @p2 AND URJAHR = @p3`
	var b domain.VacationBalance
	var penr, rvj, vg, ko, an, verfr, ge, gp, rest sql.NullFloat64
	err := s.queryRow(ctx, tx, q, emp.CompanyID, emp.EmployeeNo, year).Scan(
		&b.Employee.CompanyID, &penr, &b.Year,
		&rvj, &vg, &ko, &an, &verfr, &ge, &gp, &rest, &b.ModifiedBy,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.VacationBalance{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.VacationBalance{}, fmt.Errorf("query URLAUB: %w", err)
	}
	b.Employee.EmployeeNo = floatToInt(penr)
	b.CarryOver = floatToCentiDays(rvj)
	b.BaseEntitlement = floatToCentiDays(vg)
	b.Adjustments = floatToCentiDays(ko)
	b.AnnualEntitlement = floatToCentiDays(an)
	b.Expired = floatToCentiDays(verfr)
	b.Taken = floatToCentiDays(ge)
	b.Planned = floatToCentiDays(gp)
	b.Remaining = floatToCentiDays(rest)
	return b, nil
}

// UpsertVacationBalance inserts or updates a URLAUB annual balance row.
func (s *Store) UpsertVacationBalance(ctx context.Context, tx Executor, b domain.VacationBalance) error {
	if err := b.Employee.Validate(); err != nil {
		return fmt.Errorf("validate employee key: %w", err)
	}
	args := []any{
		b.Employee.CompanyID, b.Employee.EmployeeNo, b.Year,
		centiDaysToFloat(b.CarryOver), centiDaysToFloat(b.BaseEntitlement),
		centiDaysToFloat(b.Adjustments), centiDaysToFloat(b.AnnualEntitlement),
		centiDaysToFloat(b.Expired), centiDaysToFloat(b.Taken),
		centiDaysToFloat(b.Planned), centiDaysToFloat(b.Remaining),
		b.ModifiedBy,
	}
	const upd = `
		UPDATE URLAUB
		SET URRVJ = @p4, URVG = @p5, URKO = @p6, URAN = @p7,
		    URVERFR = @p8, URGE = @p9, URGP = @p10, URREST = @p11, URAEND = @p12
		WHERE URFINR = @p1 AND URPENR = @p2 AND URJAHR = @p3`
	res, err := s.execWrite(ctx, tx, upd, args...)
	if err != nil {
		return fmt.Errorf("update URLAUB: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("URLAUB rows affected: %w", err)
	}
	if affected > 0 {
		return nil
	}
	const ins = `
		INSERT INTO URLAUB (
			URFINR, URPENR, URJAHR, URRVJ, URVG, URKO, URAN, URVERFR, URGE, URGP, URREST, URAEND
		) VALUES (
			@p1, @p2, @p3, @p4, @p5, @p6, @p7, @p8, @p9, @p10, @p11, @p12
		)`
	if _, err := s.execWrite(ctx, tx, ins, args...); err != nil {
		return fmt.Errorf("insert URLAUB: %w", err)
	}
	return nil
}

// GetVacationGroup loads a vacation policy group (URLAUBSGRUPPENBEZ) and all its rules (URLAUBSGRUPPEN).
func (s *Store) GetVacationGroup(ctx context.Context, tx Executor, groupID int) (domain.VacationGroup, error) {
	const q = `SELECT UBLNR, COALESCE(UBBEZGR, ''), COALESCE(UBVERFALL, '') FROM URLAUBSGRUPPENBEZ WHERE UBLNR = @p1`
	var g domain.VacationGroup
	var expiryRaw string
	err := s.queryRow(ctx, tx, q, groupID).Scan(&g.ID, &g.Name, &expiryRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.VacationGroup{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.VacationGroup{}, fmt.Errorf("query URLAUBSGRUPPENBEZ %d: %w", groupID, err)
	}
	exp, err := domain.ParseExpiryDDMM(expiryRaw)
	if err != nil {
		return domain.VacationGroup{}, fmt.Errorf("parse UBVERFALL for group %d: %w", groupID, err)
	}
	g.Expiry = exp

	const rq = `
		SELECT UGLNR, UGAB, COALESCE(UGDA, 0), UGTAGE, COALESCE(UGHART, 0)
		FROM URLAUBSGRUPPEN
		WHERE UGLNR = @p1
		ORDER BY UGAB ASC`
	rows, err := s.queryRows(ctx, tx, rq, groupID)
	if err != nil {
		return domain.VacationGroup{}, fmt.Errorf("list URLAUBSGRUPPEN %d: %w", groupID, err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var r domain.VacationRule
		var da, hart int
		var tage sql.NullFloat64
		if scanErr := rows.Scan(&r.GroupID, &r.Threshold, &da, &tage, &hart); scanErr != nil {
			return domain.VacationGroup{}, fmt.Errorf("scan URLAUBSGRUPPEN: %w", scanErr)
		}
		r.IsTenure = da != 0
		r.HardCutoff = hart != 0
		r.Days = floatToCentiDays(tage)
		if tage.Valid {
			r.CutoffParam = int(math.Round(tage.Float64))
		}
		g.Rules = append(g.Rules, r)
	}
	if err := rows.Err(); err != nil {
		return domain.VacationGroup{}, fmt.Errorf("iterate URLAUBSGRUPPEN: %w", err)
	}
	return g, nil
}

// ListVacationAdjustments returns all URLAUBSKORREKTUR rows for (emp, year).
func (s *Store) ListVacationAdjustments(
	ctx context.Context,
	tx Executor,
	emp domain.EmployeeKey,
	year int,
) ([]domain.VacationAdjustment, error) {
	if err := emp.Validate(); err != nil {
		return nil, fmt.Errorf("validate employee key: %w", err)
	}
	const q = `
		SELECT FINR, PENR, Jahr, Wert, COALESCE(Benutzer, ''), Datum, COALESCE(Bemerkung, '')
		FROM URLAUBSKORREKTUR
		WHERE FINR = @p1 AND PENR = @p2 AND Jahr = @p3
		ORDER BY Datum ASC`
	rows, err := s.queryRows(ctx, tx, q, emp.CompanyID, emp.EmployeeNo, year)
	if err != nil {
		return nil, fmt.Errorf("list URLAUBSKORREKTUR: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []domain.VacationAdjustment
	for rows.Next() {
		var a domain.VacationAdjustment
		var wert sql.NullFloat64
		var dtRaw any
		if scanErr := rows.Scan(
			&a.Employee.CompanyID, &a.Employee.EmployeeNo, &a.Year, &wert, &a.Actor, &dtRaw, &a.Reason,
		); scanErr != nil {
			return nil, fmt.Errorf("scan URLAUBSKORREKTUR: %w", scanErr)
		}
		a.Delta = floatToCentiDays(wert)
		a.Timestamp = parseSQLTime(dtRaw)
		a.Reason = strings.TrimSpace(a.Reason)
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate URLAUBSKORREKTUR: %w", err)
	}
	return out, nil
}

// InsertVacationAdjustment appends an audited HR adjustment row to URLAUBSKORREKTUR.
func (s *Store) InsertVacationAdjustment(ctx context.Context, tx Executor, adj domain.VacationAdjustment) error {
	if err := adj.Validate(); err != nil {
		return fmt.Errorf("validate vacation adjustment: %w", err)
	}
	const q = `
		INSERT INTO URLAUBSKORREKTUR (FINR, PENR, Jahr, Wert, Benutzer, Datum, Bemerkung)
		VALUES (@p1, @p2, @p3, @p4, @p5, @p6, @p7)`
	_, err := s.execWrite(
		ctx, tx, q,
		adj.Employee.CompanyID, adj.Employee.EmployeeNo, adj.Year,
		centiDaysToFloat(adj.Delta), adj.Actor, formatSQLDateTime(adj.Timestamp), adj.Reason,
	)
	if err != nil {
		return fmt.Errorf("insert URLAUBSKORREKTUR: %w", err)
	}
	return nil
}
