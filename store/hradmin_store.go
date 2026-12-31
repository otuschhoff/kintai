package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/otuschhoff/kintai/domain"
)

// InsertBulkBookingAudit records a row in SAMMELBUCHUNGEN for HR bulk absence/calendar operations.
func (s *Store) InsertBulkBookingAudit(
	ctx context.Context,
	tx Executor,
	actor string,
	emp domain.EmployeeKey,
	day time.Time,
	oldCode, newCode, note string,
) error {
	if err := emp.Validate(); err != nil {
		return fmt.Errorf("validate employee key: %w", err)
	}
	const q = `
		INSERT INTO SAMMELBUCHUNGEN (SAUSER, SAFINR, SAPENR, SATAG, SALNR, SAALTBS1, SANEUBS1, SATEXT)
		VALUES (@p1, @p2, @p3, @p4, 1, @p5, @p6, @p7)`
	if _, err := s.execWrite(
		ctx, tx, q,
		actor, emp.CompanyID, emp.EmployeeNo, formatSQLDate(day), oldCode, newCode, note,
	); err != nil {
		return fmt.Errorf("insert SAMMELBUCHUNGEN: %w", err)
	}
	return nil
}

// ListAZGAlerts returns Working-Hours Act violation records from AZGBEARBEITUNGEN within [from .. to].
func (s *Store) ListAZGAlerts(
	ctx context.Context,
	tx Executor,
	from, to time.Time,
	page PageRequest,
) ([]domain.AZGAlert, error) {
	p := page.Normalized()
	q := `SELECT AZGFINR, AZGPENR, AZGTAG, AZGZEIT
	      FROM AZGBEARBEITUNGEN
	      WHERE AZGTAG >= @p1 AND AZGTAG <= @p2
	      ORDER BY AZGTAG DESC, AZGZEIT DESC ` +
		s.h.Dialect().PaginationClause(pageOffsetParam3, pageLimitParam4)
	rows, err := s.queryRows(ctx, tx, q, formatSQLDate(from), formatSQLDate(to), p.Offset, p.Limit)
	if err != nil {
		return nil, fmt.Errorf("list AZGBEARBEITUNGEN: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]domain.AZGAlert, 0, p.Limit)
	for rows.Next() {
		var a domain.AZGAlert
		var penr sql.NullFloat64
		var tagRaw, zeitRaw any
		if scanErr := rows.Scan(&a.Employee.CompanyID, &penr, &tagRaw, &zeitRaw); scanErr != nil {
			return nil, fmt.Errorf("scan AZGBEARBEITUNGEN: %w", scanErr)
		}
		a.Employee.EmployeeNo = floatToInt(penr)
		a.Day = parseSQLTime(tagRaw)
		a.RecordedAt = parseSQLTime(zeitRaw)
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate AZGBEARBEITUNGEN: %w", err)
	}
	return out, nil
}

// EnqueueDigestNotification inserts a workflow notification into SAMMELEMAIL and SAMMELEMAILEMPFAENGER
// for seki's digest_mailer worker when notify.mode == "queue_db".
func (s *Store) EnqueueDigestNotification(
	ctx context.Context,
	tx Executor,
	requestID int64,
	isAbsence bool,
	recipientWebIDs []int,
) error {
	if len(recipientWebIDs) == 0 {
		return nil
	}
	const insMail = `INSERT INTO SAMMELEMAIL (SEANTRAGSID, SEISTABWESENHEIT) VALUES (@p1, @p2)`
	mailID, err := s.insertReturningID(ctx, tx, insMail, requestID, boolToSmallInt(isAbsence))
	if err != nil {
		return fmt.Errorf("insert SAMMELEMAIL: %w", err)
	}
	const insRecip = `INSERT INTO SAMMELEMAILEMPFAENGER (SEESEID, SEEWBID) VALUES (@p1, @p2)`
	for _, wbID := range recipientWebIDs {
		if _, err := s.execWrite(ctx, tx, insRecip, mailID, wbID); err != nil {
			return fmt.Errorf("insert SAMMELEMAILEMPFAENGER: %w", err)
		}
	}
	return nil
}
