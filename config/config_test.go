package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/otuschhoff/kintai/config"
)

const validSQLiteYAML = `
server:
  listen_addr: "127.0.0.1:8443"
  external_url: "https://kintai.corp.example.com"
  tls_cert_file: "/etc/kintai/server.crt"
  tls_key_file: "/etc/kintai/server.key"
storage:
  mode: "sqlite"
  sqlite:
    path: "/var/lib/kintai/kintai.db"
auth:
  oidc:
    enabled: true
    tenant_id: "00000000-0000-0000-0000-000000000001"
    client_id: "kintai-web"
    redirect_url: "https://kintai.corp.example.com/auth/oidc/callback"
    employee_groups: ["grp-employees"]
notify:
  mode: "queue_db"
`

func TestParseValidSQLiteConfig(t *testing.T) {
	t.Parallel()

	cfg, err := config.Parse([]byte(validSQLiteYAML))
	if err != nil {
		t.Fatalf("Parse valid config failed: %v", err)
	}
	if cfg.Storage.Mode != config.StorageModeSQLite {
		t.Fatalf("storage mode = %q, want sqlite", cfg.Storage.Mode)
	}
	if cfg.Timezone != config.DefaultTimezone {
		t.Fatalf("timezone = %q, want %q", cfg.Timezone, config.DefaultTimezone)
	}
	if cfg.Auth.MaxSessions != config.DefaultMaxSessions {
		t.Fatalf("max_sessions = %d, want %d", cfg.Auth.MaxSessions, config.DefaultMaxSessions)
	}
}

func TestParseRejectsInsecureAndInvalidConfigs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		yaml    string
		wantErr error
	}{
		{
			name: "missing_auth_provider",
			yaml: `
server:
  tls_cert_file: "/etc/kintai/server.crt"
  tls_key_file: "/etc/kintai/server.key"
storage:
  mode: "sqlite"
  sqlite:
    path: "/tmp/kintai.db"
`,
			wantErr: config.ErrInsecureConfig,
		},
		{
			name: "mssql_without_tls_encrypt",
			yaml: `
server:
  tls_cert_file: "/etc/kintai/server.crt"
  tls_key_file: "/etc/kintai/server.key"
storage:
  mode: "mssql"
  mssql:
    host: "db.example.internal"
    database: "TimeDB"
    encrypt: false
    use_sspi: true
auth:
  spnego:
    enabled: true
    domain: "corp.example.com"
    keytab_path: "/etc/kintai/http.keytab"
    service_principal: "HTTP/kintai.corp.example.com"
    admin_groups: ["CN=Admins,DC=corp,DC=example,DC=com"]
`,
			wantErr: config.ErrInsecureConfig,
		},
		{
			name: "mssql_trust_server_cert_in_prod",
			yaml: `
server:
  tls_cert_file: "/etc/kintai/server.crt"
  tls_key_file: "/etc/kintai/server.key"
storage:
  mode: "mssql"
  mssql:
    host: "db.example.internal"
    database: "TimeDB"
    encrypt: true
    trust_server_certificate: true
    use_sspi: true
auth:
  spnego:
    enabled: true
    domain: "corp.example.com"
    keytab_path: "/etc/kintai/http.keytab"
    service_principal: "HTTP/kintai.corp.example.com"
    admin_groups: ["CN=Admins,DC=corp,DC=example,DC=com"]
`,
			wantErr: config.ErrInsecureConfig,
		},
		{
			name: "notify_conflict_queue_db_with_relay",
			yaml: `
server:
  tls_cert_file: "/etc/kintai/server.crt"
  tls_key_file: "/etc/kintai/server.key"
storage:
  mode: "sqlite"
  sqlite:
    path: "/tmp/kintai.db"
auth:
  spnego:
    enabled: true
    domain: "corp.example.com"
    keytab_path: "/etc/kintai/http.keytab"
    service_principal: "HTTP/kintai.corp.example.com"
    employee_groups: ["CN=Users,DC=corp,DC=example,DC=com"]
notify:
  mode: "queue_db"
  relay: "mail.corp.example.com"
`,
			wantErr: config.ErrInvalidConfig,
		},
		{
			name:    "unknown_yaml_field_rejected",
			yaml:    validSQLiteYAML + "\nunknown_extra: true\n",
			wantErr: config.ErrInvalidConfig,
		},
		{
			name:    "multi_doc_yaml_rejected",
			yaml:    validSQLiteYAML + "\n---\nfoo: bar\n",
			wantErr: config.ErrInvalidConfig,
		},
		{
			name: "insecure_http_non_loopback_rejected",
			yaml: `
server:
  listen_addr: "0.0.0.0:8080"
  allow_insecure_http: true
storage:
  mode: "sqlite"
  sqlite:
    path: "/tmp/kintai.db"
auth:
  spnego:
    enabled: true
    domain: "corp.example.com"
    keytab_path: "/etc/kintai/http.keytab"
    service_principal: "HTTP/kintai.corp.example.com"
    employee_groups: ["CN=Users,DC=corp,DC=example,DC=com"]
`,
			wantErr: config.ErrInsecureConfig,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := config.Parse([]byte(tc.yaml))
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Parse(%s) err = %v, want %v", tc.name, err, tc.wantErr)
			}
		})
	}
}

func TestLoadFromFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "kintai.yaml")
	if err := os.WriteFile(path, []byte(validSQLiteYAML), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load(%q) failed: %v", path, err)
	}
	if cfg.Notify.Mode != config.NotifyModeQueueDB {
		t.Fatalf("notify mode = %q, want queue_db", cfg.Notify.Mode)
	}
}

func TestConfigKeytabRotationInheritanceAndValidation(t *testing.T) {
	t.Parallel()

	const validRotYAML = `
server:
  listen_addr: "127.0.0.1:8443"
  allow_insecure_http: true
storage:
  mode: "mssql"
  mssql:
    host: "sql.corp.example.com"
    port: 1433
    database: "TimeTracking"
    encrypt: true
    keytab_path: "/etc/kintai/kintai.keytab"
    principal: "svc_kintai"
    realm: "CORP.EXAMPLE.COM"
auth:
  spnego:
    enabled: true
    domain: "corp.example.com"
    keytab_path: "/etc/kintai/kintai.keytab"
    service_principal: "HTTP/kintai.corp.example.com"
    admin_groups: ["CN=Admins,DC=corp,DC=example,DC=com"]
  keytab_rotation:
    enabled: true
    interval: 720h
    retain_previous_kvnos: 1
`
	cfg, err := config.Parse([]byte(validRotYAML))
	if err != nil {
		t.Fatalf("Parse valid keytab_rotation: %v", err)
	}
	eff := cfg.EffectiveKeytabRotation()
	if !eff.Enabled || eff.Domain != "corp.example.com" || eff.KeytabPath != "/etc/kintai/kintai.keytab" ||
		eff.Principal != "svc_kintai" || len(eff.AdditionalSPNs) != 1 || eff.AdditionalSPNs[0] != "HTTP/kintai.corp.example.com" {
		t.Fatalf("unexpected inherited EffectiveKeytabRotation: %+v", eff)
	}

	const conflictingYAML = `
server:
  listen_addr: "127.0.0.1:8443"
  allow_insecure_http: true
storage:
  mode: "sqlite"
  sqlite:
    path: "/tmp/kintai.db"
auth:
  spnego:
    enabled: true
    domain: "corp.example.com"
    keytab_path: "/etc/kintai/kintai.keytab"
    service_principal: "HTTP/kintai.corp.example.com"
    admin_groups: ["CN=Admins,DC=corp,DC=example,DC=com"]
  keytab_rotation:
    enabled: true
    retain_previous_kvnos: 2
    drop_previous_kvnos: true
`
	if _, err := config.Parse([]byte(conflictingYAML)); !errors.Is(err, config.ErrInvalidConfig) {
		t.Fatalf("conflicting drop/retain err = %v, want ErrInvalidConfig", err)
	}

	const shortLenYAML = ` //nolint:gosec // G101: YAML field name password_length in unit test fixture, not a credential
server:
  listen_addr: "127.0.0.1:8443"
  allow_insecure_http: true
storage:
  mode: "sqlite"
  sqlite:
    path: "/tmp/kintai.db"
auth:
  spnego:
    enabled: true
    domain: "corp.example.com"
    keytab_path: "/etc/kintai/kintai.keytab"
    service_principal: "HTTP/kintai.corp.example.com"
    admin_groups: ["CN=Admins,DC=corp,DC=example,DC=com"]
  keytab_rotation:
    enabled: true
    password_length: 8
`
	if _, err := config.Parse([]byte(shortLenYAML)); !errors.Is(err, config.ErrInvalidConfig) {
		t.Fatalf("short password_length err = %v, want ErrInvalidConfig", err)
	}
}
