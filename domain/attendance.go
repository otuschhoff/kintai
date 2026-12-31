package domain

import (
	"strings"
	"time"
)

// ClockAction represents a virtual or hardware terminal booking action code.
type ClockAction string

const (
	// ActionClockIn is a standard work clock-in (Kommen).
	ActionClockIn ClockAction = "B1"
	// ActionClockOut is a standard work clock-out (Gehen).
	ActionClockOut ClockAction = "B2"
	// ActionErrandStart is a business errand start (Dienstgang).
	ActionErrandStart ClockAction = "B3"
	// ActionErrandAlt is an alternate business errand code.
	ActionErrandAlt ClockAction = "B4"
	// ActionHomeOffice is a flexible home-office clock action (HAF).
	ActionHomeOffice ClockAction = "B5"
	// ActionMobileWork is a mobile-working clock action (MW).
	ActionMobileWork ClockAction = "B6"
	// ActionBusinessAbsenceStart is a multi-day business absence start (BA).
	ActionBusinessAbsenceStart ClockAction = "BA"
	// ActionBusinessAbsenceAlt is an alternate business absence code.
	ActionBusinessAbsenceAlt ClockAction = "BB"
)

// IsValid reports whether a is a supported virtual-terminal clock action.
func (a ClockAction) IsValid() bool {
	switch a {
	case ActionClockIn, ActionClockOut, ActionErrandStart, ActionErrandAlt,
		ActionHomeOffice, ActionMobileWork, ActionBusinessAbsenceStart, ActionBusinessAbsenceAlt:
		return true
	default:
		return false
	}
}

// PresenceStatus categorizes an employee's current attendance state for the Presence Board.
type PresenceStatus string

const (
	// PresenceOnSite indicates an open on-site work interval or recent physical entry.
	PresenceOnSite PresenceStatus = "on_site"
	// PresenceRemote indicates an open remote/mobile work interval (HAF/MW) or home-office day.
	PresenceRemote PresenceStatus = "remote"
	// PresenceAbsent indicates a planned or approved absence today.
	PresenceAbsent PresenceStatus = "absent"
	// PresenceClockedOut indicates the employee has clocked out or has no open interval today.
	PresenceClockedOut PresenceStatus = "clocked_out"
	// PresenceOffSchedule indicates a non-working day (weekend, holiday, or zero target time).
	PresenceOffSchedule PresenceStatus = "off_schedule"
)

// BookingKey describes a configured time or absence code from BSCHLUESSEL.
type BookingKey struct {
	Code           string `json:"code"`
	Label          string `json:"label"`
	UnitMode       string `json:"unit_mode"`       // "G" full day, "H" half day, "F" interval, "S" hours
	Category       string `json:"category"`        // BSART
	CalendarBucket string `json:"calendar_bucket"` // BSPK ("U"=vacation, "K"=sick, "F"=holiday, etc.)
	SkipRounding   bool   `json:"skip_rounding"`
	SkipBreaks     bool   `json:"skip_breaks"`
}

// IsHalfDay reports whether this booking key consumes 0.50 leave days.
func (k BookingKey) IsHalfDay() bool {
	return strings.EqualFold(strings.TrimSpace(k.UnitMode), "H")
}

// IsVacation reports whether this booking key counts against vacation balances.
func (k BookingKey) IsVacation() bool {
	return strings.EqualFold(strings.TrimSpace(k.CalendarBucket), "U")
}

// IsMedicalPrivacy reports whether this booking key represents sickness/medical absence
// that must be masked from non-HR viewers on the Presence Board.
func (k BookingKey) IsMedicalPrivacy() bool {
	return strings.EqualFold(strings.TrimSpace(k.CalendarBucket), "K")
}

// BookingInterval represents a single clock-in/clock-out interval (BUZEITEN).
type BookingInterval struct {
	SeqNo       int     `json:"seq_no"`
	RawIn       string  `json:"raw_in"`
	RawOut      string  `json:"raw_out"`
	CalcIn      string  `json:"calc_in"`
	CalcOut     string  `json:"calc_out"`
	Actual      Minutes `json:"actual_minutes"`
	Break       Minutes `json:"break_minutes"`
	Uncredited  Minutes `json:"uncredited_minutes"`
	BookingCode string  `json:"booking_code"`
	NextDay     bool    `json:"next_day"`
	Deleted     bool    `json:"deleted"`
	Note        string  `json:"note"`
	ModifiedBy  string  `json:"modified_by"`
}

// Break represents a deducted or manually entered break (BUPAUSEN).
type Break struct {
	SeqNo      int     `json:"seq_no"`
	FromHHMM   string  `json:"from_hhmm"`
	ToHHMM     string  `json:"to_hhmm"`
	Duration   Minutes `json:"duration_minutes"`
	Deleted    bool    `json:"deleted"`
	Note       string  `json:"note"`
	ModifiedBy string  `json:"modified_by"`
}

// BookingDay aggregates one calendar day of attendance for an employee (BUCHUNGEN + children).
type BookingDay struct {
	Employee      EmployeeKey       `json:"employee"`
	Date          time.Time         `json:"date"`
	DayPlanID     int               `json:"day_plan_id"`
	Target        Minutes           `json:"target_minutes"`
	Actual        Minutes           `json:"actual_minutes"`
	BreakTotal    Minutes           `json:"break_minutes"`
	Balance       Minutes           `json:"balance_minutes"`
	Uncredited    Minutes           `json:"uncredited_minutes"`
	ErrorCode     int               `json:"error_code"`
	CalendarCode1 string            `json:"calendar_code_1"`
	CalendarCode2 string            `json:"calendar_code_2"`
	Intervals     []BookingInterval `json:"intervals,omitempty"`
	Breaks        []Break           `json:"breaks,omitempty"`
}

// ClockEvent represents a virtual-terminal clock submission destined for STEMPELUNGEN.
type ClockEvent struct {
	Employee   EmployeeKey `json:"employee"`
	TerminalID int         `json:"terminal_id"`
	Action     ClockAction `json:"action"`
	Timestamp  time.Time   `json:"timestamp"`
	Note       string      `json:"note,omitempty"`
}

// Validate checks that a virtual-terminal clock event is well-formed.
func (e ClockEvent) Validate() error {
	if err := e.Employee.Validate(); err != nil {
		return err
	}
	if e.TerminalID <= 0 {
		return ValidationError{Field: "terminal_id", Reason: reasonPositive}
	}
	if !e.Action.IsValid() {
		return ValidationError{Field: "action", Reason: "unsupported clock action"}
	}
	if e.Timestamp.IsZero() {
		return ValidationError{Field: "timestamp", Reason: reasonRequired}
	}
	return nil
}

// PresenceEntry summarizes one employee's live Presence Board row.
type PresenceEntry struct {
	Employee       EmployeeKey    `json:"employee"`
	DisplayName    string         `json:"display_name"`
	Department     string         `json:"department"`
	Status         PresenceStatus `json:"status"`
	StatusLabel    string         `json:"status_label"`
	SinceHHMM      string         `json:"since_hhmm,omitempty"`
	AbsentUntil    *time.Time     `json:"absent_until,omitempty"`
	ExpectedReturn *time.Time     `json:"expected_return,omitempty"`
	LongAbsence    bool           `json:"long_absence,omitempty"`
}

// DayPlan describes a scheduled daily working-time template (TAGESPLAENE).
type DayPlan struct {
	ID            int       `json:"id"`
	ValidFrom     time.Time `json:"valid_from"`
	Name          string    `json:"name"`
	Target        Minutes   `json:"target_minutes"`
	HasTarget     bool      `json:"has_target"`
	BreakGroupID  int       `json:"break_group_id"`
	RoundingGroup int       `json:"rounding_group"`
}

// BreakRule describes a statutory threshold break deduction rule (PAUSEN).
type BreakRule struct {
	GroupID     int     `json:"group_id"`
	Threshold   Minutes `json:"threshold_minutes"`
	Deduction   Minutes `json:"deduction_minutes"`
	WindowFrom  string  `json:"window_from,omitempty"`
	WindowTo    string  `json:"window_to,omitempty"`
	IsThreshold bool    `json:"is_threshold"`
}

// Holiday represents a public or site holiday entry (FEIERTAGE).
type Holiday struct {
	GroupID int       `json:"group_id"`
	Date    time.Time `json:"date"`
	Name    string    `json:"name"`
	HalfDay bool      `json:"half_day"`
}
