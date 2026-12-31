package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIVersionAndVerifyConfig(t *testing.T) {
	t.Parallel()

	var out, errBuf bytes.Buffer
	if code := run([]string{"version"}, &out, &errBuf); code != exitCodeOK {
		t.Fatalf("version exit = %d, stderr = %s", code, errBuf.String())
	}
	if !strings.HasPrefix(out.String(), "kintai ") {
		t.Fatalf("unexpected version output: %q", out.String())
	}

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "kintai.yaml")
	validCfg := `
server:
  tls_cert_file: "/etc/kintai/server.crt"
  tls_key_file: "/etc/kintai/server.key"
storage:
  mode: "sqlite"
  sqlite:
    path: "/var/lib/kintai/kintai.db"
auth:
  spnego:
    enabled: true
    domain: "corp.example.com"
    keytab_path: "/etc/kintai/http.keytab"
    service_principal: "HTTP/kintai.corp.example.com"
    employee_groups: ["CN=Users,DC=corp,DC=example,DC=com"]
`
	if err := os.WriteFile(cfgPath, []byte(validCfg), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"verify-config", "--config", cfgPath}, &out, &errBuf); code != exitCodeOK {
		t.Fatalf("verify-config exit = %d, stderr = %s", code, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "configuration valid") {
		t.Fatalf("expected structured valid log, got %q", errBuf.String())
	}

	// Verify verify-db against a real temp SQLite database.
	dbCfgPath := filepath.Join(dir, "kintai-db.yaml")
	sqlitePath := filepath.Join(dir, "test.db")
	dbCfg := strings.ReplaceAll(validCfg, "/var/lib/kintai/kintai.db", filepath.ToSlash(sqlitePath))
	if err := os.WriteFile(dbCfgPath, []byte(dbCfg), 0o600); err != nil {
		t.Fatalf("write db config: %v", err)
	}
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"verify-db", "--config", dbCfgPath}, &out, &errBuf); code != exitCodeOK {
		t.Fatalf("verify-db exit = %d, stderr = %s", code, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "database verified") {
		t.Fatalf("expected database verified log, got %q", errBuf.String())
	}
}

func TestCLIHealthcheck(t *testing.T) {
	t.Parallel()

	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okSrv.Close()

	var out, errBuf bytes.Buffer
	if code := run([]string{"healthcheck", "--url", okSrv.URL}, &out, &errBuf); code != exitCodeOK {
		t.Fatalf("healthcheck 200 exit = %d, stderr = %s", code, errBuf.String())
	}

	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failSrv.Close()

	out.Reset()
	errBuf.Reset()
	if code := run([]string{"healthcheck", "--url", failSrv.URL}, &out, &errBuf); code != exitCodeError {
		t.Fatalf("healthcheck 503 exit = %d, want %d", code, exitCodeError)
	}
}

func TestCLIMigrateSubcommandsRegistered(t *testing.T) {
	t.Parallel()

	var out, errBuf bytes.Buffer
	if code := run([]string{"migrate", "--help"}, &out, &errBuf); code != exitCodeOK {
		t.Fatalf("migrate --help exit = %d, stderr = %s", code, errBuf.String())
	}
	help := out.String()
	for _, sub := range []string{"init", "sync", "verify", "cutover", "backup"} {
		if !strings.Contains(help, sub) {
			t.Fatalf("migrate --help missing subcommand %q:\n%s", sub, help)
		}
	}
}
