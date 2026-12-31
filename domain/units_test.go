package domain_test

import (
	"encoding/json"
	"errors"
	"math"
	"testing"

	"github.com/otuschhoff/kintai/domain"
)

func TestMinutesParseAndFormat(t *testing.T) {
	t.Parallel()

	tests := []struct {
		raw      string
		want     domain.Minutes
		wantHHMM string
		wantSign string
		wantDec  string
	}{
		{raw: "00:00", want: 0, wantHHMM: "00:00", wantSign: "00:00", wantDec: "0.00"},
		{raw: "08:30", want: 510, wantHHMM: "08:30", wantSign: "+08:30", wantDec: "8.50"},
		{raw: "+1:15", want: 75, wantHHMM: "01:15", wantSign: "+01:15", wantDec: "1.25"},
		{raw: "-12:45", want: -765, wantHHMM: "-12:45", wantSign: "-12:45", wantDec: "-12.75"},
		{raw: "120:05", want: 7205, wantHHMM: "120:05", wantSign: "+120:05", wantDec: "120.08"},
		{raw: "00:20", want: 20, wantHHMM: "00:20", wantSign: "+00:20", wantDec: "0.33"},
	}

	for _, tc := range tests {
		t.Run(tc.raw, func(t *testing.T) {
			t.Parallel()
			got, err := domain.ParseHHMM(tc.raw)
			if err != nil {
				t.Fatalf("ParseHHMM(%q) unexpected error: %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("ParseHHMM(%q) = %d, want %d", tc.raw, got, tc.want)
			}
			if got.FormatHHMM() != tc.wantHHMM {
				t.Fatalf("FormatHHMM() = %q, want %q", got.FormatHHMM(), tc.wantHHMM)
			}
			if got.FormatSignedHHMM() != tc.wantSign {
				t.Fatalf("FormatSignedHHMM() = %q, want %q", got.FormatSignedHHMM(), tc.wantSign)
			}
			if got.FormatDecimalHours() != tc.wantDec {
				t.Fatalf("FormatDecimalHours() = %q, want %q", got.FormatDecimalHours(), tc.wantDec)
			}
		})
	}
}

func TestMinutesInvalidAndOverflow(t *testing.T) {
	t.Parallel()

	for _, bad := range []string{"", "8", "08:60", "08:5", "ab:00", "08:-1"} {
		if _, err := domain.ParseHHMM(bad); !errors.Is(err, domain.ErrInvalidUnit) {
			t.Fatalf("ParseHHMM(%q) err = %v, want ErrInvalidUnit", bad, err)
		}
	}
	if _, err := domain.Minutes(math.MaxInt32).Add(1); !errors.Is(err, domain.ErrOverflow) {
		t.Fatalf("expected ErrOverflow on MaxInt32 + 1, got %v", err)
	}
	if _, err := domain.Minutes(math.MinInt32).Sub(1); !errors.Is(err, domain.ErrOverflow) {
		t.Fatalf("expected ErrOverflow on MinInt32 - 1, got %v", err)
	}
}

func TestCentiDaysParseRoundProRataAndJSON(t *testing.T) {
	t.Parallel()

	tests := []struct {
		raw  string
		want domain.CentiDays
		str  string
	}{
		{raw: "30", want: 3000, str: "30.00"},
		{raw: "25.5", want: 2550, str: "25.50"},
		{raw: "-2,75", want: -275, str: "-2.75"},
		{raw: "1.235", want: 124, str: "1.24"},
		{raw: "1.234", want: 123, str: "1.23"},
		{raw: ".5", want: 50, str: "0.50"},
	}

	for _, tc := range tests {
		t.Run(tc.raw, func(t *testing.T) {
			t.Parallel()
			got, err := domain.ParseCentiDays(tc.raw)
			if err != nil {
				t.Fatalf("ParseCentiDays(%q) err = %v", tc.raw, err)
			}
			if got != tc.want || got.String() != tc.str {
				t.Fatalf("got (%d, %q), want (%d, %q)", got, got.String(), tc.want, tc.str)
			}
		})
	}

	// Commercial half-day rounding boundaries: <0.25 -> .00, [0.25,0.75) -> .50, >=0.75 -> +1.00.
	roundCases := []struct {
		in   domain.CentiDays
		want domain.CentiDays
	}{
		{in: 1024, want: 1000},
		{in: 1025, want: 1050},
		{in: 1074, want: 1050},
		{in: 1075, want: 1100},
		{in: -1024, want: -1000},
		{in: -1025, want: -1050},
		{in: -1075, want: -1100},
	}
	for _, rc := range roundCases {
		if got := rc.in.RoundHalfDay(); got != rc.want {
			t.Fatalf("RoundHalfDay(%s) = %s, want %s", rc.in, got, rc.want)
		}
	}
}

func TestCentiDaysProRataAndJSON(t *testing.T) {
	t.Parallel()

	// Pro-rata: 30 days * 7/12 = 17.50 days; 25 days * 5/12 = 10.42 -> RoundHalfDay = 10.50.
	pr1, err := domain.CentiDays(3000).ProRata(7)
	if err != nil || pr1 != 1750 {
		t.Fatalf("30 * 7/12 = (%d, %v), want 1750", pr1, err)
	}
	pr2, err := domain.CentiDays(2500).ProRata(5)
	if err != nil || pr2 != 1042 || pr2.RoundHalfDay() != 1050 {
		t.Fatalf("25 * 5/12 = (%d, round=%d, err=%v), want (1042, 1050)", pr2, pr2.RoundHalfDay(), err)
	}
	if _, proErr := domain.CentiDays(3000).ProRata(13); !errors.Is(proErr, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for months=13, got %v", proErr)
	}

	// JSON round-trip (string & number).
	b, err := json.Marshal(domain.CentiDays(2550))
	if err != nil || string(b) != `"25.50"` {
		t.Fatalf("MarshalJSON got (%s, %v), want \"25.50\"", string(b), err)
	}
	var decoded domain.CentiDays
	if unmErr := json.Unmarshal([]byte(`"25.50"`), &decoded); unmErr != nil || decoded != 2550 {
		t.Fatalf("UnmarshalJSON string got (%d, %v)", decoded, unmErr)
	}
	if unmErr := json.Unmarshal([]byte(`12.5`), &decoded); unmErr != nil || decoded != 1250 {
		t.Fatalf("UnmarshalJSON number got (%d, %v)", decoded, unmErr)
	}
	if s := domain.CentiDays(math.MinInt64).String(); s != "-92233720368547758.08" {
		t.Fatalf("MinInt64 String() = %q", s)
	}
}

func TestCentiDaysOverflow(t *testing.T) {
	t.Parallel()

	if _, err := domain.CentiDaysFromDays(math.MaxInt64); !errors.Is(err, domain.ErrOverflow) {
		t.Fatalf("expected ErrOverflow, got %v", err)
	}
	if _, err := domain.CentiDays(math.MaxInt64).Add(1); !errors.Is(err, domain.ErrOverflow) {
		t.Fatalf("expected ErrOverflow on Add, got %v", err)
	}
	if _, err := domain.CentiDays(math.MinInt64).Sub(1); !errors.Is(err, domain.ErrOverflow) {
		t.Fatalf("expected ErrOverflow on Sub, got %v", err)
	}
}
