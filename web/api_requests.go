package web

import (
	"net/http"
	"strconv"

	"github.com/otuschhoff/kintai/approval"
	"github.com/otuschhoff/kintai/auth"
	"github.com/otuschhoff/kintai/domain"
)

func (s *Server) registerRequestRoutes(mux *http.ServeMux) {
	routes := []struct {
		pattern string
		handler http.HandlerFunc
	}{
		{"POST /api/v1/requests/absences", s.handleSubmitAbsence},
		{"POST /api/v1/requests/absences/{id}/cancel", s.handleCancelAbsence},
		{"POST /api/v1/requests/absences/{id}/decision", s.handleAbsenceDecision},
		{"POST /api/v1/requests/corrections", s.handleSubmitCorrection},
		{"POST /api/v1/requests/corrections/{id}/decision", s.handleCorrectionDecision},
	}
	for _, rt := range routes {
		mux.Handle(rt.pattern, s.guard(auth.RoleEmployee, rt.handler))
	}
}

func (s *Server) handleSubmitAbsence(w http.ResponseWriter, r *http.Request) {
	var req domain.AbsenceRequest
	if err := s.decodeJSON(w, r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	actor := actorFromRequest(r)
	// Always bind non-HR self-service submissions to the authenticated session's employee key.
	if !actor.Role.AtLeast(auth.RoleHR) {
		req.Employee = domain.EmployeeKey{CompanyID: actor.CompanyID, EmployeeNo: actor.EmployeeNo}
	}
	res, err := s.deps.Approval.SubmitAbsenceRequest(r.Context(), actor, req)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	s.sse.Broadcast(SSEEvent{Type: "absence_submitted", Payload: res})
	writeJSON(w, http.StatusCreated, res)
}

type commentBody struct {
	Comment string `json:"comment"`
}

func (s *Server) handleCancelAbsence(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid request id")
		return
	}
	var body commentBody
	if decErr := s.decodeJSON(w, r, &body); decErr != nil {
		writeDomainError(w, decErr)
		return
	}
	res, err := s.deps.Approval.SubmitAbsenceCancellation(r.Context(), actorFromRequest(r), id, body.Comment)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	s.sse.Broadcast(SSEEvent{Type: "absence_cancelled", Payload: res})
	writeJSON(w, http.StatusCreated, res)
}

type decisionBody struct {
	Action  approval.DecisionAction `json:"action"`
	Comment string                  `json:"comment"`
}

func (s *Server) handleAbsenceDecision(w http.ResponseWriter, r *http.Request) {
	s.handleWorkflowDecision(w, r, true)
}

func (s *Server) handleCorrectionDecision(w http.ResponseWriter, r *http.Request) {
	s.handleWorkflowDecision(w, r, false)
}

func (s *Server) handleWorkflowDecision(w http.ResponseWriter, r *http.Request, isAbsence bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid request id")
		return
	}
	var body decisionBody
	if decErr := s.decodeJSON(w, r, &body); decErr != nil {
		writeDomainError(w, decErr)
		return
	}
	var nextLvl domain.WorkflowLevel
	if isAbsence {
		nextLvl, err = s.deps.Approval.ActOnAbsenceRequest(r.Context(), actorFromRequest(r), id, body.Action, body.Comment)
	} else {
		nextLvl, err = s.deps.Approval.ActOnBookingCorrection(r.Context(), actorFromRequest(r), id, body.Action, body.Comment)
	}
	if err != nil {
		writeDomainError(w, err)
		return
	}
	payload := map[string]any{"request_id": id, "next_level": nextLvl, "action": body.Action}
	s.sse.Broadcast(SSEEvent{Type: "workflow_decision", Payload: payload})
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleSubmitCorrection(w http.ResponseWriter, r *http.Request) {
	var req domain.BookingCorrectionRequest
	if err := s.decodeJSON(w, r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	actor := actorFromRequest(r)
	if !actor.Role.AtLeast(auth.RoleHR) {
		req.Employee = domain.EmployeeKey{CompanyID: actor.CompanyID, EmployeeNo: actor.EmployeeNo}
	}
	id, lvl, err := s.deps.Approval.SubmitBookingCorrection(r.Context(), actor, req)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	payload := map[string]any{"request_id": id, "initial_level": lvl}
	s.sse.Broadcast(SSEEvent{Type: "correction_submitted", Payload: payload})
	writeJSON(w, http.StatusCreated, payload)
}
