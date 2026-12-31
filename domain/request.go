package domain

import (
	"fmt"
	"strings"
	"time"
)

// WorkflowLevel encodes the exact legacy multi-level approval state (ANAKTUELLEEBENE / BAAKTUELLEEBENE).
type WorkflowLevel int

const (
	// LevelBooked indicates the approved request has been committed to calendar/bookings.
	LevelBooked WorkflowLevel = -100
	// LevelWithdrawn indicates the requesting employee cancelled/withdrew the open request.
	LevelWithdrawn WorkflowLevel = -4
	// LevelRejected indicates an authorized approver or HR rejected the request.
	LevelRejected WorkflowLevel = -3
	// LevelExpired indicates an unacted open request auto-expired after the configured timeout.
	LevelExpired WorkflowLevel = -2
	// LevelQueuedToBook indicates final approval was granted and the background committer will book it.
	LevelQueuedToBook WorkflowLevel = -1
	// LevelSubmitted indicates a newly submitted draft/open request before level routing.
	LevelSubmitted WorkflowLevel = 0
	// LevelFirstApprover indicates the request is awaiting Level 1 manager approval.
	LevelFirstApprover WorkflowLevel = 1
)

// IsOpen reports whether the workflow level represents a pending request awaiting action.
func (l WorkflowLevel) IsOpen() bool {
	return l >= LevelSubmitted
}

// IsTerminal reports whether the workflow level is a final state with no further transitions.
func (l WorkflowLevel) IsTerminal() bool {
	switch l {
	case LevelBooked, LevelWithdrawn, LevelRejected, LevelExpired:
		return true
	case LevelQueuedToBook, LevelSubmitted, LevelFirstApprover:
		return false
	default:
		return false
	}
}

// CanTransition reports whether moving from current level to next level is permitted.
func CanTransition(from, to WorkflowLevel) bool {
	if from.IsTerminal() {
		return false
	}
	if from == LevelQueuedToBook {
		return to == LevelBooked
	}
	// Open levels (>= 0): may advance to a higher approval level, finish to LevelQueuedToBook,
	// or terminate via Reject, Withdraw, or Expire.
	switch to {
	case LevelQueuedToBook, LevelRejected, LevelWithdrawn, LevelExpired:
		return true
	case LevelBooked, LevelSubmitted:
		return false
	case LevelFirstApprover:
		return to > from
	default:
		return to > from && to >= LevelFirstApprover
	}
}

// ValidateTransition returns ErrInvalidStateTransition if moving from -> to is disallowed.
func ValidateTransition(from, to WorkflowLevel) error {
	if !CanTransition(from, to) {
		return fmt.Errorf("%w: %d -> %d", ErrInvalidStateTransition, from, to)
	}
	return nil
}

// AbsenceRequest represents an employee absence, vacation, business-trip, or flextime request (ANTRAEGE).
type AbsenceRequest struct {
	ID              int64         `json:"id"`
	Employee        EmployeeKey   `json:"employee"`
	FromDate        time.Time     `json:"from_date"`
	ToDate          time.Time     `json:"to_date"`
	BookingCode     string        `json:"booking_code"`
	CurrentLevel    WorkflowLevel `json:"current_level"`
	TargetLevel     WorkflowLevel `json:"target_level"`
	CancelTargetID  *int64        `json:"cancel_target_id,omitempty"`
	Comment         string        `json:"comment"`
	OnlyTargetDays  bool          `json:"only_target_days"`
	IncludeHolidays bool          `json:"include_holidays"`
	IncludeSaturday bool          `json:"include_saturday"`
	IncludeSunday   bool          `json:"include_sunday"`
	RequestedDays   CentiDays     `json:"requested_days"`
	CreatedAt       time.Time     `json:"created_at"`
}

// Validate checks absence request invariants before persistence.
func (r AbsenceRequest) Validate() error {
	if err := r.Employee.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(r.BookingCode) == "" {
		return ValidationError{Field: "booking_code", Reason: reasonRequired}
	}
	if r.FromDate.IsZero() || r.ToDate.IsZero() {
		return ValidationError{Field: "date_range", Reason: "from_date and to_date are required"}
	}
	if r.ToDate.Before(r.FromDate) {
		return ValidationError{Field: "to_date", Reason: "must not precede from_date"}
	}
	return nil
}

// BookingIntervalEdit describes one proposed interval change inside a BookingCorrectionRequest.
type BookingIntervalEdit struct {
	OrigSeqNo   int    `json:"orig_seq_no"`
	Deleted     bool   `json:"deleted"`
	NextDay     bool   `json:"next_day"`
	CalcIn      string `json:"calc_in"`
	CalcOut     string `json:"calc_out"`
	BookingCode string `json:"booking_code"`
	Note        string `json:"note"`
}

// BookingBreakEdit describes one proposed break change inside a BookingCorrectionRequest.
type BookingBreakEdit struct {
	OrigSeqNo int    `json:"orig_seq_no"`
	Deleted   bool   `json:"deleted"`
	FromHHMM  string `json:"from_hhmm"`
	ToHHMM    string `json:"to_hhmm"`
	Note      string `json:"note"`
}

// BookingCorrectionRequest represents a manual time/break correction request (BUCHUNGSANTRAEGE).
type BookingCorrectionRequest struct {
	ID           int64                 `json:"id"`
	Employee     EmployeeKey           `json:"employee"`
	Day          time.Time             `json:"day"`
	CurrentLevel WorkflowLevel         `json:"current_level"`
	Comment      string                `json:"comment"`
	Intervals    []BookingIntervalEdit `json:"intervals,omitempty"`
	Breaks       []BookingBreakEdit    `json:"breaks,omitempty"`
	CreatedAt    time.Time             `json:"created_at"`
}

// Validate checks booking correction request invariants before persistence.
func (r BookingCorrectionRequest) Validate() error {
	if err := r.Employee.Validate(); err != nil {
		return err
	}
	if r.Day.IsZero() {
		return ValidationError{Field: "day", Reason: reasonRequired}
	}
	if len(r.Intervals) == 0 && len(r.Breaks) == 0 {
		return ValidationError{Field: "edits", Reason: "at least one interval or break edit is required"}
	}
	return nil
}

// ApprovalHistoryEntry records a single workflow audit event (ANTRAGBEARBEITUNGHISTORY / BUCHUNGSANTRAEGEHISTORY).
type ApprovalHistoryEntry struct {
	RequestID int64         `json:"request_id"`
	ActorID   int           `json:"actor_id"`
	ActorName string        `json:"actor_name"`
	FromLevel WorkflowLevel `json:"from_level"`
	ToLevel   WorkflowLevel `json:"to_level"`
	Comment   string        `json:"comment"`
	Timestamp time.Time     `json:"timestamp"`
}
