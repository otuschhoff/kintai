// Package store implements parameterized, explicit-column, dual-dialect SQL repositories
// (MSSQL and pure-Go SQLite) for all active kintai tables.
package store

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/otuschhoff/kintai/db"
	"github.com/otuschhoff/kintai/domain"
)

const (
	// DefaultPageLimit is applied when a caller omits PageRequest.Limit.
	DefaultPageLimit = 50
	// MaxPageLimit caps single-page query results to bound memory and network I/O.
	MaxPageLimit = 500

	pkDateLayout      = "20060102"
	isoDateLayout     = "2006-01-02"
	sqlDateTimeFmt    = "2006-01-02 15:04:05"
	sortDirASC        = "ASC"
	sortDirDESC       = "DESC"
	centiFloatScale   = 100.0
	noExpiryYear      = 1900
	pageOffsetParam3  = 3
	pageLimitParam4   = 4
	pageLimitIdxDelta = 2
	refCacheTTL       = 5 * time.Minute
)

// Executor is satisfied by both [*sql.DB] and [*sql.Tx] for transactional composability.
type Executor interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// PageRequest specifies bounded pagination and optional sorting for list queries.
type PageRequest struct {
	Limit   int
	Offset  int
	SortBy  string
	SortDir string
}

// Normalized returns a copy of p with bounded Limit (1..MaxPageLimit) and non-negative Offset.
func (p PageRequest) Normalized() PageRequest {
	out := p
	if out.Limit <= 0 {
		out.Limit = DefaultPageLimit
	}
	if out.Limit > MaxPageLimit {
		out.Limit = MaxPageLimit
	}
	if out.Offset < 0 {
		out.Offset = 0
	}
	return out
}

// Store owns the shared [*db.Handle], provides dialect-aware SQL repositories,
// and maintains a singleflight-coalesced TTL cache for slow-moving reference tables.
type Store struct {
	h *db.Handle

	refSF      singleflight.Group
	refMu      sync.RWMutex
	bkCache    []domain.BookingKey
	bkCacheExp time.Time
}

// New constructs a [Store] backed by h.
func New(h *db.Handle) (*Store, error) {
	if h == nil || h.Writer() == nil {
		return nil, db.ErrNilDB
	}
	return &Store{h: h}, nil
}

// Handle returns the underlying [*db.Handle].
func (s *Store) Handle() *db.Handle {
	return s.h
}

// WithTx executes fn inside a panic-safe transaction on the store's writer pool.
func (s *Store) WithTx(ctx context.Context, fn func(ctx context.Context, tx *sql.Tx) error) error {
	if err := db.WithTx(ctx, s.h.Writer(), nil, fn); err != nil {
		return fmt.Errorf("store transaction: %w", err)
	}
	return nil
}

func (s *Store) queryRows(ctx context.Context, tx Executor, query string, args ...any) (*sql.Rows, error) {
	q := s.rebind(query)
	if tx != nil {
		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, fmt.Errorf("query rows: %w", err)
		}
		return rows, nil
	}
	rows, err := s.h.Reader().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("query rows: %w", err)
	}
	return rows, nil
}

func (s *Store) queryRow(ctx context.Context, tx Executor, query string, args ...any) *sql.Row {
	q := s.rebind(query)
	if tx != nil {
		return tx.QueryRowContext(ctx, q, args...)
	}
	return s.h.Reader().QueryRowContext(ctx, q, args...)
}

func (s *Store) execWrite(ctx context.Context, tx Executor, query string, args ...any) (sql.Result, error) {
	q := s.rebind(query)
	if tx != nil {
		res, err := tx.ExecContext(ctx, q, args...)
		if err != nil {
			return nil, fmt.Errorf("exec write: %w", err)
		}
		return res, nil
	}
	res, err := s.h.Writer().ExecContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("exec write: %w", err)
	}
	return res, nil
}

// insertReturningID executes an INSERT statement and returns the generated identity key
// portably across both MSSQL (SCOPE_IDENTITY) and SQLite (LastInsertId).
func (s *Store) insertReturningID(ctx context.Context, tx Executor, query string, args ...any) (int64, error) {
	if s.h.Dialect() == db.DialectMSSQL {
		var id int64
		row := s.queryRow(ctx, tx, query+"; SELECT CAST(SCOPE_IDENTITY() AS BIGINT)", args...)
		if err := row.Scan(&id); err != nil {
			return 0, fmt.Errorf("mssql scope_identity: %w", err)
		}
		return id, nil
	}
	res, err := s.execWrite(ctx, tx, query, args...)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("sqlite last insert id: %w", err)
	}
	return id, nil
}

func (s *Store) rebind(query string) string {
	return s.h.Dialect().Rebind(query)
}

func normalizeSortDir(dir string) string {
	if strings.EqualFold(strings.TrimSpace(dir), sortDirDESC) {
		return sortDirDESC
	}
	return sortDirASC
}

// floatToCentiDays converts a legacy SQL real/float day column into deterministic [domain.CentiDays]
// at the store boundary so domain/service packages never touch float64.
func floatToCentiDays(v sql.NullFloat64) domain.CentiDays {
	if !v.Valid || math.IsNaN(v.Float64) || math.IsInf(v.Float64, 0) {
		return 0
	}
	return domain.CentiDays(math.Round(v.Float64 * centiFloatScale))
}

func centiDaysToFloat(c domain.CentiDays) float64 {
	return float64(c) / centiFloatScale
}

func floatToInt(v sql.NullFloat64) int {
	if !v.Valid || math.IsNaN(v.Float64) || math.IsInf(v.Float64, 0) {
		return 0
	}
	return int(math.Round(v.Float64))
}

func parseHHMMOrZero(raw sql.NullString) domain.Minutes {
	if !raw.Valid {
		return 0
	}
	s := strings.TrimSpace(raw.String)
	if s == "" {
		return 0
	}
	m, err := domain.ParseHHMM(s)
	if err != nil {
		return 0
	}
	return m
}

func parseSQLTime(raw any) time.Time {
	switch v := raw.(type) {
	case time.Time:
		return v
	case string:
		return parseDateString(v)
	case []byte:
		return parseDateString(string(v))
	default:
		return time.Time{}
	}
}

func parseDateString(s string) time.Time {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return time.Time{}
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		sqlDateTimeFmt,
		isoDateLayout,
		pkDateLayout,
	} {
		if t, err := time.Parse(layout, trimmed); err == nil {
			return t
		}
	}
	return time.Time{}
}

func formatSQLDate(t time.Time) string {
	return t.UTC().Format(isoDateLayout)
}

func formatSQLDateTime(t time.Time) string {
	return t.UTC().Format(sqlDateTimeFmt)
}

func formatPKDatum(t time.Time) string {
	return t.UTC().Format(pkDateLayout)
}

func nullableTerminationDate(raw any) *time.Time {
	t := parseSQLTime(raw)
	if t.IsZero() || t.Year() <= noExpiryYear {
		return nil
	}
	return &t
}

func boolToSmallInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Store) execAffectingOne(ctx context.Context, tx Executor, query string, args ...any) error {
	res, err := s.execWrite(ctx, tx, query, args...)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}
	if affected == 0 {
		return domain.ErrConflict
	}
	return nil
}
