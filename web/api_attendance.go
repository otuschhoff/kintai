package web

import (
	"net/http"
	"strconv"

	"github.com/otuschhoff/kintai/auth"
	"github.com/otuschhoff/kintai/domain"
)

func (s *Server) registerAttendanceRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/dashboard", s.guard(auth.RoleEmployee, http.HandlerFunc(s.handleDashboard)))
	mux.Handle("GET /api/v1/timesheet/{year}/{month}", s.guard(auth.RoleEmployee, http.HandlerFunc(s.handleTimesheet)))
	mux.Handle("GET /api/v1/calendar/{year}", s.guard(auth.RoleEmployee, http.HandlerFunc(s.handleAnnualCalendar)))
	mux.Handle("POST /api/v1/clock", s.guard(auth.RoleEmployee, http.HandlerFunc(s.handleClock)))
	mux.Handle("GET /api/v1/presence", s.guard(auth.RoleEmployee, http.HandlerFunc(s.handlePresence)))
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	actor := actorFromRequest(r)
	if actor.CompanyID <= 0 || actor.EmployeeNo <= 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"unbound":        true,
			jsonKeyPrincipal: actor.Principal,
			"role_name":      actor.Role.String(),
		})
		return
	}
	emp := domain.EmployeeKey{CompanyID: actor.CompanyID, EmployeeNo: actor.EmployeeNo}
	dash, err := s.deps.Attendance.GetDashboard(r.Context(), emp)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dash)
}

func (s *Server) handleTimesheet(w http.ResponseWriter, r *http.Request) {
	actor := actorFromRequest(r)
	year, err := strconv.Atoi(r.PathValue("year"))
	if err != nil || year <= 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid year")
		return
	}
	month, err := strconv.Atoi(r.PathValue("month"))
	if err != nil || month < 1 || month > domain.MonthsPerYear {
		writeJSONError(w, http.StatusBadRequest, "invalid month")
		return
	}
	emp := domain.EmployeeKey{CompanyID: actor.CompanyID, EmployeeNo: actor.EmployeeNo}
	ts, err := s.deps.Attendance.GetMonthlyTimesheet(r.Context(), emp, year, month)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ts)
}

func (s *Server) handleAnnualCalendar(w http.ResponseWriter, r *http.Request) {
	actor := actorFromRequest(r)
	year, err := strconv.Atoi(r.PathValue("year"))
	if err != nil || year <= 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid year")
		return
	}
	emp := domain.EmployeeKey{CompanyID: actor.CompanyID, EmployeeNo: actor.EmployeeNo}
	cal, err := s.deps.Attendance.GetAnnualCalendar(r.Context(), emp, year)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cal)
}

type clockRequest struct {
	Action     domain.ClockAction `json:"action"`
	TerminalID int                `json:"terminal_id"`
}

func (s *Server) handleClock(w http.ResponseWriter, r *http.Request) {
	var body clockRequest
	if err := s.decodeJSON(w, r, &body); err != nil {
		writeDomainError(w, err)
		return
	}
	actor := actorFromRequest(r)
	emp := domain.EmployeeKey{CompanyID: actor.CompanyID, EmployeeNo: actor.EmployeeNo}
	ev, err := s.deps.Attendance.SubmitClockEvent(r.Context(), actor, emp, body.Action, body.TerminalID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	s.sse.Broadcast(SSEEvent{Type: "clock", Payload: ev})
	writeJSON(w, http.StatusCreated, ev)
}

func (s *Server) handlePresence(w http.ResponseWriter, r *http.Request) {
	actor := actorFromRequest(r)
	entries, err := s.deps.Attendance.GetPresenceBoard(r.Context(), actor)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entries)
}
