// Package db provides the dual-backend SQL runtime (Kerberos/TLS SQL Server and
// pure-Go modernc.org/sqlite with WAL and split reader/writer pools), cross-dialect
// query helpers, panic-safe transactions, and health probes.
package db

import (
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
)

// Dialect identifies the active SQL backend syntax.
type Dialect string

const (
	// DialectMSSQL targets Microsoft SQL Server (@p1 placeholders, OFFSET/FETCH pagination).
	DialectMSSQL Dialect = "mssql"
	// DialectSQLite targets pure-Go SQLite (?1 placeholders, LIMIT/OFFSET pagination).
	DialectSQLite Dialect = "sqlite"

	rowVersionBytes = 8
	placeholderMin  = 1
)

// Valid reports whether d is a supported SQL dialect.
func (d Dialect) Valid() bool {
	return d == DialectMSSQL || d == DialectSQLite
}

// Placeholder returns the 1-based positional parameter marker for d ("@p1" or "?1").
func (d Dialect) Placeholder(index int) string {
	if index < placeholderMin {
		index = placeholderMin
	}
	if d == DialectMSSQL {
		return "@p" + strconv.Itoa(index)
	}
	return "?" + strconv.Itoa(index)
}

// Rebind rewrites canonical "@pN" placeholders in query for d.
// For [DialectMSSQL], query is returned unchanged; for [DialectSQLite], "@pN" becomes "?N".
func (d Dialect) Rebind(query string) string {
	if d != DialectSQLite || !strings.Contains(query, "@p") {
		return query
	}
	var b strings.Builder
	b.Grow(len(query))
	inSingleQuote := false
	for i := 0; i < len(query); i++ {
		ch := query[i]
		if ch == '\'' {
			inSingleQuote = !inSingleQuote
			b.WriteByte(ch)
			continue
		}
		if !inSingleQuote && ch == '@' && i+2 < len(query) && query[i+1] == 'p' && isASCIIDigit(query[i+2]) {
			b.WriteByte('?')
			i++ // skip 'p'
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}

func isASCIIDigit(ch byte) bool {
	return ch >= '0' && ch <= '9'
}

// PaginationClause returns the SQL pagination suffix for d using 1-based parameter indices
// for offset and limit. Callers must ensure ORDER BY precedes this clause for MSSQL.
func (d Dialect) PaginationClause(offsetIdx, limitIdx int) string {
	if d == DialectMSSQL {
		return fmt.Sprintf("OFFSET %s ROWS FETCH NEXT %s ROWS ONLY", d.Placeholder(offsetIdx), d.Placeholder(limitIdx))
	}
	return fmt.Sprintf("LIMIT %s OFFSET %s", d.Placeholder(limitIdx), d.Placeholder(offsetIdx))
}

// NextRowVersion increments an 8-byte big-endian optimistic-concurrency rowversion token for SQLite.
func NextRowVersion(current []byte) []byte {
	var v uint64
	if len(current) == rowVersionBytes {
		v = binary.BigEndian.Uint64(current)
	}
	out := make([]byte, rowVersionBytes)
	binary.BigEndian.PutUint64(out, v+1)
	return out
}
