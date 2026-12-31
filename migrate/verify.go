package migrate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/otuschhoff/kintai/db"
)

// TableVerification compares row count and streaming SHA-256 canonical checksum for one table.
type TableVerification struct {
	TableName  string `json:"table_name"`
	SourceRows int64  `json:"source_rows"`
	TargetRows int64  `json:"target_rows"`
	SourceHash string `json:"source_hash"`
	TargetHash string `json:"target_hash"`
	Matched    bool   `json:"matched"`
}

// VerifyReport aggregates verification results across all migrated tables.
type VerifyReport struct {
	Passed     bool                `json:"passed"`
	Tables     []TableVerification `json:"tables"`
	VerifiedAt time.Time           `json:"verified_at"`
}

// VerifyAll verifies row counts and streaming canonical SHA-256 checksums across every table
// in tables between src and dst. Returns [ErrChecksumMismatch] if any table differs.
func VerifyAll(ctx context.Context, src, dst *db.Handle, tables []TableMeta) (VerifyReport, error) {
	report := VerifyReport{
		Passed:     true,
		Tables:     make([]TableVerification, 0, len(tables)),
		VerifiedAt: time.Now().UTC(),
	}
	for _, tbl := range tables {
		if ctxErr := ctx.Err(); ctxErr != nil {
			report.Passed = false
			return report, fmt.Errorf("verify canceled: %w", ctxErr)
		}
		tv, err := VerifyTable(ctx, src, dst, tbl)
		if err != nil {
			report.Passed = false
			return report, err
		}
		report.Tables = append(report.Tables, tv)
		if !tv.Matched {
			report.Passed = false
		}
	}
	if !report.Passed {
		return report, ErrChecksumMismatch
	}
	return report, nil
}

// VerifyTable computes exact row count and streaming canonical SHA-256 checksum on both src and dst.
func VerifyTable(ctx context.Context, src, dst *db.Handle, tbl TableMeta) (TableVerification, error) {
	if src == nil || dst == nil {
		return TableVerification{}, db.ErrNilDB
	}
	srcRows, srcHash, err := streamTableHash(ctx, src, tbl)
	if err != nil {
		return TableVerification{}, fmt.Errorf("hash source %s: %w", tbl.Name, err)
	}
	dstRows, dstHash, err := streamTableHash(ctx, dst, tbl)
	if err != nil {
		return TableVerification{}, fmt.Errorf("hash target %s: %w", tbl.Name, err)
	}
	return TableVerification{
		TableName:  tbl.Name,
		SourceRows: srcRows,
		TargetRows: dstRows,
		SourceHash: srcHash,
		TargetHash: dstHash,
		Matched:    srcRows == dstRows && srcHash == dstHash,
	}, nil
}

func streamTableHash(ctx context.Context, h *db.Handle, tbl TableMeta) (int64, string, error) {
	qt, err := QuoteIdent(h.Dialect(), tbl.Name)
	if err != nil {
		return 0, "", err
	}
	cols := make([]string, 0, len(tbl.Columns))
	for _, c := range tbl.Columns {
		qc, qErr := QuoteIdent(h.Dialect(), c.Name)
		if qErr != nil {
			return 0, "", qErr
		}
		cols = append(cols, qc)
	}

	orderCols := cols
	if pks := tbl.PrimaryKeyColumns(); len(pks) > 0 {
		orderCols = make([]string, 0, len(pks))
		for _, pk := range pks {
			qpk, qErr := QuoteIdent(h.Dialect(), pk)
			if qErr != nil {
				return 0, "", qErr
			}
			orderCols = append(orderCols, qpk)
		}
	}

	query := "SELECT " + strings.Join(cols, ", ") + " FROM " + qt + " ORDER BY " + strings.Join(orderCols, ", ")
	rows, err := h.Reader().QueryContext(ctx, query)
	if err != nil {
		return 0, "", fmt.Errorf("query rows for hash: %w", err)
	}
	defer func() { _ = rows.Close() }()

	hasher := sha256.New()
	colCount := len(tbl.Columns)
	vals := make([]any, colCount)
	ptrs := make([]any, colCount)
	for i := range vals {
		ptrs[i] = &vals[i]
	}

	var count int64
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return 0, "", fmt.Errorf("scan row for hash: %w", err)
		}
		count++
		for i, v := range vals {
			_, _ = fmt.Fprintf(hasher, "%d:%s\x1f", i, canonicalValue(v))
		}
		_, _ = hasher.Write([]byte{'\x1e'})
	}
	if err := rows.Err(); err != nil {
		return 0, "", fmt.Errorf("iterate rows for hash: %w", err)
	}
	return count, hex.EncodeToString(hasher.Sum(nil)), nil
}

func canonicalValue(v any) string {
	switch x := v.(type) {
	case nil:
		return "<NULL>"
	case []byte:
		return "0x" + hex.EncodeToString(x)
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano)
	default:
		return fmt.Sprintf("%v", x)
	}
}
