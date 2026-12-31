package web

import (
	"net/http"
	"strconv"
	"time"

	"github.com/otuschhoff/kintai/auth"
	"github.com/otuschhoff/kintai/domain"
	"github.com/otuschhoff/kintai/store"
)

func (s *Server) registerHRAdminRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/hr/employees", s.guard(auth.RoleHR, http.HandlerFunc(s.handleHRListEmployees)))
	mux.Handle("POST /api/v1/hr/employees", s.guard(auth.RoleHR, http.HandlerFunc(s.handleHRUpsertEmployee)))
	mux.Handle("POST /api/v1/hr/employees/offboard", s.guard(auth.RoleHR, http.HandlerFunc(s.handleHROffboard)))
	mux.Handle("POST /api/v1/hr/day-correction", s.guard(auth.RoleHR, http.HandlerFunc(s.handleHRCorrectDay)))
	mux.Handle("GET /api/v1/hr/booking-errors", s.guard(auth.RoleHR, http.HandlerFunc(s.handleHRBookingErrors)))
	mux.Handle("POST /api/v1/hr/bulk-booking", s.guard(auth.RoleHR, http.HandlerFunc(s.handleHRBulkBooking)))
	mux.Handle("POST /api/v1/hr/account-override", s.guard(auth.RoleHR, http.HandlerFunc(s.handleHRAccountOverride)))
	mux.Handle("POST /api/v1/hr/leave-adjustment", s.guard(auth.RoleHR, http.HandlerFunc(s.handleHRLeaveAdjustment)))
	mux.Handle("PUT /api/v1/hr/approval-chain", s.guard(auth.RoleHR, http.HandlerFunc(s.handleHRApprovalChain)))
	mux.Handle("GET /api/v1/hr/azg-alerts", s.guard(auth.RoleHR, http.HandlerFunc(s.handleHRAZGAlerts)))
}

func (s *Server) handleHRListEmployees(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	emps, err := s.deps.Store.ListEmployees(r.Context(), nil, store.EmployeeFilter{
		Department: q.Get("department"),
		CostCenter: q.Get("cost_center"),
		ActiveOnly: q.Get("active_only") == "true",
		Search:     q.Get("q"),
		Page: store.PageRequest{
			Limit:   limit,
			Offset:  offset,
			SortBy:  q.Get("sort_by"),
			SortDir: q.Get("sort_dir"),
		},
	}, time.Now().UTC())
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, emps)
}

type hrUpsertEmployeeBody struct {
	Employee  domain.Employee `json:"employee"`
	SyncBadge bool            `json:"sync_badge"`
}

func (s *Server) handleHRUpsertEmployee(w http.ResponseWriter, r *http.Request) {
	var body hrUpsertEmployeeBody
	if err := s.decodeJSON(w, r, &body); err != nil {
		writeDomainError(w, err)
		return
	}
	if err := s.deps.HRAdmin.UpsertEmployee(r.Context(), actorFromRequest(r), body.Employee, body.SyncBadge); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{jsonKeyStatus: "saved"})
}

type hrOffboardBody struct {
	Employee       domain.EmployeeKey `json:"employee"`
	ExitDate       time.Time          `json:"exit_date"`
	DeletePostExit bool               `json:"delete_post_exit"`
}

func (s *Server) handleHROffboard(w http.ResponseWriter, r *http.Request) {
	var body hrOffboardBody
	if err := s.decodeJSON(w, r, &body); err != nil {
		writeDomainError(w, err)
		return
	}
	if err := s.deps.HRAdmin.OffboardEmployee(r.Context(), actorFromRequest(r), body.Employee, body.ExitDate, body.DeletePostExit); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{jsonKeyStatus: "offboarded"})
}

func (s *Server) handleHRCorrectDay(w http.ResponseWriter, r *http.Request) {
	var day domain.BookingDay
	if err := s.decodeJSON(w, r, &day); err != nil {
		writeDomainError(w, err)
		return
	}
	if err := s.deps.HRAdmin.CorrectDay(r.Context(), actorFromRequest(r), day); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{jsonKeyStatus: "corrected"})
}

func (s *Server) handleHRBookingErrors(w http.ResponseWriter, r *http.Request) {
	from, to, page, err := parseDateRangeAndPage(r)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	rows, err := s.deps.HRAdmin.ListBookingErrors(r.Context(), actorFromRequest(r), from, to, page)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

func (s *Server) handleHRBulkBooking(w http.ResponseWriter, r *http.Request) {
	var spec domain.BulkBookingSpec
	if err := s.decodeJSON(w, r, &spec); err != nil {
		writeDomainError(w, err)
		return
	}
	res, err := s.deps.HRAdmin.ApplyBulkBooking(r.Context(), actorFromRequest(r), spec)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleHRAccountOverride(w http.ResponseWriter, r *http.Request) {
	var ov domain.ManualAccountOverride
	if err := s.decodeJSON(w, r, &ov); err != nil {
		writeDomainError(w, err)
		return
	}
	if err := s.deps.HRAdmin.ApplyManualAccountOverride(r.Context(), actorFromRequest(r), ov); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{jsonKeyStatus: "updated"})
}

func (s *Server) handleHRLeaveAdjustment(w http.ResponseWriter, r *http.Request) {
	var adj domain.VacationAdjustment
	if err := s.decodeJSON(w, r, &adj); err != nil {
		writeDomainError(w, err)
		return
	}
	bal, err := s.deps.HRAdmin.AddVacationAdjustment(r.Context(), actorFromRequest(r), adj)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, bal)
}

type hrApprovalChainBody struct {
	Employee domain.EmployeeKey    `json:"employee"`
	Module   domain.ApprovalModule `json:"module"`
	Rules    []domain.ApprovalRule `json:"rules"`
}

func (s *Server) handleHRApprovalChain(w http.ResponseWriter, r *http.Request) {
	var body hrApprovalChainBody
	if err := s.decodeJSON(w, r, &body); err != nil {
		writeDomainError(w, err)
		return
	}
	if err := s.deps.HRAdmin.UpdateApprovalChain(r.Context(), actorFromRequest(r), body.Employee, body.Module, body.Rules); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{jsonKeyStatus: "updated"})
}

func (s *Server) handleHRAZGAlerts(w http.ResponseWriter, r *http.Request) {
	from, to, page, err := parseDateRangeAndPage(r)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	alerts, err := s.deps.HRAdmin.ListAZGAlerts(r.Context(), actorFromRequest(r), from, to, page)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, alerts)
}

const isoDateLayout = "2006-01-02"

func parseDateRangeAndPage(r *http.Request) (time.Time, time.Time, store.PageRequest, error) {
	q := r.URL.Query()
	now := time.Now().UTC()
	from := now.AddDate(0, -1, 0)
	to := now
	if raw := q.Get("from"); raw != "" {
		parsed, err := time.Parse(isoDateLayout, raw)
		if err != nil {
			return time.Time{}, time.Time{}, store.PageRequest{}, domain.ValidationError{Field: "from", Reason: "expected YYYY-MM-DD"}
		}
		from = parsed
	}
	if raw := q.Get("to"); raw != "" {
		parsed, err := time.Parse(isoDateLayout, raw)
		if err != nil {
			return time.Time{}, time.Time{}, store.PageRequest{}, domain.ValidationError{Field: "to", Reason: "expected YYYY-MM-DD"}
		}
		to = parsed
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	return from, to, store.PageRequest{Limit: limit, Offset: offset}, nil
}
