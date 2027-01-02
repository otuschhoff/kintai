package web_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	adkrb "github.com/otuschhoff/adkit/kerberos"

	"github.com/otuschhoff/kintai/audit"
	"github.com/otuschhoff/kintai/auth"
	"github.com/otuschhoff/kintai/config"
	"github.com/otuschhoff/kintai/web"
)

func TestSettingsReadOnlyDefaultAndAdminToggle(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	var auditBuf bytes.Buffer
	sessions := auth.NewSessionStore(30*time.Minute, 8*time.Hour, 64, true, nil)
	srv, err := web.NewServer(web.Dependencies{
		Config: config.Config{
			Server:  config.ServerConfig{AllowInsecureHTTP: true}, // ReadOnly omitted -> defaults to true
			Storage: config.StorageConfig{Mode: config.StorageModeSQLite},
			Notify:  config.NotifyConfig{Mode: config.NotifyModeDisabled},
		},
		Auditor:  audit.New(&auditBuf),
		Sessions: sessions,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	if !srv.IsReadOnly() {
		t.Fatal("expected Server to start in read-only mode by default")
	}

	empSess, err := sessions.Create(auth.Identity{Principal: "alice", Role: auth.RoleEmployee})
	if err != nil {
		t.Fatalf("create employee session: %v", err)
	}
	adminSess, err := sessions.Create(auth.Identity{Principal: "root", Role: auth.RoleAdmin})
	if err != nil {
		t.Fatalf("create admin session: %v", err)
	}

	// Non-admin cannot toggle read-only mode (403 Forbidden).
	reqEmp := httptest.NewRequestWithContext(ctx, http.MethodPut, "http://127.0.0.1/api/v1/settings/read-only", strings.NewReader(`{"read_only":false}`))
	reqEmp.AddCookie(authCookie(sessions, empSess.ID))
	reqEmp.Header.Set(auth.HeaderCSRF, empSess.CSRFToken)
	recEmp := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recEmp, reqEmp)
	if recEmp.Code != http.StatusForbidden {
		t.Fatalf("employee PUT /api/v1/settings/read-only status = %d, want 403", recEmp.Code)
	}

	// Admin CAN disable read-only mode even while server is currently read-only!
	reqOff := httptest.NewRequestWithContext(ctx, http.MethodPut, "http://127.0.0.1/api/v1/settings/read-only", strings.NewReader(`{"read_only":false}`))
	reqOff.AddCookie(authCookie(sessions, adminSess.ID))
	reqOff.Header.Set(auth.HeaderCSRF, adminSess.CSRFToken)
	recOff := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recOff, reqOff)
	if recOff.Code != http.StatusOK || srv.IsReadOnly() {
		t.Fatalf("admin disable read-only: status=%d readOnly=%v body=%s", recOff.Code, srv.IsReadOnly(), recOff.Body.String())
	}

	// Verify GET /api/v1/settings reflects read_only=false.
	reqGet := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1/api/v1/settings", nil)
	reqGet.AddCookie(authCookie(sessions, empSess.ID))
	recGet := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recGet, reqGet)
	if recGet.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/settings status = %d, want 200", recGet.Code)
	}
	var payload map[string]any
	if err := json.Unmarshal(recGet.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	if payload["read_only"] != false {
		t.Fatalf("settings.read_only = %v, want false", payload["read_only"])
	}

	// Verify audit trail recorded role "admin" and action "settings.read_only".
	if !strings.Contains(auditBuf.String(), `"role":"admin"`) || !strings.Contains(auditBuf.String(), `"action":"settings.read_only"`) {
		t.Fatalf("audit log missing expected settings.read_only entry: %s", auditBuf.String())
	}
}

func TestAdminImpersonationAndUnboundDashboard(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	srv, sessions := newTestServer(t)
	srv.EnterReadOnly() // impersonation must work even in read-only mode

	adminSess, err := sessions.Create(auth.Identity{Principal: "root", Role: auth.RoleAdmin})
	if err != nil {
		t.Fatalf("create admin session: %v", err)
	}
	empSess, err := sessions.Create(auth.Identity{Principal: "alice", Role: auth.RoleEmployee, CompanyID: 1, EmployeeNo: 10})
	if err != nil {
		t.Fatalf("create emp session: %v", err)
	}

	// 1. Unbound admin gets 200 {"unbound": true} on /api/v1/dashboard (no company_id validation error).
	reqDash := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1/api/v1/dashboard", nil)
	reqDash.AddCookie(authCookie(sessions, adminSess.ID))
	recDash := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), `"unbound":true`) {
		t.Fatalf("unbound admin dashboard = (%d, %s), want 200 with unbound=true", recDash.Code, recDash.Body.String())
	}

	// 2. Non-admin cannot impersonate (403).
	reqEmpImp := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1/api/v1/admin/impersonate", strings.NewReader(`{"company_id":1,"employee_no":10}`))
	reqEmpImp.AddCookie(authCookie(sessions, empSess.ID))
	reqEmpImp.Header.Set(auth.HeaderCSRF, empSess.CSRFToken)
	recEmpImp := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recEmpImp, reqEmpImp)
	if recEmpImp.Code != http.StatusForbidden {
		t.Fatalf("employee impersonate status = %d, want 403", recEmpImp.Code)
	}

	// 3. Admin starts impersonating (1, 10) while read_only=true.
	reqStart := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1/api/v1/admin/impersonate", strings.NewReader(`{"company_id":1,"employee_no":10}`))
	reqStart.AddCookie(authCookie(sessions, adminSess.ID))
	reqStart.Header.Set(auth.HeaderCSRF, adminSess.CSRFToken)
	recStart := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recStart, reqStart)
	if recStart.Code != http.StatusOK || !strings.Contains(recStart.Body.String(), `"impersonating":true`) {
		t.Fatalf("start impersonation = (%d, %s), want 200 impersonating=true", recStart.Code, recStart.Body.String())
	}

	// 4. Dashboard now serves employee (1, 10)'s real data!
	reqImpDash := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1/api/v1/dashboard", nil)
	reqImpDash.AddCookie(authCookie(sessions, adminSess.ID))
	recImpDash := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recImpDash, reqImpDash)
	if recImpDash.Code != http.StatusOK || strings.Contains(recImpDash.Body.String(), `"unbound":true`) {
		t.Fatalf("impersonated dashboard = (%d, %s), want employee dashboard", recImpDash.Code, recImpDash.Body.String())
	}

	// 5. Stop impersonation restores admin session.
	reqStop := httptest.NewRequestWithContext(ctx, http.MethodDelete, "http://127.0.0.1/api/v1/admin/impersonate", nil)
	reqStop.AddCookie(authCookie(sessions, adminSess.ID))
	reqStop.Header.Set(auth.HeaderCSRF, adminSess.CSRFToken)
	recStop := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recStop, reqStop)
	if recStop.Code != http.StatusOK || !strings.Contains(recStop.Body.String(), `"role_name":"admin"`) || !strings.Contains(recStop.Body.String(), `"impersonating":false`) {
		t.Fatalf("stop impersonation = (%d, %s), want restored admin", recStop.Code, recStop.Body.String())
	}
}

type stubKeytabRotator struct {
	status adkrb.RotationStatus
	result adkrb.RotationResult
	err    error
}

func (s *stubKeytabRotator) StartPasswordRotation() error { return nil }

func (s *stubKeytabRotator) RotatePassword(_ context.Context) (adkrb.RotationResult, error) {
	if s.err != nil {
		return adkrb.RotationResult{}, s.err
	}
	s.status.CurrentKVNO = s.result.NewKVNO
	s.status.LastRotatedAt = s.result.RotatedAt
	return s.result, nil
}

func (s *stubKeytabRotator) RotatePasswordIfDue(ctx context.Context) (adkrb.RotationResult, error) {
	return s.RotatePassword(ctx)
}

func (s *stubKeytabRotator) RotationStatus() adkrb.RotationStatus { return s.status }
func (s *stubKeytabRotator) Close(_ context.Context) error        { return nil }

func TestSettingsKeytabRotate_RBACReadOnlyExemptionAndReload(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	var auditBuf bytes.Buffer
	var reloadCalls atomic.Int32
	sessions := auth.NewSessionStore(30*time.Minute, 8*time.Hour, 64, true, nil)
	rotator := &stubKeytabRotator{
		status: adkrb.RotationStatus{
			Enabled:     true,
			Background:  true,
			Principal:   "svc_kintai",
			Realm:       "CORP.EXAMPLE.COM",
			CurrentKVNO: 3,
			Interval:    30 * 24 * time.Hour,
		},
		result: adkrb.RotationResult{ //nolint:gosec // G101: test fixture kpasswd server address, not a secret
			Rotated:       true,
			Principal:     "svc_kintai",
			Realm:         "CORP.EXAMPLE.COM",
			PreviousKVNO:  3,
			NewKVNO:       4,
			RotatedAt:     time.Date(2027, time.January, 2, 12, 0, 0, 0, time.UTC),
			KPasswdServer: "dc01.corp.example.com:464",
		},
	}

	srv, err := web.NewServer(web.Dependencies{
		Config: config.Config{
			Server: config.ServerConfig{AllowInsecureHTTP: true}, // read_only defaults to true
			Auth: config.AuthConfig{
				KeytabRotation: config.KeytabRotationConfig{
					Enabled:   true,
					Principal: "svc_kintai",
					Interval:  30 * 24 * time.Hour,
				},
			},
		},
		Auditor:       audit.New(&auditBuf),
		Sessions:      sessions,
		KeytabRotator: rotator,
		ReloadKeytab: func() error {
			reloadCalls.Add(1)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	empSess, _ := sessions.Create(auth.Identity{Principal: "alice", Role: auth.RoleEmployee})
	adminSess, _ := sessions.Create(auth.Identity{Principal: "root", Role: auth.RoleAdmin})

	// 1. Unauthenticated -> 401.
	reqUnauth := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1/api/v1/settings/keytab-rotate", http.NoBody)
	recUnauth := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated keytab-rotate = %d, want 401", recUnauth.Code)
	}

	// 2. Non-admin -> 403.
	reqEmp := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1/api/v1/settings/keytab-rotate", http.NoBody)
	reqEmp.AddCookie(authCookie(sessions, empSess.ID))
	reqEmp.Header.Set(auth.HeaderCSRF, empSess.CSRFToken)
	recEmp := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recEmp, reqEmp)
	if recEmp.Code != http.StatusForbidden {
		t.Fatalf("employee keytab-rotate = %d, want 403", recEmp.Code)
	}

	// 3. Admin succeeds even while read_only=true, triggers ReloadKeytab(), and records audit event.
	reqAdmin := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1/api/v1/settings/keytab-rotate", http.NoBody)
	reqAdmin.AddCookie(authCookie(sessions, adminSess.ID))
	reqAdmin.Header.Set(auth.HeaderCSRF, adminSess.CSRFToken)
	recAdmin := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recAdmin, reqAdmin)
	if recAdmin.Code != http.StatusOK {
		t.Fatalf("admin keytab-rotate = %d (%s), want 200", recAdmin.Code, recAdmin.Body.String())
	}
	var resp struct {
		Rotated      bool   `json:"rotated"`
		PreviousKVNO uint32 `json:"previous_kvno"`
		NewKVNO      uint32 `json:"new_kvno"`
	}
	if err := json.Unmarshal(recAdmin.Body.Bytes(), &resp); err != nil || !resp.Rotated || resp.PreviousKVNO != 3 || resp.NewKVNO != 4 {
		t.Fatalf("unexpected rotation response: %+v (%v)", resp, err)
	}
	if reloadCalls.Load() != 1 {
		t.Fatalf("ReloadKeytab calls = %d, want 1", reloadCalls.Load())
	}
	if !strings.Contains(auditBuf.String(), `"action":"settings.keytab_rotate"`) || !strings.Contains(auditBuf.String(), `"outcome":"success"`) {
		t.Fatalf("audit log missing settings.keytab_rotate entry: %s", auditBuf.String())
	}
}
