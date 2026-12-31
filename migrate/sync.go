package migrate

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/otuschhoff/kintai/db"
)

const (
	// DefaultSyncBatchSize is the number of rows committed per SQLite transaction during sync.
	DefaultSyncBatchSize = 500
	statusSynced         = "synced"
	statusCutover        = "cutover_complete"
)

// TableSyncResult records the outcome of synchronizing one table.
type TableSyncResult struct {
	TableName    string `json:"table_name"`
	RowsSynced   int64  `json:"rows_synced"`
	Incremental  bool   `json:"incremental"`
	WatermarkHex string `json:"watermark_hex,omitempty"`
}

// SyncSummary aggregates results across all synchronized tables.
type SyncSummary struct {
	Tables     []TableSyncResult `json:"tables"`
	TotalRows  int64             `json:"total_rows"`
	FinishedAt time.Time         `json:"finished_at"`
}

// SyncAll synchronizes every table in tables from src into dst, using incremental rowversion
// delta queries where available and full upsert snapshots otherwise.
func SyncAll(ctx context.Context, src, dst *db.Handle, tables []TableMeta, batchSize int) (SyncSummary, error) {
	if batchSize <= 0 {
		batchSize = DefaultSyncBatchSize
	}
	summary := SyncSummary{
		Tables: make([]TableSyncResult, 0, len(tables)),
	}
	for _, tbl := range tables {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return summary, fmt.Errorf("sync canceled: %w", ctxErr)
		}
		res, err := SyncTable(ctx, src, dst, tbl, batchSize)
		if err != nil {
			return summary, err
		}
		summary.Tables = append(summary.Tables, res)
		summary.TotalRows += res.RowsSynced
	}
	summary.FinishedAt = time.Now().UTC()
	return summary, nil
}

// SyncTable synchronizes a single table from src to dst and updates _kintai_sync_state.
func SyncTable(ctx context.Context, src, dst *db.Handle, tbl TableMeta, batchSize int) (TableSyncResult, error) {
	if src == nil || dst == nil {
		return TableSyncResult{}, db.ErrNilDB
	}
	if len(tbl.Columns) == 0 {
		return TableSyncResult{}, fmt.Errorf("%w: %s", ErrNoColumns, tbl.Name)
	}
	if batchSize <= 0 {
		batchSize = DefaultSyncBatchSize
	}

	rvCol := tbl.RowVersionColumn()
	watermarkHex, prevRows, err := readSyncState(ctx, dst.Reader(), tbl.Name)
	if err != nil {
		return TableSyncResult{}, err
	}

	selectSQL, selectArgs, err := buildSelectQuery(src.Dialect(), tbl, rvCol, watermarkHex)
	if err != nil {
		return TableSyncResult{}, err
	}
	upsertSQL, err := buildSQLiteUpsert(tbl)
	if err != nil {
		return TableSyncResult{}, err
	}

	// If no rowversion and no PK, clear target before full snapshot to avoid duplicate rows.
	clearBeforeFull := rvCol == "" && len(tbl.PrimaryKeyColumns()) == 0
	if clearBeforeFull {
		qt, qErr := QuoteIdent(db.DialectSQLite, tbl.Name)
		if qErr != nil {
			return TableSyncResult{}, qErr
		}
		if _, delErr := dst.Writer().ExecContext(ctx, "DELETE FROM "+qt); delErr != nil {
			return TableSyncResult{}, fmt.Errorf("clear target table %s: %w", tbl.Name, delErr)
		}
	}

	rows, err := src.Reader().QueryContext(ctx, selectSQL, selectArgs...)
	if err != nil {
		return TableSyncResult{}, fmt.Errorf("select source table %s: %w", tbl.Name, err)
	}
	defer func() { _ = rows.Close() }()

	rvIdx := findColumnIndex(tbl.Columns, rvCol)
	copied, newWatermark, err := streamBatches(ctx, dst, rows, upsertSQL, len(tbl.Columns), rvIdx, watermarkHex, batchSize)
	if err != nil {
		return TableSyncResult{}, fmt.Errorf("copy table %s: %w", tbl.Name, err)
	}

	totalRows := copied
	if rvCol != "" && watermarkHex != "" {
		totalRows = prevRows + copied
	}
	if err := writeSyncState(ctx, dst.Writer(), tbl.Name, statusSynced, totalRows, newWatermark); err != nil {
		return TableSyncResult{}, err
	}

	return TableSyncResult{
		TableName:    tbl.Name,
		RowsSynced:   copied,
		Incremental:  rvCol != "" && watermarkHex != "",
		WatermarkHex: newWatermark,
	}, nil
}

func streamBatches(
	ctx context.Context,
	dst *db.Handle,
	rows *sql.Rows,
	upsertSQL string,
	colCount, rvIdx int,
	currentWatermark string,
	batchSize int,
) (int64, string, error) {
	batch := make([][]any, 0, batchSize)
	var copied int64
	watermark := currentWatermark

	for rows.Next() {
		vals, err := scanRowValues(rows, colCount)
		if err != nil {
			return copied, watermark, err
		}
		watermark = advanceWatermark(vals, rvIdx, watermark)
		batch = append(batch, vals)
		if len(batch) >= batchSize {
			if err := flushUpsertBatch(ctx, dst, upsertSQL, batch); err != nil {
				return copied, watermark, err
			}
			copied += int64(len(batch))
			batch = batch[:0]
		}
	}
	if err := rows.Err(); err != nil {
		return copied, watermark, fmt.Errorf("iterate source rows: %w", err)
	}
	if len(batch) > 0 {
		if err := flushUpsertBatch(ctx, dst, upsertSQL, batch); err != nil {
			return copied, watermark, err
		}
		copied += int64(len(batch))
	}
	return copied, watermark, nil
}

func scanRowValues(rows *sql.Rows, colCount int) ([]any, error) {
	vals := make([]any, colCount)
	ptrs := make([]any, colCount)
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return nil, fmt.Errorf("scan source row: %w", err)
	}
	return vals, nil
}

func advanceWatermark(vals []any, rvIdx int, current string) string {
	if rvIdx < 0 || rvIdx >= len(vals) {
		return current
	}
	if rvBytes, ok := vals[rvIdx].([]byte); ok && len(rvBytes) > 0 {
		return hex.EncodeToString(rvBytes)
	}
	return current
}

func flushUpsertBatch(ctx context.Context, dst *db.Handle, upsertSQL string, batch [][]any) error {
	if err := db.WithTx(ctx, dst.Writer(), nil, func(txCtx context.Context, tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(txCtx, upsertSQL)
		if err != nil {
			return fmt.Errorf("prepare upsert: %w", err)
		}
		defer func() { _ = stmt.Close() }()
		for _, rec := range batch {
			if _, err := stmt.ExecContext(txCtx, rec...); err != nil {
				return fmt.Errorf("exec upsert: %w", err)
			}
		}
		return nil
	}); err != nil {
		return fmt.Errorf("flush batch: %w", err)
	}
	return nil
}

func buildSelectQuery(dialect db.Dialect, tbl TableMeta, rvCol, watermarkHex string) (string, []any, error) {
	qt, err := QuoteIdent(dialect, tbl.Name)
	if err != nil {
		return "", nil, err
	}
	cols := make([]string, 0, len(tbl.Columns))
	for _, c := range tbl.Columns {
		qc, qErr := QuoteIdent(dialect, c.Name)
		if qErr != nil {
			return "", nil, qErr
		}
		cols = append(cols, qc)
	}
	base := "SELECT " + strings.Join(cols, ", ") + " FROM " + qt
	if rvCol == "" {
		return base, nil, nil
	}
	qrv, err := QuoteIdent(dialect, rvCol)
	if err != nil {
		return "", nil, err
	}
	if watermarkHex == "" {
		return base + " ORDER BY " + qrv + " ASC", nil, nil
	}
	wmBytes, err := hex.DecodeString(watermarkHex)
	if err != nil {
		return "", nil, fmt.Errorf("decode watermark hex: %w", err)
	}
	return base + " WHERE " + qrv + " > " + dialect.Placeholder(1) + " ORDER BY " + qrv + " ASC", []any{wmBytes}, nil
}

func buildSQLiteUpsert(tbl TableMeta) (string, error) {
	qt, err := QuoteIdent(db.DialectSQLite, tbl.Name)
	if err != nil {
		return "", err
	}
	cols := make([]string, 0, len(tbl.Columns))
	phs := make([]string, 0, len(tbl.Columns))
	for i, c := range tbl.Columns {
		qc, qErr := QuoteIdent(db.DialectSQLite, c.Name)
		if qErr != nil {
			return "", qErr
		}
		cols = append(cols, qc)
		phs = append(phs, db.DialectSQLite.Placeholder(i+1))
	}
	verb := "INSERT INTO "
	if len(tbl.PrimaryKeyColumns()) > 0 {
		verb = "INSERT OR REPLACE INTO "
	}
	return verb + qt + " (" + strings.Join(cols, ", ") + ") VALUES (" + strings.Join(phs, ", ") + ")", nil
}

func findColumnIndex(cols []ColumnMeta, name string) int {
	if name == "" {
		return -1
	}
	for i, c := range cols {
		if strings.EqualFold(c.Name, name) {
			return i
		}
	}
	return -1
}

func readSyncState(ctx context.Context, conn *sql.DB, tableName string) (string, int64, error) {
	var wm string
	var rowsCopied int64
	err := conn.QueryRowContext(
		ctx,
		`SELECT COALESCE(watermark_hex, ''), COALESCE(rows_copied, 0) FROM _kintai_sync_state WHERE table_name = ?1`,
		tableName,
	).Scan(&wm, &rowsCopied)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, fmt.Errorf("read sync state %s: %w", tableName, err)
	}
	return wm, rowsCopied, nil
}

func writeSyncState(ctx context.Context, conn *sql.DB, tableName, status string, rowsCopied int64, watermarkHex string) error {
	const q = `
		INSERT OR REPLACE INTO _kintai_sync_state (table_name, status, rows_copied, watermark_hex, last_synced_at)
		VALUES (?1, ?2, ?3, ?4, ?5)`
	if _, err := conn.ExecContext(ctx, q, tableName, status, rowsCopied, watermarkHex, time.Now().UTC().Format(time.RFC3339)); err != nil {
		return fmt.Errorf("write sync state %s: %w", tableName, err)
	}
	return nil
}
