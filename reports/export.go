package reports

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	tblxexport "github.com/otuschhoff/tblx/export"

	"github.com/otuschhoff/kintai/internal/textutil"
)

// ExportFormat identifies the requested structured table export encoding.
type ExportFormat string

const (
	// FormatCSV writes RFC 4180 CSV via github.com/otuschhoff/tblx/export.
	FormatCSV ExportFormat = "csv"
	// FormatJSON writes an array of keyed JSON objects.
	FormatJSON ExportFormat = "json"
	// FormatXLSX writes an Excel (.xlsx) workbook via github.com/otuschhoff/tblx/export.
	FormatXLSX ExportFormat = "xlsx"
)

// ExportTable describes a rectangular dataset to export in CSV, JSON, or XLSX format.
type ExportTable struct {
	Title   string
	Headers []string
	Rows    [][]string
}

// WriteExport encodes tbl into out in format (csv, json, or xlsx), sanitizing every cell
// with [textutil.SanitizeCSVCell] to neutralize spreadsheet formula-injection prefixes.
func WriteExport(ctx context.Context, format ExportFormat, tbl ExportTable, out io.Writer) error {
	switch ExportFormat(strings.ToLower(strings.TrimSpace(string(format)))) {
	case FormatCSV:
		sheet := buildSanitizedSheet(tbl)
		if err := tblxexport.EncodeCSV(ctx, out, sheet, tblxexport.EncodeOptions{}); err != nil {
			return fmt.Errorf("encode csv export: %w", err)
		}
		return nil
	case FormatXLSX:
		sheet := buildSanitizedSheet(tbl)
		if err := tblxexport.EncodeXLSX(ctx, out, []tblxexport.Sheet{sheet}, tblxexport.EncodeOptions{}); err != nil {
			return fmt.Errorf("encode xlsx export: %w", err)
		}
		return nil
	case FormatJSON:
		return encodeSanitizedJSON(tbl, out)
	default:
		return fmt.Errorf("%w: %q", ErrUnsupportedExportFormat, format)
	}
}

func buildSanitizedSheet(tbl ExportTable) tblxexport.Sheet {
	headers := make([]string, len(tbl.Headers))
	for i, h := range tbl.Headers {
		headers[i] = textutil.SanitizeCSVCell(h)
	}
	name := strings.TrimSpace(tbl.Title)
	if name == "" {
		name = "Export"
	}
	return tblxexport.Sheet{
		Name:    tblxexport.SheetName(name),
		Headers: headers,
		Rows: func(yield func([]tblxexport.Value) bool) {
			for _, r := range tbl.Rows {
				vals := make([]tblxexport.Value, len(r))
				for j, cell := range r {
					vals[j] = tblxexport.TextValue(textutil.SanitizeCSVCell(cell))
				}
				if !yield(vals) {
					return
				}
			}
		},
	}
}

func encodeSanitizedJSON(tbl ExportTable, out io.Writer) error {
	keys := tblxexport.Keys(tbl.Headers)
	records := make([]map[string]string, 0, len(tbl.Rows))
	for _, r := range tbl.Rows {
		rec := make(map[string]string, len(keys))
		for i, k := range keys {
			val := ""
			if i < len(r) {
				val = textutil.SanitizeLog(r[i])
			}
			rec[k] = val
		}
		records = append(records, rec)
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(records); err != nil {
		return fmt.Errorf("encode json export: %w", err)
	}
	return nil
}
