package domain

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	// MinutesPerHour is the number of minutes in one hour.
	MinutesPerHour = 60
	// MinutesPerDay is the number of minutes in a 24-hour day.
	MinutesPerDay = 24 * MinutesPerHour

	// CentiDayScale is 100 hundredths per full leave day (1.00 day == 100).
	CentiDayScale int64 = 100
	// HalfDay represents 0.50 leave days in CentiDays.
	HalfDay CentiDays = 50
	// FullDay represents 1.00 leave day in CentiDays.
	FullDay CentiDays = 100
	// MonthsPerYear is the number of calendar months in a year.
	MonthsPerYear = 12

	decimalBase          = 10
	centiDecimalPlaces   = 2
	halfDayLowerCutoff   = 25
	halfDayUpperCutoff   = 75
	decimalHoursScale    = 100
	halfMinutesPerHour   = MinutesPerHour / 2
	halfMonthsPerYear    = MonthsPerYear / 2
	maxMinutesPerHourIdx = 59
)

// Minutes is a deterministic fixed-point duration in exact integer minutes.
// Positive and negative durations (e.g. flextime balances) are supported without float64 drift.
type Minutes int32

// ParseHHMM parses an "HH:MM", "+HH:MM", or "-HH:MM" string into Minutes.
// Hours may exceed 24 to represent cumulative balances (e.g. "125:30" or "-12:45").
func ParseHHMM(raw string) (Minutes, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("%w: empty HH:MM", ErrInvalidUnit)
	}
	neg := false
	switch s[0] {
	case '-':
		neg = true
		s = s[1:]
	case '+':
		s = s[1:]
	}
	hStr, mStr, ok := strings.Cut(s, ":")
	if !ok || hStr == "" || len(mStr) != centiDecimalPlaces {
		return 0, fmt.Errorf("%w: invalid HH:MM %q", ErrInvalidUnit, raw)
	}
	hours, err := strconv.ParseInt(hStr, decimalBase, 64)
	if err != nil || hours < 0 {
		return 0, fmt.Errorf("%w: invalid hours in %q", ErrInvalidUnit, raw)
	}
	mins, err := strconv.ParseInt(mStr, decimalBase, 64)
	if err != nil || mins < 0 || mins > maxMinutesPerHourIdx {
		return 0, fmt.Errorf("%w: invalid minutes in %q", ErrInvalidUnit, raw)
	}
	if hours > math.MaxInt32/MinutesPerHour {
		return 0, fmt.Errorf("%w: duration %q exceeds int32 minutes", ErrOverflow, raw)
	}
	total := hours*MinutesPerHour + mins
	if neg {
		total = -total
	}
	if total > math.MaxInt32 || total < math.MinInt32 {
		return 0, fmt.Errorf("%w: duration %q exceeds int32 minutes", ErrOverflow, raw)
	}
	return Minutes(total), nil
}

// Add returns m + other, returning ErrOverflow if the sum exceeds int32 range.
func (m Minutes) Add(other Minutes) (Minutes, error) {
	sum := int64(m) + int64(other)
	if sum > math.MaxInt32 || sum < math.MinInt32 {
		return 0, fmt.Errorf("%w: %d + %d minutes", ErrOverflow, m, other)
	}
	return Minutes(sum), nil
}

// Sub returns m - other, returning ErrOverflow if the difference exceeds int32 range.
func (m Minutes) Sub(other Minutes) (Minutes, error) {
	diff := int64(m) - int64(other)
	if diff > math.MaxInt32 || diff < math.MinInt32 {
		return 0, fmt.Errorf("%w: %d - %d minutes", ErrOverflow, m, other)
	}
	return Minutes(diff), nil
}

// FormatHHMM formats m as "HH:MM" (with a leading "-" for negative values).
func (m Minutes) FormatHHMM() string {
	v := int64(m)
	sign := ""
	if v < 0 {
		sign = "-"
		v = -v
	}
	return fmt.Sprintf("%s%02d:%02d", sign, v/MinutesPerHour, v%MinutesPerHour)
}

// FormatSignedHHMM formats m with an explicit "+" or "-" sign ("00:00" for zero).
func (m Minutes) FormatSignedHHMM() string {
	if m > 0 {
		return "+" + m.FormatHHMM()
	}
	return m.FormatHHMM()
}

// FormatDecimalHours formats m as decimal hours with 2 fractional digits (e.g. 90 -> "1.50")
// using pure integer half-away-from-zero rounding.
func (m Minutes) FormatDecimalHours() string {
	v := int64(m)
	sign := ""
	if v < 0 {
		sign = "-"
		v = -v
	}
	scaled := (v*decimalHoursScale + halfMinutesPerHour) / MinutesPerHour
	return fmt.Sprintf("%s%d.%02d", sign, scaled/decimalHoursScale, scaled%decimalHoursScale)
}

// String implements [fmt.Stringer] using FormatHHMM.
func (m Minutes) String() string {
	return m.FormatHHMM()
}

// CentiDays is a deterministic fixed-point leave quantity in hundredths of a day (100 == 1.00 day).
// Zero IEEE-754 float64 arithmetic is used for vacation entitlements, carry-over, or balances.
type CentiDays int64

// CentiDaysFromDays converts whole days to CentiDays with overflow checking.
func CentiDaysFromDays(days int64) (CentiDays, error) {
	if days > math.MaxInt64/CentiDayScale || days < math.MinInt64/CentiDayScale {
		return 0, fmt.Errorf("%w: %d days exceeds CentiDays range", ErrOverflow, days)
	}
	return CentiDays(days * CentiDayScale), nil
}

// ParseCentiDays parses a base-10 decimal day string (accepting "." or "," as separator,
// e.g. "30", "12.5", "-2,50") into CentiDays, rounding half-away-from-zero beyond 2 decimal places.
func ParseCentiDays(raw string) (CentiDays, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("%w: empty CentiDays", ErrInvalidUnit)
	}
	s = strings.ReplaceAll(s, ",", ".")
	neg := false
	switch s[0] {
	case '-':
		neg = true
		s = s[1:]
	case '+':
		s = s[1:]
	}
	if s == "" {
		return 0, fmt.Errorf("%w: invalid CentiDays %q", ErrInvalidUnit, raw)
	}
	intPart, fracPart, hasDot := strings.Cut(s, ".")
	if hasDot && strings.ContainsRune(fracPart, '.') {
		return 0, fmt.Errorf("%w: multiple decimal separators in %q", ErrInvalidUnit, raw)
	}
	if intPart == "" && fracPart == "" {
		return 0, fmt.Errorf("%w: invalid CentiDays %q", ErrInvalidUnit, raw)
	}
	var whole int64
	if intPart != "" {
		parsed, err := strconv.ParseInt(intPart, decimalBase, 64)
		if err != nil || parsed < 0 {
			return 0, fmt.Errorf("%w: invalid integer part in %q", ErrInvalidUnit, raw)
		}
		whole = parsed
	}
	frac, err := parseCentiFraction(fracPart)
	if err != nil {
		return 0, fmt.Errorf("%w: %q", err, raw)
	}
	if whole > (math.MaxInt64-frac)/CentiDayScale {
		return 0, fmt.Errorf("%w: %q exceeds CentiDays range", ErrOverflow, raw)
	}
	total := whole*CentiDayScale + frac
	if neg {
		total = -total
	}
	return CentiDays(total), nil
}

func parseCentiFraction(fracPart string) (int64, error) {
	for i := range len(fracPart) {
		if fracPart[i] < '0' || fracPart[i] > '9' {
			return 0, ErrInvalidUnit
		}
	}
	var frac int64
	limit := min(len(fracPart), centiDecimalPlaces)
	for i := range limit {
		frac = frac*decimalBase + int64(fracPart[i]-'0')
	}
	for i := limit; i < centiDecimalPlaces; i++ {
		frac *= decimalBase
	}
	if len(fracPart) > centiDecimalPlaces && fracPart[centiDecimalPlaces] >= '5' {
		frac++
	}
	return frac, nil
}

// Add returns c + other with overflow checking.
func (c CentiDays) Add(other CentiDays) (CentiDays, error) {
	if (other > 0 && c > CentiDays(math.MaxInt64)-other) ||
		(other < 0 && c < CentiDays(math.MinInt64)-other) {
		return 0, fmt.Errorf("%w: %s + %s days", ErrOverflow, c, other)
	}
	return c + other, nil
}

// Sub returns c - other with overflow checking.
func (c CentiDays) Sub(other CentiDays) (CentiDays, error) {
	if (other < 0 && c > CentiDays(math.MaxInt64)+other) ||
		(other > 0 && c < CentiDays(math.MinInt64)+other) {
		return 0, fmt.Errorf("%w: %s - %s days", ErrOverflow, c, other)
	}
	return c - other, nil
}

// ProRata scales an annual entitlement c by months/12 using half-away-from-zero rounding to 0.01 day.
func (c CentiDays) ProRata(months int) (CentiDays, error) {
	if months < 0 || months > MonthsPerYear {
		return 0, ValidationError{Field: "months", Reason: "must be between 0 and 12"}
	}
	if months == 0 || c == 0 {
		return 0, nil
	}
	if months == MonthsPerYear {
		return c, nil
	}
	v := int64(c)
	neg := v < 0
	if neg {
		if v == math.MinInt64 {
			return 0, fmt.Errorf("%w: pro-rata on MinInt64", ErrOverflow)
		}
		v = -v
	}
	m := int64(months)
	if v > (math.MaxInt64-halfMonthsPerYear)/m {
		return 0, fmt.Errorf("%w: pro-rata overflow", ErrOverflow)
	}
	res := (v*m + halfMonthsPerYear) / MonthsPerYear
	if neg {
		res = -res
	}
	return CentiDays(res), nil
}

// RoundHalfDay applies commercial half-day rounding matching legacy leave rules:
// fractional part < 0.25 -> .00, [0.25, 0.75) -> .50, >= 0.75 -> +1.00 (symmetric for negatives).
func (c CentiDays) RoundHalfDay() CentiDays {
	v := int64(c)
	neg := v < 0
	if neg {
		v = -v
	}
	whole := (v / CentiDayScale) * CentiDayScale
	rem := v % CentiDayScale
	var rounded int64
	switch {
	case rem < halfDayLowerCutoff:
		rounded = whole
	case rem < halfDayUpperCutoff:
		rounded = whole + int64(HalfDay)
	default:
		rounded = whole + CentiDayScale
	}
	if neg {
		return CentiDays(-rounded)
	}
	return CentiDays(rounded)
}

// String formats c with 2 decimal places (e.g. 2550 -> "25.50", -150 -> "-1.50").
func (c CentiDays) String() string {
	v := int64(c)
	sign := ""
	var mag uint64
	if v < 0 {
		sign = "-"
		if v == math.MinInt64 {
			mag = uint64(math.MaxInt64) + 1
		} else {
			mag = uint64(-v)
		}
	} else {
		mag = uint64(v)
	}
	scale := uint64(CentiDayScale)
	return fmt.Sprintf("%s%d.%02d", sign, mag/scale, mag%scale)
}

// MarshalJSON encodes CentiDays as a canonical decimal string (e.g. "25.50") to avoid JS float drift.
func (c CentiDays) MarshalJSON() ([]byte, error) {
	data, err := json.Marshal(c.String())
	if err != nil {
		return nil, fmt.Errorf("marshal CentiDays: %w", err)
	}
	return data, nil
}

// UnmarshalJSON decodes CentiDays from either a JSON string ("25.50") or a JSON number (25.5).
func (c *CentiDays) UnmarshalJSON(data []byte) error {
	raw := strings.TrimSpace(string(data))
	if raw == "" || raw == "null" {
		*c = 0
		return nil
	}
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidUnit, err)
		}
		parsed, err := ParseCentiDays(s)
		if err != nil {
			return err
		}
		*c = parsed
		return nil
	}
	parsed, err := ParseCentiDays(raw)
	if err != nil {
		return err
	}
	*c = parsed
	return nil
}
