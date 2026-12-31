package web_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
