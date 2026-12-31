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

// EmployeeFilter restricts ListEmployees queries.
type EmployeeFilter struct {
	CompanyID       int
	Department      string
	CostCenter      string
	ActiveOnly      bool
	Search          string
	VacationGroupID int
	Page            PageRequest
}

func resolveEmployeeOrderBy(sortBy, sortDir string) string {
	dir := normalizeSortDir(sortDir)
	switch strings.ToLower(strings.TrimSpace(sortBy)) {
	case "employee_no", "penr":
		return "p.PEFINR ASC, p.PENR " + dir
	case "department", "peabt":
		return "p.PEABT " + dir + ", p.PENAME ASC, p.PENR ASC"
	case "hire_date", "peein":
		return "p.PEEIN " + dir + ", p.PENR ASC"
	default:
		return "p.PENAME " + dir + ", p.PEVNAME " + dir + ", p.PENR ASC"
	}
}

// GetCurrentEmployee returns the latest effective-dated PERSONAL slice as of asOf.
func (s *Store) GetCurrentEmployee(
	ctx context.Context,
	tx Executor,
	key domain.EmployeeKey,
	asOf time.Time,
) (domain.Employee, error) {
	if err := key.Validate(); err != nil {
		return domain.Employee{}, fmt.Errorf("validate employee key: %w", err)
	}
	const q = `
		SELECT p.PEFINR, p.PENR, p.PEGUELTIG_AB, COALESCE(p.PEVNAME, ''), COALESCE(p.PENAME, ''),
		       COALESCE(p.PEMAIL, ''), p.PEAKTIV, p.PEEIN, p.PEAUS, p.PEGEB,
		       COALESCE(p.PEABT, ''), COALESCE(p.PEKST, ''), COALESCE(p.PEGRP, ''),
		       COALESCE(p.PEAUSWEIS, ''), COALESCE(p.PETERMINAL, ''),
		       COALESCE(p.PETARIF, 0), COALESCE(p.PEUG, 0), COALESCE(p.PEFEIER, 0)
		FROM PERSONAL p
		WHERE p.PEFINR = @p1 AND p.PENR = @p2 AND p.PEGUELTIG_AB <= @p3
		ORDER BY p.PEGUELTIG_AB DESC`

	rows, err := s.queryRows(ctx, tx, q, key.CompanyID, key.EmployeeNo, formatSQLDate(asOf))
	if err != nil {
		return domain.Employee{}, fmt.Errorf("query current employee: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if rErr := rows.Err(); rErr != nil {
			return domain.Employee{}, fmt.Errorf("iterate current employee: %w", rErr)
		}
		return domain.Employee{}, domain.ErrNotFound
	}
	emp, err := scanEmployee(rows)
	if err != nil {
		return domain.Employee{}, err
	}
	return emp, nil
}

// ListEmployees returns current effective-dated employees matching filter with bounded pagination.
func (s *Store) ListEmployees(
	ctx context.Context,
	tx Executor,
	filter EmployeeFilter,
	asOf time.Time,
) ([]domain.Employee, error) {
	page := filter.Page.Normalized()
	var conds []string
	args := make([]any, 0, 8)
	addArg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("@p%d", len(args))
	}

	asOfPH := addArg(formatSQLDate(asOf))
	conds = append(conds,
		"p.PEGUELTIG_AB = (SELECT MAX(p2.PEGUELTIG_AB) FROM PERSONAL p2 WHERE p2.PEFINR = p.PEFINR AND p2.PENR = p.PENR AND p2.PEGUELTIG_AB <= "+asOfPH+")",
	)
	if filter.CompanyID > 0 {
		conds = append(conds, "p.PEFINR = "+addArg(filter.CompanyID))
	}
	if filter.ActiveOnly {
		conds = append(conds, "p.PEAKTIV = 1")
	}
	if dept := strings.TrimSpace(filter.Department); dept != "" {
		conds = append(conds, "p.PEABT = "+addArg(dept))
	}
	if kst := strings.TrimSpace(filter.CostCenter); kst != "" {
		conds = append(conds, "p.PEKST = "+addArg(kst))
	}
	if filter.VacationGroupID > 0 {
		conds = append(conds, "p.PEUG = "+addArg(filter.VacationGroupID))
	}
	if qStr := strings.TrimSpace(filter.Search); qStr != "" {
		like := "%" + strings.ToLower(qStr) + "%"
		ph := addArg(like)
		conds = append(conds, "(LOWER(COALESCE(p.PENAME, '')) LIKE "+ph+" OR LOWER(COALESCE(p.PEVNAME, '')) LIKE "+ph+" OR LOWER(COALESCE(p.PEMAIL, '')) LIKE "+ph+")")
	}

	offsetIdx := len(args) + 1
	limitIdx := len(args) + pageLimitIdxDelta
	args = append(args, page.Offset, page.Limit)

	query := `SELECT p.PEFINR, p.PENR, p.PEGUELTIG_AB, COALESCE(p.PEVNAME, ''), COALESCE(p.PENAME, ''),
	                 COALESCE(p.PEMAIL, ''), p.PEAKTIV, p.PEEIN, p.PEAUS, p.PEGEB,
	                 COALESCE(p.PEABT, ''), COALESCE(p.PEKST, ''), COALESCE(p.PEGRP, ''),
	                 COALESCE(p.PEAUSWEIS, ''), COALESCE(p.PETERMINAL, ''),
	                 COALESCE(p.PETARIF, 0), COALESCE(p.PEUG, 0), COALESCE(p.PEFEIER, 0)
	          FROM PERSONAL p
	          WHERE ` + strings.Join(conds, " AND ") +
		" ORDER BY " + resolveEmployeeOrderBy(page.SortBy, page.SortDir) +
		" " + s.h.Dialect().PaginationClause(offsetIdx, limitIdx)

	rows, err := s.queryRows(ctx, tx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list employees: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]domain.Employee, 0, page.Limit)
	for rows.Next() {
		emp, scanErr := scanEmployee(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, emp)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate employees: %w", err)
	}
	return out, nil
}

// UpsertEmployeeSlice inserts or updates an effective-dated PERSONAL slice.
func (s *Store) UpsertEmployeeSlice(ctx context.Context, tx Executor, emp domain.Employee) error {
	if err := emp.Validate(); err != nil {
		return fmt.Errorf("validate employee: %w", err)
	}
	var termVal any
	if emp.TerminationDate != nil {
		termVal = formatSQLDate(*emp.TerminationDate)
	}
	var birthVal any
	if emp.BirthDate != nil {
		birthVal = formatSQLDate(*emp.BirthDate)
	}

	const upd = `
		UPDATE PERSONAL
		SET PEVNAME = @p4, PENAME = @p5, PEMAIL = @p6, PEAKTIV = @p7,
		    PEEIN = @p8, PEAUS = @p9, PEGEB = @p10,
		    PEABT = @p11, PEKST = @p12, PEGRP = @p13,
		    PEAUSWEIS = @p14, PETERMINAL = @p15,
		    PETARIF = @p16, PEUG = @p17, PEFEIER = @p18
		WHERE PEFINR = @p1 AND PENR = @p2 AND PEGUELTIG_AB = @p3`
	args := []any{
		emp.Key.CompanyID, emp.Key.EmployeeNo, formatSQLDate(emp.ValidFrom),
		emp.FirstName, emp.LastName, emp.Email, boolToSmallInt(emp.Active),
		formatSQLDate(emp.HireDate), termVal, birthVal,
		emp.Department, emp.CostCenter, emp.Group,
		emp.BadgeNo, emp.TerminalGroup,
		emp.TariffID, emp.VacationGroupID, emp.HolidayGroupID,
	}
	res, err := s.execWrite(ctx, tx, upd, args...)
	if err != nil {
		return fmt.Errorf("update employee slice: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("employee slice rows affected: %w", err)
	}
	if affected > 0 {
		return nil
	}

	const ins = `
		INSERT INTO PERSONAL (
			PEFINR, PENR, PEGUELTIG_AB, PEVNAME, PENAME, PEMAIL, PEAKTIV,
			PEEIN, PEAUS, PEGEB, PEABT, PEKST, PEGRP, PEAUSWEIS, PETERMINAL,
			PETARIF, PEUG, PEFEIER
		) VALUES (
			@p1, @p2, @p3, @p4, @p5, @p6, @p7,
			@p8, @p9, @p10, @p11, @p12, @p13, @p14, @p15,
			@p16, @p17, @p18
		)`
	if _, err := s.execWrite(ctx, tx, ins, args...); err != nil {
		return fmt.Errorf("insert employee slice: %w", err)
	}
	return nil
}

// DeleteEmployeeSlice removes a specific effective-dated PERSONAL slice.
func (s *Store) DeleteEmployeeSlice(ctx context.Context, tx Executor, key domain.EmployeeKey, validFrom time.Time) error {
	if err := key.Validate(); err != nil {
		return fmt.Errorf("validate employee key: %w", err)
	}
	const q = `DELETE FROM PERSONAL WHERE PEFINR = @p1 AND PENR = @p2 AND PEGUELTIG_AB = @p3`
	if _, err := s.execWrite(ctx, tx, q, key.CompanyID, key.EmployeeNo, formatSQLDate(validFrom)); err != nil {
		return fmt.Errorf("delete employee slice: %w", err)
	}
	return nil
}

// GetEmployeeByEmail resolves the current effective-dated active employee matching email.
func (s *Store) GetEmployeeByEmail(ctx context.Context, tx Executor, email string) (domain.Employee, error) {
	mail := strings.TrimSpace(email)
	if mail == "" {
		return domain.Employee{}, domain.ErrNotFound
	}
	const q = `
		SELECT p.PEFINR, p.PENR, p.PEGUELTIG_AB, COALESCE(p.PEVNAME, ''), COALESCE(p.PENAME, ''),
		       COALESCE(p.PEMAIL, ''), p.PEAKTIV, p.PEEIN, p.PEAUS, p.PEGEB,
		       COALESCE(p.PEABT, ''), COALESCE(p.PEKST, ''), COALESCE(p.PEGRP, ''),
		       COALESCE(p.PEAUSWEIS, ''), COALESCE(p.PETERMINAL, ''),
		       COALESCE(p.PETARIF, 0), COALESCE(p.PEUG, 0), COALESCE(p.PEFEIER, 0)
		FROM PERSONAL p
		WHERE LOWER(COALESCE(p.PEMAIL, '')) = LOWER(@p1) AND p.PEAKTIV = 1
		ORDER BY p.PEGUELTIG_AB DESC`
	rows, err := s.queryRows(ctx, tx, q, mail)
	if err != nil {
		return domain.Employee{}, fmt.Errorf("query employee by email: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if rErr := rows.Err(); rErr != nil {
			return domain.Employee{}, fmt.Errorf("iterate employee by email: %w", rErr)
		}
		return domain.Employee{}, domain.ErrNotFound
	}
	return scanEmployee(rows)
}

// GetWebUserByUsername resolves a legacy WEBBENUTZER record by case-insensitive WBNAME.
func (s *Store) GetWebUserByUsername(ctx context.Context, tx Executor, username string) (domain.WebUser, error) {
	const q = `
		SELECT WBID, WBFINR, WBPENR, COALESCE(WBNAME, ''), WBAKTIV, COALESCE(WBROLLE, 0)
		FROM WEBBENUTZER
		WHERE LOWER(WBNAME) = LOWER(@p1)`
	var u domain.WebUser
	var penr sql.NullFloat64
	var active int
	err := s.queryRow(ctx, tx, q, strings.TrimSpace(username)).Scan(
		&u.ID, &u.Employee.CompanyID, &penr, &u.Username, &active, &u.RoleID,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.WebUser{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.WebUser{}, fmt.Errorf("query web user: %w", err)
	}
	u.Employee.EmployeeNo = floatToInt(penr)
	u.Active = active != 0
	return u, nil
}

// ListApprovalRules returns ordered WEBFREIGABENEU levels for an employee and workflow module.
func (s *Store) ListApprovalRules(
	ctx context.Context,
	tx Executor,
	emp domain.EmployeeKey,
	mod domain.ApprovalModule,
) ([]domain.ApprovalRule, error) {
	const q = `
		SELECT WBFFINR, WBFPENR, WBFMODUL, WBFEBENE, WBFVORGESETZTER,
		       COALESCE(WBFVERTRETER, 0), COALESCE(WBFNURANTRAEGE, 0), COALESCE(WBFSOLLZEITPRUEFEN, 0)
		FROM WEBFREIGABENEU
		WHERE WBFFINR = @p1 AND WBFPENR = @p2 AND WBFMODUL = @p3
		ORDER BY WBFEBENE ASC`
	rows, err := s.queryRows(ctx, tx, q, emp.CompanyID, emp.EmployeeNo, int(mod))
	if err != nil {
		return nil, fmt.Errorf("list approval rules: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []domain.ApprovalRule
	for rows.Next() {
		var r domain.ApprovalRule
		var modInt, onlyReq, checkTarget int
		if scanErr := rows.Scan(
			&r.Employee.CompanyID, &r.Employee.EmployeeNo, &modInt, &r.Level,
			&r.ApproverID, &r.SubstituteID, &onlyReq, &checkTarget,
		); scanErr != nil {
			return nil, fmt.Errorf("scan approval rule: %w", scanErr)
		}
		r.Module = domain.ApprovalModule(modInt)
		r.RequestsOnly = onlyReq != 0
		r.CheckTargetHr = checkTarget != 0
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate approval rules: %w", err)
	}
	return out, nil
}

// ReplaceApprovalRules replaces all approval chain rules for (emp, mod) inside the caller's transaction.
func (s *Store) ReplaceApprovalRules(
	ctx context.Context,
	tx Executor,
	emp domain.EmployeeKey,
	mod domain.ApprovalModule,
	rules []domain.ApprovalRule,
) error {
	for _, r := range rules {
		if err := r.Validate(); err != nil {
			return fmt.Errorf("validate approval rule: %w", err)
		}
	}
	const del = `DELETE FROM WEBFREIGABENEU WHERE WBFFINR = @p1 AND WBFPENR = @p2 AND WBFMODUL = @p3`
	if _, err := s.execWrite(ctx, tx, del, emp.CompanyID, emp.EmployeeNo, int(mod)); err != nil {
		return fmt.Errorf("clear approval rules: %w", err)
	}
	const ins = `
		INSERT INTO WEBFREIGABENEU (
			WBFFINR, WBFPENR, WBFMODUL, WBFEBENE, WBFVORGESETZTER,
			WBFVERTRETER, WBFNURANTRAEGE, WBFSOLLZEITPRUEFEN
		) VALUES (@p1, @p2, @p3, @p4, @p5, @p6, @p7, @p8)`
	for _, r := range rules {
		if _, err := s.execWrite(
			ctx, tx, ins,
			emp.CompanyID, emp.EmployeeNo, int(mod), r.Level, r.ApproverID,
			r.SubstituteID, boolToSmallInt(r.RequestsOnly), boolToSmallInt(r.CheckTargetHr),
		); err != nil {
			return fmt.Errorf("insert approval rule level %d: %w", r.Level, err)
		}
	}
	return nil
}

// ListManagedEmployees returns distinct employees for whom approverWebID is primary or substitute approver.
func (s *Store) ListManagedEmployees(
	ctx context.Context,
	tx Executor,
	approverWebID int,
	mod domain.ApprovalModule,
) ([]domain.EmployeeKey, error) {
	const q = `
		SELECT DISTINCT WBFFINR, WBFPENR
		FROM WEBFREIGABENEU
		WHERE WBFMODUL = @p1 AND (WBFVORGESETZTER = @p2 OR WBFVERTRETER = @p2)
		ORDER BY WBFFINR ASC, WBFPENR ASC`
	rows, err := s.queryRows(ctx, tx, q, int(mod), approverWebID)
	if err != nil {
		return nil, fmt.Errorf("list managed employees: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []domain.EmployeeKey
	for rows.Next() {
		var k domain.EmployeeKey
		if scanErr := rows.Scan(&k.CompanyID, &k.EmployeeNo); scanErr != nil {
			return nil, fmt.Errorf("scan managed employee: %w", scanErr)
		}
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate managed employees: %w", err)
	}
	return out, nil
}

// EnqueueBadgeSync inserts (emp) into AUSWEISWARTESCHLANGE so seki's sync_trigger pushes the badge.
func (s *Store) EnqueueBadgeSync(ctx context.Context, tx Executor, emp domain.EmployeeKey) error {
	if err := emp.Validate(); err != nil {
		return fmt.Errorf("validate employee key: %w", err)
	}
	const q = `INSERT INTO AUSWEISWARTESCHLANGE (AWFINR, AWPENR) VALUES (@p1, @p2)`
	if _, err := s.execWrite(ctx, tx, q, emp.CompanyID, emp.EmployeeNo); err != nil {
		return fmt.Errorf("enqueue badge sync: %w", err)
	}
	return nil
}

// SetSyncFlag sets dbo.FLAGS (5555 or 5556) to 'TRUE' to trigger seki terminal synchronization.
func (s *Store) SetSyncFlag(ctx context.Context, tx Executor, flag domain.SyncFlag) error {
	const upd = `UPDATE FLAGS SET FLW = 'TRUE' WHERE FLNR = @p1`
	res, err := s.execWrite(ctx, tx, upd, int(flag))
	if err != nil {
		return fmt.Errorf("update sync flag %d: %w", flag, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("sync flag rows affected: %w", err)
	}
	if affected > 0 {
		return nil
	}
	const ins = `INSERT INTO FLAGS (FLNR, FLW) VALUES (@p1, 'TRUE')`
	if _, err := s.execWrite(ctx, tx, ins, int(flag)); err != nil {
		return fmt.Errorf("insert sync flag %d: %w", flag, err)
	}
	return nil
}

func scanEmployee(rows *sql.Rows) (domain.Employee, error) {
	var e domain.Employee
	var penr sql.NullFloat64
	var validRaw, hireRaw, termRaw, birthRaw any
	var active int
	if err := rows.Scan(
		&e.Key.CompanyID, &penr, &validRaw, &e.FirstName, &e.LastName,
		&e.Email, &active, &hireRaw, &termRaw, &birthRaw,
		&e.Department, &e.CostCenter, &e.Group,
		&e.BadgeNo, &e.TerminalGroup,
		&e.TariffID, &e.VacationGroupID, &e.HolidayGroupID,
	); err != nil {
		return domain.Employee{}, fmt.Errorf("scan employee: %w", err)
	}
	e.Key.EmployeeNo = floatToInt(penr)
	e.ValidFrom = parseSQLTime(validRaw)
	e.HireDate = parseSQLTime(hireRaw)
	e.TerminationDate = nullableTerminationDate(termRaw)
	if bd := parseSQLTime(birthRaw); !bd.IsZero() && bd.Year() > noExpiryYear {
		e.BirthDate = &bd
	}
	e.Active = active != 0
	return e, nil
}
