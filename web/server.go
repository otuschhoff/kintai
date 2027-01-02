// Package web implements kintai's HTTPS/HTTP REST API, bounded SSE broadcaster,
// security-header & panic-recovery middleware, read-only cutover drain hook,
// and embedded Svelte 5 SPA asset serving.
package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"

	"github.com/otuschhoff/kintai/approval"
	"github.com/otuschhoff/kintai/attendance"
	"github.com/otuschhoff/kintai/audit"
	"github.com/otuschhoff/kintai/auth"
	"github.com/otuschhoff/kintai/config"
	"github.com/otuschhoff/kintai/db"
	"github.com/otuschhoff/kintai/domain"
	"github.com/otuschhoff/kintai/hradmin"
	"github.com/otuschhoff/kintai/leave"
	"github.com/otuschhoff/kintai/reports"
	"github.com/otuschhoff/kintai/store"
)

const (
	cspHeaderValue        = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'"
	hstsValue             = "max-age=31536000; includeSubDomains"
	jsonKeyStatus         = "status"
	jsonKeyReadOnly       = "read_only"
	jsonKeyPrincipal      = "principal"
	jsonKeyKeytabRotation = "keytab_rotation"
)

// Dependencies bundles all services wired into [Server].
type Dependencies struct {
	Config        config.Config
	Logger        *slog.Logger
	Auditor       *audit.Logger
	DB            *db.Handle
	ArchiveDB     *db.Handle
	Store         *store.Store
	Sessions      *auth.SessionStore
	OIDC          *auth.OIDCHandler
	SPNEGO        *auth.SPNEGOHandler
	KeytabRotator auth.KeytabRotator
	ReloadKeytab  func() error
	Attendance    *attendance.Service
	Leave         *leave.Service
	Approval      *approval.Service
	HRAdmin       *hradmin.Service
	PDF           *reports.PDFRenderer
}

// Server serves kintai's REST API, SSE stream, and embedded SPA.
// It implements [migrate.DrainController] for zero-loss storage cutover.
type Server struct {
	deps     Dependencies
	sse      *SSEHub
	handler  http.Handler
	readOnly atomic.Bool
}

// NewServer constructs a fully wired [Server].
func NewServer(deps Dependencies) (*Server, error) {
	if deps.Sessions == nil {
		return nil, errors.New("web: session store is required")
	}
	if deps.Logger == nil {
		deps.Logger = slog.New(slog.DiscardHandler)
	}
	if deps.Config.Server.MaxBodyBytes <= 0 {
		deps.Config.Server.MaxBodyBytes = config.DefaultMaxBodyBytes
	}
	s := &Server{
		deps: deps,
		sse:  NewSSEHub(),
	}
	s.readOnly.Store(deps.Config.Server.EffectiveReadOnly())
	mux := http.NewServeMux()
	s.registerRoutes(mux)
	s.handler = s.withMiddleware(mux)
	return s, nil
}

// Handler returns the root [http.Handler] with security headers, panic recovery, and drain gating.
func (s *Server) Handler() http.Handler {
	return s.handler
}

// SSE returns the server's bounded [SSEHub].
func (s *Server) SSE() *SSEHub {
	return s.sse
}

// EnterReadOnly activates read-only drain mode, rejecting mutating API requests with HTTP 503.
func (s *Server) EnterReadOnly() {
	s.readOnly.Store(true)
}

// ExitReadOnly restores normal read-write API operation.
func (s *Server) ExitReadOnly() {
	s.readOnly.Store(false)
}

// IsReadOnly reports whether the server is currently in read-only drain mode.
func (s *Server) IsReadOnly() bool {
	return s.readOnly.Load()
}

// Close releases server-owned resources such as active SSE streams.
func (s *Server) Close() {
	s.sse.Close()
}

func (s *Server) registerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /api/v1/auth/providers", s.handleAuthProviders)
	if s.deps.SPNEGO != nil {
		mux.HandleFunc("GET /auth/spnego", s.deps.SPNEGO.HandleNegotiate)
	}
	if s.deps.OIDC != nil {
		mux.HandleFunc("GET /auth/oidc/login", s.deps.OIDC.HandleLogin)
		mux.HandleFunc("GET /auth/oidc/callback", s.deps.OIDC.HandleCallback)
	}
	mux.Handle("GET /api/v1/me", s.guard(auth.RoleEmployee, http.HandlerFunc(s.handleMe)))
	mux.Handle("GET /api/v1/settings", s.guard(auth.RoleEmployee, http.HandlerFunc(s.handleGetSettings)))
	mux.Handle("PUT /api/v1/settings/read-only", s.guard(auth.RoleAdmin, http.HandlerFunc(s.handleSetReadOnly)))
	mux.Handle("POST /api/v1/settings/keytab-rotate", s.guard(auth.RoleAdmin, http.HandlerFunc(s.handleRotateKeytab)))
	mux.Handle("POST /api/v1/admin/impersonate", s.guard(auth.RoleAdmin, http.HandlerFunc(s.handleStartImpersonation)))
	mux.Handle("DELETE /api/v1/admin/impersonate", s.guard(auth.RoleEmployee, http.HandlerFunc(s.handleStopImpersonation)))
	mux.Handle("POST /auth/logout", s.guard(auth.RoleEmployee, http.HandlerFunc(s.handleLogout)))
	mux.Handle("GET /api/v1/events", s.guard(auth.RoleEmployee, http.HandlerFunc(s.handleSSE)))

	s.registerAttendanceRoutes(mux)
	s.registerRequestRoutes(mux)
	s.registerLeaveRoutes(mux)
	s.registerHRAdminRoutes(mux)
	s.registerReportRoutes(mux)
	s.registerMigrateRoutes(mux)

	mux.Handle("/", spaHandler())
}

func (s *Server) guard(minRole auth.Role, next http.Handler) http.Handler {
	return auth.Guard(s.deps.Sessions, minRole, s.deps.Config.Auth.SPNEGO.Enabled, next)
}

func (s *Server) withMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.deps.Logger.ErrorContext(
					r.Context(),
					"http handler panic recovered",
					"method", r.Method,
					"path", r.URL.Path,
					"panic", rec,
					"stack", string(debug.Stack()),
				)
				writeJSONError(w, http.StatusInternalServerError, "internal server error")
			}
		}()

		w.Header().Set("Content-Security-Policy", cspHeaderValue)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if !s.deps.Config.Server.AllowInsecureHTTP {
			w.Header().Set("Strict-Transport-Security", hstsValue)
		}

		if s.readOnly.Load() && isMutating(r.Method) && !isReadOnlySafePost(r.URL.Path) {
			writeDomainError(w, domain.ErrReadOnlyMode)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isReadOnlySafePost(p string) bool {
	return p == "/auth/logout" ||
		p == "/api/v1/reports/pdf" ||
		p == "/api/v1/export" ||
		p == "/api/v1/settings/read-only" ||
		p == "/api/v1/settings/keytab-rotate" ||
		p == "/api/v1/admin/impersonate"
}

type readOnlySettingRequest struct {
	ReadOnly bool `json:"read_only"`
}

func (s *Server) settingsPayload() map[string]any {
	return map[string]any{
		jsonKeyReadOnly:       s.readOnly.Load(),
		"storage_mode":        string(s.deps.Config.Storage.Mode),
		"notify_mode":         string(s.deps.Config.Notify.Mode),
		"seki_bridge_enabled": s.deps.Config.SekiBridge.Enabled,
		jsonKeyKeytabRotation: s.keytabRotationSummary(),
	}
}

func (s *Server) keytabRotationSummary() map[string]any {
	kr := s.deps.Config.EffectiveKeytabRotation()
	out := map[string]any{
		"enabled":         kr.Enabled && s.deps.KeytabRotator != nil,
		jsonKeyPrincipal:  kr.Principal,
		"additional_spns": kr.AdditionalSPNs,
	}
	if kr.Interval > 0 {
		out["interval"] = kr.Interval.String()
	}
	if s.deps.KeytabRotator == nil {
		return out
	}
	st := s.deps.KeytabRotator.RotationStatus()
	out["enabled"] = st.Enabled
	out["background"] = st.Background
	if st.Principal != "" {
		out[jsonKeyPrincipal] = st.Principal
	}
	if st.Realm != "" {
		out["realm"] = st.Realm
	}
	out["current_kvno"] = st.CurrentKVNO
	if st.Interval > 0 {
		out["interval"] = st.Interval.String()
	}
	if !st.KeyTimestamp.IsZero() {
		out["key_timestamp"] = st.KeyTimestamp.UTC().Format(time.RFC3339)
		if st.Interval > 0 {
			out["next_rotation_at"] = st.KeyTimestamp.Add(st.Interval).UTC().Format(time.RFC3339)
		}
	}
	if !st.LastRotatedAt.IsZero() {
		out["last_rotated_at"] = st.LastRotatedAt.UTC().Format(time.RFC3339)
	}
	if !st.LastAttemptAt.IsZero() {
		out["last_attempt_at"] = st.LastAttemptAt.UTC().Format(time.RFC3339)
	}
	if st.LastError != nil {
		out["last_error"] = st.LastError.Error()
	}
	return out
}

func (s *Server) handleRotateKeytab(w http.ResponseWriter, r *http.Request) {
	if s.deps.KeytabRotator == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "keytab password rotation is not enabled")
		return
	}
	actor := actorFromRequest(r)
	res, err := s.deps.KeytabRotator.RotatePassword(r.Context())
	if err != nil {
		if s.deps.Auditor != nil {
			s.deps.Auditor.Record(r.Context(), audit.Event{
				Actor:   actor.Principal,
				Role:    actor.Role.String(),
				Action:  "settings.keytab_rotate",
				Target:  "keytab",
				Outcome: audit.OutcomeError,
				Detail:  err.Error(),
			})
		}
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	reloadWarning := ""
	if s.deps.ReloadKeytab != nil {
		if rErr := s.deps.ReloadKeytab(); rErr != nil {
			reloadWarning = rErr.Error()
			s.deps.Logger.WarnContext(r.Context(), "post-rotation SPNEGO acceptor reload failed", "error", reloadWarning)
		}
	}
	if s.deps.Auditor != nil {
		s.deps.Auditor.Record(r.Context(), audit.Event{
			Actor:   actor.Principal,
			Role:    actor.Role.String(),
			Action:  "settings.keytab_rotate",
			Target:  "keytab",
			Outcome: audit.OutcomeSuccess,
			Detail:  fmt.Sprintf("rotated principal %s@%s kvno %d -> %d via %s", res.Principal, res.Realm, res.PreviousKVNO, res.NewKVNO, res.KPasswdServer),
		})
	}
	summary := s.keytabRotationSummary()
	s.sse.Broadcast(SSEEvent{Type: "settings_changed", Payload: map[string]any{jsonKeyKeytabRotation: summary}})
	writeJSON(w, http.StatusOK, map[string]any{
		"rotated":             res.Rotated,
		jsonKeyPrincipal:      res.Principal,
		"realm":               res.Realm,
		"previous_kvno":       res.PreviousKVNO,
		"new_kvno":            res.NewKVNO,
		"rotated_at":          res.RotatedAt.UTC().Format(time.RFC3339),
		"kpasswd_server":      res.KPasswdServer,
		"reload_warning":      reloadWarning,
		jsonKeyKeytabRotation: summary,
	})
}

func (s *Server) handleAuthProviders(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{
		"spnego": s.deps.SPNEGO != nil,
		"oidc":   s.deps.OIDC != nil,
	})
}

func (s *Server) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.settingsPayload())
}

func (s *Server) handleSetReadOnly(w http.ResponseWriter, r *http.Request) {
	var req readOnlySettingRequest
	if err := s.decodeJSON(w, r, &req); err != nil {
		writeDomainError(w, err)
		return
	}
	s.readOnly.Store(req.ReadOnly)
	if s.deps.Auditor != nil {
		actor := actorFromRequest(r)
		detail := "read-only mode disabled"
		if req.ReadOnly {
			detail = "read-only mode enabled"
		}
		s.deps.Auditor.Record(r.Context(), audit.Event{
			Actor:   actor.Principal,
			Role:    actor.Role.String(),
			Action:  "settings.read_only",
			Target:  jsonKeyReadOnly,
			Outcome: audit.OutcomeSuccess,
			Detail:  detail,
		})
	}
	s.sse.Broadcast(SSEEvent{Type: "settings_changed", Payload: map[string]any{jsonKeyReadOnly: req.ReadOnly}})
	writeJSON(w, http.StatusOK, s.settingsPayload())
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if s.deps.DB != nil {
		st := db.Ping(r.Context(), s.deps.DB)
		if !st.Healthy {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				jsonKeyStatus: "unhealthy",
				"db":          st,
			})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		jsonKeyStatus:   "ok",
		jsonKeyReadOnly: s.readOnly.Load(),
	})
}

func (s *Server) mePayload(sess auth.Session) map[string]any {
	realID := sess.RealIdentity()
	return map[string]any{
		"identity":           sess.Identity,
		"csrf_token":         sess.CSRFToken,
		"role_name":          sess.Identity.Role.String(),
		"is_admin":           realID.Role == auth.RoleAdmin,
		"impersonating":      sess.IsImpersonating(),
		"original_principal": realID.Principal,
		jsonKeyReadOnly:      s.readOnly.Load(),
	}
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	sess, err := s.deps.Sessions.FromRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, auth.ErrUnauthenticated.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.mePayload(sess))
}

type impersonateRequest struct {
	CompanyID  int `json:"company_id"`
	EmployeeNo int `json:"employee_no"`
}

func (s *Server) handleStartImpersonation(w http.ResponseWriter, r *http.Request) {
	if s.deps.Store == nil {
		writeJSONError(w, http.StatusInternalServerError, "employee store unavailable")
		return
	}
	sess, err := s.deps.Sessions.FromRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, auth.ErrUnauthenticated.Error())
		return
	}
	var req impersonateRequest
	if decErr := s.decodeJSON(w, r, &req); decErr != nil {
		writeDomainError(w, decErr)
		return
	}
	key := domain.EmployeeKey{CompanyID: req.CompanyID, EmployeeNo: req.EmployeeNo}
	if valErr := key.Validate(); valErr != nil {
		writeDomainError(w, valErr)
		return
	}
	emp, err := s.deps.Store.GetCurrentEmployee(r.Context(), nil, key, time.Now().UTC())
	if err != nil {
		writeDomainError(w, err)
		return
	}
	displayName := strings.TrimSpace(emp.FirstName + " " + emp.LastName)
	principal := emp.Email
	if principal == "" {
		principal = fmt.Sprintf("%d:%d", emp.Key.CompanyID, emp.Key.EmployeeNo)
	}
	target := auth.Identity{
		Principal:   principal,
		DisplayName: displayName,
		Email:       emp.Email,
		Role:        auth.RoleEmployee,
		CompanyID:   emp.Key.CompanyID,
		EmployeeNo:  emp.Key.EmployeeNo,
		Provider:    "impersonation",
	}
	if emp.Email != "" {
		if wu, wuErr := s.deps.Store.GetWebUserByUsername(r.Context(), nil, emp.Email); wuErr == nil {
			target.WebUserID = wu.ID
		}
	}
	realAdmin := sess.RealIdentity()
	updated, err := s.deps.Sessions.StartImpersonation(sess.ID, target)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, auth.ErrForbidden.Error())
		return
	}
	if s.deps.Auditor != nil {
		s.deps.Auditor.Record(r.Context(), audit.Event{
			Actor:   realAdmin.Principal,
			Role:    realAdmin.Role.String(),
			Action:  "admin.impersonate.start",
			Target:  fmt.Sprintf("%d:%d", key.CompanyID, key.EmployeeNo),
			Outcome: audit.OutcomeSuccess,
			Detail:  "impersonating " + displayName,
		})
	}
	writeJSON(w, http.StatusOK, s.mePayload(updated))
}

func (s *Server) handleStopImpersonation(w http.ResponseWriter, r *http.Request) {
	sess, err := s.deps.Sessions.FromRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, auth.ErrUnauthenticated.Error())
		return
	}
	if !sess.IsImpersonating() || sess.RealIdentity().Role != auth.RoleAdmin {
		writeJSONError(w, http.StatusForbidden, auth.ErrForbidden.Error())
		return
	}
	prevTarget := sess.Identity.Principal
	restored, err := s.deps.Sessions.StopImpersonation(sess.ID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to restore admin session")
		return
	}
	if s.deps.Auditor != nil {
		s.deps.Auditor.Record(r.Context(), audit.Event{
			Actor:   restored.Identity.Principal,
			Role:    restored.Identity.Role.String(),
			Action:  "admin.impersonate.stop",
			Target:  prevTarget,
			Outcome: audit.OutcomeSuccess,
			Detail:  "impersonation ended",
		})
	}
	writeJSON(w, http.StatusOK, s.mePayload(restored))
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if sess, err := s.deps.Sessions.FromRequest(r); err == nil {
		s.deps.Sessions.Delete(sess.ID)
	}
	s.deps.Sessions.ClearCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, s.deps.Config.Server.MaxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: invalid json body: %w", domain.ErrValidation, err)
	}
	var trailing struct{}
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: unexpected trailing data after json body", domain.ErrValidation)
	}
	return nil
}

func actorFromRequest(r *http.Request) auth.Identity {
	id, _ := auth.FromContext(r.Context())
	return id
}

func isMutating(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"failed to encode response"}`))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeDomainError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		writeJSONError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, domain.ErrConflict):
		writeJSONError(w, http.StatusConflict, err.Error())
	case errors.Is(err, domain.ErrForbidden), errors.Is(err, auth.ErrForbidden):
		writeJSONError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, domain.ErrUnauthorized), errors.Is(err, auth.ErrUnauthenticated):
		writeJSONError(w, http.StatusUnauthorized, err.Error())
	case errors.Is(err, domain.ErrReadOnlyMode):
		writeJSONError(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, domain.ErrValidation),
		errors.Is(err, domain.ErrInvalidUnit),
		errors.Is(err, domain.ErrInvalidStateTransition),
		errors.Is(err, reports.ErrUnknownReport),
		errors.Is(err, reports.ErrUnsupportedExportFormat):
		writeJSONError(w, http.StatusBadRequest, err.Error())
	default:
		writeJSONError(w, http.StatusInternalServerError, "internal server error")
	}
}
