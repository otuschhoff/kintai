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

// InvalidateReferenceCache clears cached reference-table snapshots (such as BSCHLUESSEL).
func (s *Store) InvalidateReferenceCache() {
	s.refMu.Lock()
	s.bkCache = nil
	s.bkCacheExp = time.Time{}
	s.refMu.Unlock()
}

// ListBookingKeysCached returns BSCHLUESSEL rows from a singleflight-coalesced TTL cache
// (bypassing the cache when tx != nil to preserve transaction isolation).
func (s *Store) ListBookingKeysCached(ctx context.Context, tx Executor) ([]domain.BookingKey, error) {
	if tx != nil {
		return s.ListBookingKeys(ctx, tx)
	}
	now := time.Now().UTC()
	s.refMu.RLock()
	if len(s.bkCache) > 0 && now.Before(s.bkCacheExp) {
		out := make([]domain.BookingKey, len(s.bkCache))
		copy(out, s.bkCache)
		s.refMu.RUnlock()
		return out, nil
	}
	s.refMu.RUnlock()

	val, err, _ := s.refSF.Do("bschluesse", func() (any, error) {
		keys, loadErr := s.ListBookingKeys(ctx, nil)
		if loadErr != nil {
			return nil, loadErr
		}
		s.refMu.Lock()
		s.bkCache = keys
		s.bkCacheExp = time.Now().UTC().Add(refCacheTTL)
		s.refMu.Unlock()
		return keys, nil
	})
	if err != nil {
		return nil, fmt.Errorf("cached list BSCHLUESSEL: %w", err)
	}
	keys, ok := val.([]domain.BookingKey)
	if !ok {
		return nil, nil
	}
	out := make([]domain.BookingKey, len(keys))
	copy(out, keys)
	return out, nil
}

// ListBookingKeys returns all configured booking keys from BSCHLUESSEL.
func (s *Store) ListBookingKeys(ctx context.Context, tx Executor) ([]domain.BookingKey, error) {
	const q = `
		SELECT BSKN, COALESCE(BSBEZ, ''), COALESCE(BSEIN, ''), COALESCE(BSART, ''),
		       COALESCE(BSPK, ''), COALESCE(BSORUNDUNG, 0), COALESCE(BSOPAUSE, 0)
		FROM BSCHLUESSEL
		ORDER BY BSKN ASC`
	rows, err := s.queryRows(ctx, tx, q)
	if err != nil {
		return nil, fmt.Errorf("list BSCHLUESSEL: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []domain.BookingKey
	for rows.Next() {
		var k domain.BookingKey
		var skipRound, skipPause int
		if scanErr := rows.Scan(
			&k.Code, &k.Label, &k.UnitMode, &k.Category, &k.CalendarBucket, &skipRound, &skipPause,
		); scanErr != nil {
			return nil, fmt.Errorf("scan BSCHLUESSEL: %w", scanErr)
		}
		k.Code = strings.TrimSpace(k.Code)
		k.SkipRounding = skipRound != 0
		k.SkipBreaks = skipPause != 0
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate BSCHLUESSEL: %w", err)
	}
	return out, nil
}

// ListReasonCodeMap loads terminal reason codes from FEHLGRUENDE (terminal code -> booking key).
func (s *Store) ListReasonCodeMap(ctx context.Context, tx Executor) (map[string]string, error) {
	const q = `SELECT FGCODE, COALESCE(FGBS, '') FROM FEHLGRUENDE`
	rows, err := s.queryRows(ctx, tx, q)
	if err != nil {
		return nil, fmt.Errorf("list FEHLGRUENDE: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]string)
	for rows.Next() {
		var code, bs string
		if scanErr := rows.Scan(&code, &bs); scanErr != nil {
			return nil, fmt.Errorf("scan FEHLGRUENDE: %w", scanErr)
		}
		if c := strings.TrimSpace(code); c != "" {
			out[c] = strings.TrimSpace(bs)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate FEHLGRUENDE: %w", err)
	}
	return out, nil
}

// GetDayPlan returns the effective TAGESPLAENE record for planID as of asOf.
func (s *Store) GetDayPlan(ctx context.Context, tx Executor, planID int, asOf time.Time) (domain.DayPlan, error) {
	const q = `
		SELECT TALNR, TAGUELTIG, COALESCE(TABEZ, ''), TASZEIT, COALESCE(TASZ, 0),
		       COALESCE(TAPAUSE, 0), COALESCE(TARUND, 0)
		FROM TAGESPLAENE
		WHERE TALNR = @p1 AND COALESCE(TALKZ, 0) = 0 AND TAGUELTIG <= @p2
		ORDER BY TAGUELTIG DESC`
	rows, err := s.queryRows(ctx, tx, q, planID, formatSQLDate(asOf))
	if err != nil {
		return domain.DayPlan{}, fmt.Errorf("query TAGESPLAENE: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if rErr := rows.Err(); rErr != nil {
			return domain.DayPlan{}, fmt.Errorf("iterate TAGESPLAENE: %w", rErr)
		}
		return domain.DayPlan{}, domain.ErrNotFound
	}
	var dp domain.DayPlan
	var validRaw any
	var targetStr sql.NullString
	var hasTarget int
	if err := rows.Scan(
		&dp.ID, &validRaw, &dp.Name, &targetStr, &hasTarget, &dp.BreakGroupID, &dp.RoundingGroup,
	); err != nil {
		return domain.DayPlan{}, fmt.Errorf("scan TAGESPLAENE: %w", err)
	}
	dp.ValidFrom = parseSQLTime(validRaw)
	dp.Target = parseHHMMOrZero(targetStr)
	dp.HasTarget = hasTarget != 0 && dp.Target > 0
	return dp, nil
}

// ListHolidays returns FEIERTAGE entries for holidayGroupID within [from .. to].
func (s *Store) ListHolidays(
	ctx context.Context,
	tx Executor,
	holidayGroupID int,
	from, to time.Time,
) ([]domain.Holiday, error) {
	const q = `
		SELECT FELNR, FEDATUM, COALESCE(FEBEZ, ''), COALESCE(FEHT, 0)
		FROM FEIERTAGE
		WHERE FELNR = @p1 AND FEDATUM >= @p2 AND FEDATUM <= @p3
		ORDER BY FEDATUM ASC`
	rows, err := s.queryRows(ctx, tx, q, holidayGroupID, formatSQLDate(from), formatSQLDate(to))
	if err != nil {
		return nil, fmt.Errorf("list FEIERTAGE: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []domain.Holiday
	for rows.Next() {
		var h domain.Holiday
		var dtRaw any
		var half int
		if scanErr := rows.Scan(&h.GroupID, &dtRaw, &h.Name, &half); scanErr != nil {
			return nil, fmt.Errorf("scan FEIERTAGE: %w", scanErr)
		}
		h.Date = parseSQLTime(dtRaw)
		h.HalfDay = half != 0
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate FEIERTAGE: %w", err)
	}
	return out, nil
}

// GetSetting reads a single EINSTELLUNGEN value by (section EIM, key EIP).
func (s *Store) GetSetting(ctx context.Context, tx Executor, section, key string) (string, error) {
	const q = `SELECT COALESCE(EIE, '') FROM EINSTELLUNGEN WHERE EIM = @p1 AND EIP = @p2`
	var val string
	err := s.queryRow(ctx, tx, q, section, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", domain.ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("query EINSTELLUNGEN: %w", err)
	}
	return strings.TrimSpace(val), nil
}

// EnqueueTariffRecalc inserts (emp, day, TBKZ=0) into TARIFBEARBEITUNGEN for seki's tariff_calc worker.
func (s *Store) EnqueueTariffRecalc(
	ctx context.Context,
	tx Executor,
	emp domain.EmployeeKey,
	day time.Time,
) error {
	if err := emp.Validate(); err != nil {
		return fmt.Errorf("validate employee key: %w", err)
	}
	const q = `INSERT INTO TARIFBEARBEITUNGEN (TBFINR, TBPENR, TBTAG, TBKZ) VALUES (@p1, @p2, @p3, 0)`
	if _, err := s.execWrite(ctx, tx, q, emp.CompanyID, emp.EmployeeNo, formatSQLDate(day)); err != nil {
		return fmt.Errorf("enqueue TARIFBEARBEITUNGEN: %w", err)
	}
	return nil
}
