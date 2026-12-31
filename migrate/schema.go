// Package migrate implements full-schema zero-data-loss introspection, resumable
// bulk snapshot, incremental rowversion/timestamp delta sync, streaming SHA-256
// verification, controlled read-only drain & cutover to pure-Go SQLite, and
// read-only dormant-table archive inspection.
package migrate

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/otuschhoff/kintai/db"
)

// Error is a constant sentinel error type compatible with gochecknoglobals.
type Error string

// Error implements the error interface.
func (e Error) Error() string { return string(e) }

const (
	// ErrInvalidIdent indicates an unsafe or empty SQL table or column identifier.
	ErrInvalidIdent Error = "invalid sql identifier"
	// ErrChecksumMismatch indicates source and target table row counts or SHA-256 checksums differ.
	ErrChecksumMismatch Error = "migration verification checksum mismatch"
	// ErrNoColumns indicates a table metadata descriptor has zero columns.
	ErrNoColumns Error = "table has no columns"

	// MetaSchemaTable stores original source SQL Server column types and precision metadata.
	MetaSchemaTable = "_kintai_schema_meta"
	// MetaSyncStateTable stores per-table resumable sync checkpoints and watermarks.
	MetaSyncStateTable = "_kintai_sync_state"

	maxIdentLength = 128
	metaPrefix     = "_kintai_"
)

// ColumnMeta describes one source column and its original type attributes.
type ColumnMeta struct {
	Ordinal      int    `json:"ordinal"`
	Name         string `json:"name"`
	SourceType   string `json:"source_type"`
	SQLiteType   string `json:"sqlite_type"`
	MaxLength    int    `json:"max_length"`
	Precision    int    `json:"precision"`
	Scale        int    `json:"scale"`
	Nullable     bool   `json:"nullable"`
	IsPrimaryKey bool   `json:"is_primary_key"`
	IsRowVersion bool   `json:"is_row_version"`
}

// TableMeta describes one source user table (active or dormant).
type TableMeta struct {
	Schema  string       `json:"schema"`
	Name    string       `json:"name"`
	Columns []ColumnMeta `json:"columns"`
}

// PrimaryKeyColumns returns the ordered primary-key column names of t.
func (t TableMeta) PrimaryKeyColumns() []string {
	var pks []string
	for _, c := range t.Columns {
		if c.IsPrimaryKey {
			pks = append(pks, c.Name)
		}
	}
	return pks
}

// RowVersionColumn returns the name of the table's rowversion/timestamp column, if present.
func (t TableMeta) RowVersionColumn() string {
	for _, c := range t.Columns {
		if c.IsRowVersion {
			return c.Name
		}
	}
	return ""
}

// ValidateIdent ensures name is a safe, non-empty SQL identifier (letters, digits, '_', '-', '$').
func ValidateIdent(name string) error {
	if name == "" || len(name) > maxIdentLength {
		return fmt.Errorf("%w: %q", ErrInvalidIdent, name)
	}
	for i := range len(name) {
		ch := name[i]
		ok := (ch >= 'a' && ch <= 'z') ||
			(ch >= 'A' && ch <= 'Z') ||
			(ch >= '0' && ch <= '9') ||
			ch == '_' || ch == '-' || ch == '$'
		if !ok {
			return fmt.Errorf("%w: %q", ErrInvalidIdent, name)
		}
	}
	return nil
}

// QuoteIdent validates and double-quotes a SQL identifier for SQLite or bracket-quotes for MSSQL.
func QuoteIdent(dialect db.Dialect, name string) (string, error) {
	if err := ValidateIdent(name); err != nil {
		return "", err
	}
	if dialect == db.DialectMSSQL {
		return "[" + name + "]", nil
	}
	return `"` + name + `"`, nil
}

// MapMSSQLTypeToSQLite maps a SQL Server data type name to a lossless SQLite storage affinity.
func MapMSSQLTypeToSQLite(mssqlType string) string {
	switch strings.ToLower(strings.TrimSpace(mssqlType)) {
	case "bigint", "int", "integer", "smallint", "tinyint", "bit":
		return "INTEGER"
	case "real", "float":
		return "REAL"
	case "binary", "varbinary", "image", "timestamp", "rowversion", "blob":
		return "BLOB"
	default:
		// decimal, numeric, money, varchar, nvarchar, char, uniqueidentifier, date, datetime, etc.
		return "TEXT"
	}
}

// BuildSQLiteCreateTableDDL generates a lossless CREATE TABLE IF NOT EXISTS statement for tbl.
func BuildSQLiteCreateTableDDL(tbl TableMeta) (string, error) {
	if len(tbl.Columns) == 0 {
		return "", fmt.Errorf("%w: %s", ErrNoColumns, tbl.Name)
	}
	quotedTable, err := QuoteIdent(db.DialectSQLite, tbl.Name)
	if err != nil {
		return "", err
	}

	colDefs := make([]string, 0, len(tbl.Columns)+1)
	var pkQuoted []string
	for _, c := range tbl.Columns {
		qc, qErr := QuoteIdent(db.DialectSQLite, c.Name)
		if qErr != nil {
			return "", qErr
		}
		affinity := c.SQLiteType
		if affinity == "" {
			affinity = MapMSSQLTypeToSQLite(c.SourceType)
		}
		def := qc + " " + affinity
		if !c.Nullable && !c.IsPrimaryKey {
			def += " NOT NULL"
		}
		colDefs = append(colDefs, def)
		if c.IsPrimaryKey {
			pkQuoted = append(pkQuoted, qc)
		}
	}
	if len(pkQuoted) > 0 {
		colDefs = append(colDefs, "PRIMARY KEY ("+strings.Join(pkQuoted, ", ")+")")
	}
	return fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (\n  %s\n)", quotedTable, strings.Join(colDefs, ",\n  ")), nil
}

// InitMetaTables creates _kintai_schema_meta and _kintai_sync_state in dst.
func InitMetaTables(ctx context.Context, dst *db.Handle) error {
	if dst == nil || dst.Writer() == nil {
		return db.ErrNilDB
	}
	const ddl = `
CREATE TABLE IF NOT EXISTS _kintai_schema_meta (
	table_name TEXT NOT NULL,
	ordinal INTEGER NOT NULL,
	column_name TEXT NOT NULL,
	source_type TEXT NOT NULL,
	sqlite_type TEXT NOT NULL,
	max_length INTEGER NOT NULL DEFAULT 0,
	precision_val INTEGER NOT NULL DEFAULT 0,
	scale_val INTEGER NOT NULL DEFAULT 0,
	nullable INTEGER NOT NULL DEFAULT 1,
	is_pk INTEGER NOT NULL DEFAULT 0,
	is_rowversion INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (table_name, ordinal)
);
CREATE TABLE IF NOT EXISTS _kintai_sync_state (
	table_name TEXT PRIMARY KEY,
	status TEXT NOT NULL,
	rows_copied INTEGER NOT NULL DEFAULT 0,
	watermark_hex TEXT NOT NULL DEFAULT '',
	last_synced_at TEXT NOT NULL DEFAULT ''
);`
	if _, err := dst.Writer().ExecContext(ctx, ddl); err != nil {
		return fmt.Errorf("init migration metadata tables: %w", err)
	}
	return nil
}

// ApplySchema creates all tables in dst and records their original source types in _kintai_schema_meta.
func ApplySchema(ctx context.Context, dst *db.Handle, tables []TableMeta) error {
	if err := InitMetaTables(ctx, dst); err != nil {
		return err
	}
	if err := db.WithTx(ctx, dst.Writer(), nil, func(txCtx context.Context, tx *sql.Tx) error {
		for _, tbl := range tables {
			ddl, err := BuildSQLiteCreateTableDDL(tbl)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(txCtx, ddl); err != nil {
				return fmt.Errorf("create sqlite table %s: %w", tbl.Name, err)
			}
			if err := recordTableMeta(txCtx, tx, tbl); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return fmt.Errorf("apply sqlite schema: %w", err)
	}
	return nil
}

func recordTableMeta(ctx context.Context, tx *sql.Tx, tbl TableMeta) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM _kintai_schema_meta WHERE table_name = ?1`, tbl.Name); err != nil {
		return fmt.Errorf("clear schema meta %s: %w", tbl.Name, err)
	}
	const ins = `
		INSERT INTO _kintai_schema_meta (
			table_name, ordinal, column_name, source_type, sqlite_type,
			max_length, precision_val, scale_val, nullable, is_pk, is_rowversion
		) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11)`
	for _, c := range tbl.Columns {
		affinity := c.SQLiteType
		if affinity == "" {
			affinity = MapMSSQLTypeToSQLite(c.SourceType)
		}
		if _, err := tx.ExecContext(ctx, ins,
			tbl.Name, c.Ordinal, c.Name, c.SourceType, affinity,
			c.MaxLength, c.Precision, c.Scale, boolInt(c.Nullable), boolInt(c.IsPrimaryKey), boolInt(c.IsRowVersion),
		); err != nil {
			return fmt.Errorf("insert schema meta %s.%s: %w", tbl.Name, c.Name, err)
		}
	}
	return nil
}

// IntrospectSource discovers every user table and its columns from src (supporting both MSSQL and SQLite).
func IntrospectSource(ctx context.Context, src *db.Handle) ([]TableMeta, error) {
	if src == nil || src.Reader() == nil {
		return nil, db.ErrNilDB
	}
	if src.Dialect() == db.DialectMSSQL {
		return introspectMSSQL(ctx, src.Reader())
	}
	return introspectSQLite(ctx, src.Reader())
}

func introspectMSSQL(ctx context.Context, conn *sql.DB) ([]TableMeta, error) {
	const q = `
		SELECT s.name, t.name, c.column_id, c.name, ty.name,
		       c.max_length, c.precision, c.scale, c.is_nullable,
		       CASE WHEN pk.column_id IS NOT NULL THEN 1 ELSE 0 END AS is_pk
		FROM sys.tables t
		JOIN sys.schemas s ON t.schema_id = s.schema_id
		JOIN sys.columns c ON t.object_id = c.object_id
		JOIN sys.types ty ON c.user_type_id = ty.user_type_id
		LEFT JOIN (
			SELECT ic.object_id, ic.column_id
			FROM sys.indexes i
			JOIN sys.index_columns ic ON i.object_id = ic.object_id AND i.index_id = ic.index_id
			WHERE i.is_primary_key = 1
		) pk ON pk.object_id = c.object_id AND pk.column_id = c.column_id
		WHERE t.is_ms_shipped = 0
		ORDER BY s.name ASC, t.name ASC, c.column_id ASC`
	rows, err := conn.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("introspect mssql catalog: %w", err)
	}
	defer func() { _ = rows.Close() }()

	byKey := make(map[string]*TableMeta)
	var order []string
	for rows.Next() {
		var schemaName, tblName, colName, typeName string
		var colID, maxLen, prec, scale int
		var nullable bool
		var isPK int
		if scanErr := rows.Scan(&schemaName, &tblName, &colID, &colName, &typeName, &maxLen, &prec, &scale, &nullable, &isPK); scanErr != nil {
			return nil, fmt.Errorf("scan mssql catalog: %w", scanErr)
		}
		if strings.HasPrefix(tblName, metaPrefix) {
			continue
		}
		key := schemaName + "." + tblName
		tm, ok := byKey[key]
		if !ok {
			tm = &TableMeta{Schema: schemaName, Name: tblName}
			byKey[key] = tm
			order = append(order, key)
		}
		lowerType := strings.ToLower(typeName)
		tm.Columns = append(tm.Columns, ColumnMeta{
			Ordinal:      colID,
			Name:         colName,
			SourceType:   typeName,
			SQLiteType:   MapMSSQLTypeToSQLite(typeName),
			MaxLength:    maxLen,
			Precision:    prec,
			Scale:        scale,
			Nullable:     nullable,
			IsPrimaryKey: isPK != 0,
			IsRowVersion: lowerType == "timestamp" || lowerType == "rowversion",
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate mssql catalog: %w", err)
	}
	out := make([]TableMeta, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}
	return out, nil
}

func introspectSQLite(ctx context.Context, conn *sql.DB) ([]TableMeta, error) {
	names, err := listSQLiteTableNames(ctx, conn)
	if err != nil {
		return nil, err
	}
	out := make([]TableMeta, 0, len(names))
	for _, name := range names {
		cols, colErr := introspectSQLiteColumns(ctx, conn, name)
		if colErr != nil {
			return nil, colErr
		}
		out = append(out, TableMeta{Schema: "main", Name: name, Columns: cols})
	}
	return out, nil
}

func listSQLiteTableNames(ctx context.Context, conn *sql.DB) ([]string, error) {
	const q = `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name ASC`
	rows, err := conn.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("introspect sqlite tables: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var names []string
	for rows.Next() {
		var name string
		if scanErr := rows.Scan(&name); scanErr != nil {
			return nil, fmt.Errorf("scan sqlite table name: %w", scanErr)
		}
		if !strings.HasPrefix(name, metaPrefix) {
			names = append(names, name)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate sqlite tables: %w", err)
	}
	return names, nil
}

func introspectSQLiteColumns(ctx context.Context, conn *sql.DB, tableName string) ([]ColumnMeta, error) {
	qt, err := QuoteIdent(db.DialectSQLite, tableName)
	if err != nil {
		return nil, err
	}
	rows, err := conn.QueryContext(ctx, "PRAGMA table_info("+qt+")")
	if err != nil {
		return nil, fmt.Errorf("pragma table_info %s: %w", tableName, err)
	}
	defer func() { _ = rows.Close() }()

	var cols []ColumnMeta
	for rows.Next() {
		var cid, notNull, pk int
		var colName, colType string
		var dflt sql.NullString
		if scanErr := rows.Scan(&cid, &colName, &colType, &notNull, &dflt, &pk); scanErr != nil {
			return nil, fmt.Errorf("scan pragma table_info %s: %w", tableName, scanErr)
		}
		lowerName := strings.ToLower(colName)
		cols = append(cols, ColumnMeta{
			Ordinal:      cid + 1,
			Name:         colName,
			SourceType:   colType,
			SQLiteType:   MapMSSQLTypeToSQLite(colType),
			Nullable:     notNull == 0,
			IsPrimaryKey: pk > 0,
			IsRowVersion: strings.HasSuffix(lowerName, "upsize_ts") || lowerName == "xrowversion",
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pragma table_info %s: %w", tableName, err)
	}
	return cols, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
