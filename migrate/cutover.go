package migrate

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/otuschhoff/kintai/db"
	"github.com/otuschhoff/kintai/reports"
)

const (
	defaultArchiveLimit = 200
	maxArchiveLimit     = 2000
	cutoverSentinelKey  = "__cutover__"
)

// DrainController pauses HTTP mutations (returning HTTP 503) during controlled storage cutover.
type DrainController interface {
	EnterReadOnly()
	ExitReadOnly()
}

// CutoverResult summarizes a completed, verified cutover from MSSQL to local SQLite.
type CutoverResult struct {
	Sync       SyncSummary  `json:"sync"`
	Verify     VerifyReport `json:"verify"`
	BackupPath string       `json:"backup_path"`
	CutoverAt  time.Time    `json:"cutover_at"`
}

// Cutover executes a controlled, verified storage cutover:
//  1. Activates read-only drain (if drain != nil), releasing it automatically on failure.
//  2. Runs a final SyncAll delta catch-up.
//  3. Runs full VerifyAll row-count + SHA-256 verification (refusing cutover on any mismatch).
//  4. Creates a pre-cutover SQLite hot backup via VACUUM INTO.
//  5. Records cutover completion in _kintai_sync_state.
func Cutover(
	ctx context.Context,
	src, dst *db.Handle,
	tables []TableMeta,
	backupPath string,
	drain DrainController,
) (CutoverResult, error) {
	if drain != nil {
		drain.EnterReadOnly()
	}
	succeeded := false
	defer func() {
		if !succeeded && drain != nil {
			drain.ExitReadOnly()
		}
	}()

	syncRes, err := SyncAll(ctx, src, dst, tables, DefaultSyncBatchSize)
	if err != nil {
		return CutoverResult{}, fmt.Errorf("cutover final sync: %w", err)
	}
	verifyRes, err := VerifyAll(ctx, src, dst, tables)
	if err != nil {
		return CutoverResult{}, fmt.Errorf("cutover verification failed: %w", err)
	}
	if strings.TrimSpace(backupPath) != "" {
		if err := db.HotBackup(ctx, dst, backupPath); err != nil {
			return CutoverResult{}, fmt.Errorf("cutover pre-switch backup: %w", err)
		}
	}
	if err := writeSyncState(ctx, dst.Writer(), cutoverSentinelKey, statusCutover, syncRes.TotalRows, ""); err != nil {
		return CutoverResult{}, fmt.Errorf("record cutover completion: %w", err)
	}

	succeeded = true
	if drain != nil {
		drain.ExitReadOnly()
	}
	return CutoverResult{
		Sync:       syncRes,
		Verify:     verifyRes,
		BackupPath: backupPath,
		CutoverAt:  time.Now().UTC(),
	}, nil
}

// ListArchiveTables returns every migrated table recorded in _kintai_schema_meta for RoleAdmin archive browsing.
func ListArchiveTables(ctx context.Context, dst *db.Handle) ([]string, error) {
	if dst == nil || dst.Reader() == nil {
		return nil, db.ErrNilDB
	}
	const q = `SELECT DISTINCT table_name FROM _kintai_schema_meta ORDER BY table_name ASC`
	rows, err := dst.Reader().QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list archive tables: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []string
	for rows.Next() {
		var name string
		if scanErr := rows.Scan(&name); scanErr != nil {
			return nil, fmt.Errorf("scan archive table name: %w", scanErr)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate archive tables: %w", err)
	}
	return out, nil
}

// ReadArchiveTable reads up to limit rows from an allow-listed migrated archive table
// (must exist in _kintai_schema_meta) as a [reports.ExportTable] for RoleAdmin export.
func ReadArchiveTable(ctx context.Context, dst *db.Handle, tableName string, limit int) (reports.ExportTable, error) {
	if dst == nil || dst.Reader() == nil {
		return reports.ExportTable{}, db.ErrNilDB
	}
	if err := ValidateIdent(tableName); err != nil {
		return reports.ExportTable{}, err
	}
	if limit <= 0 {
		limit = defaultArchiveLimit
	}
	if limit > maxArchiveLimit {
		limit = maxArchiveLimit
	}

	cols, err := loadArchivedColumns(ctx, dst, tableName)
	if err != nil {
		return reports.ExportTable{}, err
	}
	if len(cols) == 0 {
		return reports.ExportTable{}, fmt.Errorf("%w: %s not in archive catalog", ErrNoColumns, tableName)
	}

	qt, err := QuoteIdent(db.DialectSQLite, tableName)
	if err != nil {
		return reports.ExportTable{}, err
	}
	quotedCols := make([]string, 0, len(cols))
	for _, c := range cols {
		qc, qErr := QuoteIdent(db.DialectSQLite, c)
		if qErr != nil {
			return reports.ExportTable{}, qErr
		}
		quotedCols = append(quotedCols, qc)
	}

	query := "SELECT " + strings.Join(quotedCols, ", ") + " FROM " + qt + " LIMIT ?1"
	rows, err := dst.Reader().QueryContext(ctx, query, limit)
	if err != nil {
		return reports.ExportTable{}, fmt.Errorf("query archive table %s: %w", tableName, err)
	}
	defer func() { _ = rows.Close() }()

	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	outRows := make([][]string, 0, limit)
	for rows.Next() {
		if scanErr := rows.Scan(ptrs...); scanErr != nil {
			return reports.ExportTable{}, fmt.Errorf("scan archive row: %w", scanErr)
		}
		strRow := make([]string, len(cols))
		for i, v := range vals {
			strRow[i] = canonicalValue(v)
		}
		outRows = append(outRows, strRow)
	}
	if err := rows.Err(); err != nil {
		return reports.ExportTable{}, fmt.Errorf("iterate archive rows: %w", err)
	}
	return reports.ExportTable{
		Title:   tableName,
		Headers: cols,
		Rows:    outRows,
	}, nil
}

func loadArchivedColumns(ctx context.Context, dst *db.Handle, tableName string) ([]string, error) {
	const q = `SELECT column_name FROM _kintai_schema_meta WHERE table_name = ?1 ORDER BY ordinal ASC`
	rows, err := dst.Reader().QueryContext(ctx, q, tableName)
	if err != nil {
		return nil, fmt.Errorf("load archived columns for %s: %w", tableName, err)
	}
	defer func() { _ = rows.Close() }()

	var cols []string
	for rows.Next() {
		var name string
		if scanErr := rows.Scan(&name); scanErr != nil {
			return nil, fmt.Errorf("scan archived column: %w", scanErr)
		}
		cols = append(cols, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate archived columns: %w", err)
	}
	return cols, nil
}
