// Package auth implements zero-local-password enterprise authentication (Microsoft Entra ID
// OIDC with PKCE and Kerberos HTTP Negotiate/SPNEGO via adkit), bounded LRU server-side
// sessions, CSRF protection, and four-tier RBAC middleware.
package auth

import (
	"context"
	"net/http"
	"net/url"
	"strings"
)

// Error is a constant sentinel error type compatible with gochecknoglobals.
type Error string

// Error implements the error interface.
func (e Error) Error() string {
	return string(e)
}

const (
	// ErrUnauthenticated indicates no valid session or Negotiate/OIDC credential was presented.
	ErrUnauthenticated Error = "authentication required"
	// ErrForbidden indicates the authenticated identity lacks the required RBAC role.
	ErrForbidden Error = "insufficient permissions"
	// ErrInvalidToken indicates a malformed, expired, or cryptographically invalid token.
	ErrInvalidToken Error = "invalid authentication token"
	// ErrNTLMRejected indicates an NTLM Negotiate token was rejected fail-closed.
	ErrNTLMRejected Error = "ntlm authentication is not permitted"
	// ErrCSRFViolation indicates a missing or mismatched CSRF token on a mutating request.
	ErrCSRFViolation Error = "csrf token missing or invalid"
	// ErrSessionNotFound indicates the session ID does not exist or has expired.
	ErrSessionNotFound Error = "session not found or expired"

	// HeaderCSRF is the custom header required on all state-changing HTTP requests.
	HeaderCSRF = "X-Kintai-CSRF"

	providerOIDC   = "oidc"
	providerSPNEGO = "spnego"
)

// Role encodes kintai's four-tier RBAC hierarchy (RoleAdmin > RoleHR > RoleManager > RoleEmployee).
type Role uint8

const (
	// RoleNone grants no access.
	RoleNone Role = iota
	// RoleEmployee grants employee self-service access (own timesheet, clock-in, requests, reports).
	RoleEmployee
	// RoleManager grants RoleEmployee plus scoped approval and team visibility for direct/substitute reports.
	RoleManager
	// RoleHR grants full HR administration across all employees, leave, bookings, and HR reports.
	RoleHR
	// RoleAdmin grants RoleHR plus system configuration, migration/cutover, and full audit access.
	RoleAdmin
)

// String returns the canonical lowercase name of r.
func (r Role) String() string {
	switch r {
	case RoleNone:
		return "none"
	case RoleEmployee:
		return "employee"
	case RoleManager:
		return "manager"
	case RoleHR:
		return "hr"
	case RoleAdmin:
		return "admin"
	default:
		return "unknown"
	}
}

// AtLeast reports whether r meets or exceeds required.
func (r Role) AtLeast(required Role) bool {
	return r != RoleNone && r >= required
}

// Identity describes an authenticated kintai user bound to an enterprise principal and employee record.
type Identity struct {
	Principal      string `json:"principal"`
	DisplayName    string `json:"display_name"`
	Email          string `json:"email"`
	Role           Role   `json:"role"`
	CompanyID      int    `json:"company_id,omitempty"`
	EmployeeNo     int    `json:"employee_no,omitempty"`
	WebUserID      int    `json:"web_user_id,omitempty"`
	Provider       string `json:"provider"`
	ImpersonatedBy string `json:"impersonated_by,omitempty"`
}

// ActorLabel returns a stable, non-empty audit identifier for id.
func (id Identity) ActorLabel() string {
	if s := strings.TrimSpace(id.Principal); s != "" {
		return s
	}
	if s := strings.TrimSpace(id.Email); s != "" {
		return s
	}
	if s := strings.TrimSpace(id.DisplayName); s != "" {
		return s
	}
	return "unknown"
}

type contextKey uint8

const identityContextKey contextKey = 1

// WithIdentity attaches id to ctx.
func WithIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, identityContextKey, id)
}

// FromContext extracts the authenticated [Identity] from ctx, if present.
func FromContext(ctx context.Context) (Identity, bool) {
	if ctx == nil {
		return Identity{}, false
	}
	id, ok := ctx.Value(identityContextKey).(Identity)
	return id, ok && id.Role != RoleNone
}

// RoleMapper maps AD group DNs or Entra ID group/role claims to the highest matching [Role].
type RoleMapper struct {
	adminSet    map[string]struct{}
	hrSet       map[string]struct{}
	managerSet  map[string]struct{}
	employeeSet map[string]struct{}
}

// NewRoleMapper constructs a case-insensitive [RoleMapper] for the four RBAC tiers.
func NewRoleMapper(employee, manager, hr, admin []string) RoleMapper {
	return RoleMapper{
		employeeSet: toLowerSet(employee),
		managerSet:  toLowerSet(manager),
		hrSet:       toLowerSet(hr),
		adminSet:    toLowerSet(admin),
	}
}

// Resolve returns the highest [Role] granted by claims (Admin > HR > Manager > Employee > None).
func (m RoleMapper) Resolve(claims []string) Role {
	best := RoleNone
	for _, raw := range claims {
		key := strings.ToLower(strings.TrimSpace(raw))
		if key == "" {
			continue
		}
		if _, ok := m.adminSet[key]; ok {
			return RoleAdmin
		}
		if _, ok := m.hrSet[key]; ok && best < RoleHR {
			best = RoleHR
			continue
		}
		if _, ok := m.managerSet[key]; ok && best < RoleManager {
			best = RoleManager
			continue
		}
		if _, ok := m.employeeSet[key]; ok && best < RoleEmployee {
			best = RoleEmployee
		}
	}
	return best
}

func toLowerSet(items []string) map[string]struct{} {
	set := make(map[string]struct{}, len(items))
	for _, item := range items {
		if trimmed := strings.ToLower(strings.TrimSpace(item)); trimmed != "" {
			set[trimmed] = struct{}{}
		}
	}
	return set
}

// Guard wraps next with session authentication, RBAC role enforcement, CSRF validation
// on mutating HTTP methods, and Cache-Control: no-store headers.
func Guard(sessions *SessionStore, minRole Role, spnegoEnabled bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setNoStoreHeaders(w)
		if sessions == nil || next == nil {
			http.Error(w, "auth middleware misconfigured", http.StatusInternalServerError)
			return
		}
		sess, err := sessions.FromRequest(r)
		if err != nil {
			if spnegoEnabled {
				w.Header().Set("WWW-Authenticate", "Negotiate")
			}
			http.Error(w, ErrUnauthenticated.Error(), http.StatusUnauthorized)
			return
		}
		if isMutatingMethod(r.Method) && !checkMutationCSRF(sessions, sess, r) {
			http.Error(w, ErrCSRFViolation.Error(), http.StatusForbidden)
			return
		}
		if !sess.Identity.Role.AtLeast(minRole) {
			http.Error(w, ErrForbidden.Error(), http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r.WithContext(WithIdentity(r.Context(), sess.Identity)))
	})
}

func checkMutationCSRF(sessions *SessionStore, sess Session, r *http.Request) bool {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		return false
	}
	if !isOriginAllowed(r) {
		return false
	}
	return sessions.ValidateCSRF(sess, r.Header.Get(HeaderCSRF))
}

func isOriginAllowed(r *http.Request) bool {
	rawOrigin := strings.TrimSpace(r.Header.Get("Origin"))
	if rawOrigin == "" {
		return true
	}
	u, err := url.Parse(rawOrigin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, strings.TrimSpace(r.Host))
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func setNoStoreHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
}
