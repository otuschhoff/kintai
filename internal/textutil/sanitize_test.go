package textutil_test

import (
	"testing"

	"github.com/otuschhoff/kintai/internal/textutil"
)

func TestSanitizeLog(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "plain_ascii", in: "hello world", want: "hello world"},
		{name: "crlf_injection", in: "user\r\nFAKE=1\tentry", want: "user  FAKE=1 entry"},
		{name: "null_and_bell_stripped", in: "abc\x00\x07\x1b[31mred", want: "abc[31mred"},
		{name: "unicode_bidi_and_line_sep", in: "ok\u202e\u2028next\u2029end", want: "oknextend"},
		{name: "invalid_utf8", in: "bad\xff\xfeutf8", want: "bad?utf8"},
		{name: "umlauts_and_kanji", in: "Urlaub 勤怠 Übung", want: "Urlaub 勤怠 Übung"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := textutil.SanitizeLog(tc.in)
			if got != tc.want {
				t.Fatalf("SanitizeLog(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestSanitizeSingleLine(t *testing.T) {
	t.Parallel()

	if got := textutil.SanitizeSingleLine("  hello\nworld  ", 0); got != "hello world" {
		t.Fatalf("unlimited got %q", got)
	}
	if got := textutil.SanitizeSingleLine("ÄÖÜ勤怠", 4); got != "ÄÖÜ勤" {
		t.Fatalf("rune truncation got %q, want ÄÖÜ勤", got)
	}
}

func TestSanitizeCSVCell(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "normal", in: "Vacation", want: "Vacation"},
		{name: "equals_formula", in: "=CMD|' /C calc'!A0", want: "'=CMD|' /C calc'!A0"},
		{name: "plus_formula", in: "+1+1", want: "'+1+1"},
		{name: "minus_formula", in: "-10", want: "'-10"},
		{name: "at_formula", in: "@SUM(A1:A2)", want: "'@SUM(A1:A2)"},
		{name: "leading_space_before_formula", in: "  =1+1", want: "'  =1+1"},
		{name: "crlf_in_cell", in: "line1\r\nline2", want: "line1  line2"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := textutil.SanitizeCSVCell(tc.in)
			if got != tc.want {
				t.Fatalf("SanitizeCSVCell(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
