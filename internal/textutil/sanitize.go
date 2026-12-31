// Package textutil provides UTF-8 validation, control-character sanitization,
// and spreadsheet formula-injection neutralization for logs, reports, and exports.
package textutil

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// ReplacementPlaceholder replaces invalid UTF-8 byte sequences during sanitization.
	ReplacementPlaceholder = "?"
	// FormulaEscapePrefix is prepended to spreadsheet cells starting with formula triggers.
	FormulaEscapePrefix = "'"
)

// SanitizeLog returns a valid UTF-8, single-line string safe for structured logs and audit trails.
// Invalid UTF-8 sequences are replaced, CR/LF/TAB are collapsed to spaces, and all other
// Unicode control or format-control characters (Cc, Cf, Zl, Zp) are stripped.
func SanitizeLog(s string) string {
	if s == "" {
		return ""
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, ReplacementPlaceholder)
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\r' || r == '\n' || r == '\t':
			b.WriteByte(' ')
		case isUnsafeControl(r):
			continue
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// SanitizeSingleLine sanitizes s for single-line display or persistence, trims surrounding
// whitespace, and truncates to at most maxRunes Unicode runes when maxRunes > 0.
func SanitizeSingleLine(s string, maxRunes int) string {
	cleaned := strings.TrimSpace(SanitizeLog(s))
	if maxRunes <= 0 || utf8.RuneCountInString(cleaned) <= maxRunes {
		return cleaned
	}
	var b strings.Builder
	b.Grow(len(cleaned))
	count := 0
	for _, r := range cleaned {
		if count >= maxRunes {
			break
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}

// SanitizeCSVCell sanitizes a spreadsheet/CSV cell by removing unsafe control characters
// and neutralizing leading formula-injection triggers (=, +, -, @).
func SanitizeCSVCell(s string) string {
	cleaned := SanitizeLog(s)
	trimmed := strings.TrimLeft(cleaned, " ")
	if trimmed == "" {
		return cleaned
	}
	switch trimmed[0] {
	case '=', '+', '-', '@':
		return FormulaEscapePrefix + cleaned
	default:
		return cleaned
	}
}

func isUnsafeControl(r rune) bool {
	return unicode.Is(unicode.Cc, r) ||
		unicode.Is(unicode.Cf, r) ||
		unicode.Is(unicode.Zl, r) ||
		unicode.Is(unicode.Zp, r)
}
