package web

import (
	"net/http"
	"strconv"

	"github.com/otuschhoff/kintai/auth"
	"github.com/otuschhoff/kintai/domain"
)

func (s *Server) registerLeaveRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/leave/balance/{year}", s.guard(auth.RoleEmployee, http.HandlerFunc(s.handleLeaveBalance)))
	mux.Handle("GET /api/v1/leave/project/{year}", s.guard(auth.RoleEmployee, http.HandlerFunc(s.handleLeaveProject)))
}

func (s *Server) handleLeaveBalance(w http.ResponseWriter, r *http.Request) {
	year, err := strconv.Atoi(r.PathValue("year"))
	if err != nil || year <= 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid year")
		return
	}
	actor := actorFromRequest(r)
	emp := domain.EmployeeKey{CompanyID: actor.CompanyID, EmployeeNo: actor.EmployeeNo}
	res, err := s.deps.Leave.Recalculate(r.Context(), nil, emp, year, "", false)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleLeaveProject(w http.ResponseWriter, r *http.Request) {
	year, err := strconv.Atoi(r.PathValue("year"))
	if err != nil || year <= 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid year")
		return
	}
	days, err := domain.ParseCentiDays(r.URL.Query().Get("days"))
	if err != nil {
		writeDomainError(w, err)
		return
	}
	actor := actorFromRequest(r)
	emp := domain.EmployeeKey{CompanyID: actor.CompanyID, EmployeeNo: actor.EmployeeNo}
	proj, neg, err := s.deps.Leave.ProjectAfterRequest(r.Context(), nil, emp, year, days)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"projected_remaining":      proj,
		"negative_balance_warning": neg,
	})
}
