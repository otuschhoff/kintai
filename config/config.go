// Package config loads and validates kintai's YAML configuration for dual-backend storage,
// Entra ID OIDC / Kerberos SPNEGO authentication, zero-trust notifications, seki bridging,
// and TLS HTTP serving.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Error is a constant sentinel error type compatible with gochecknoglobals.
type Error string

// Error implements the error interface.
func (e Error) Error() string {
	return string(e)
}

const (
	// ErrInvalidConfig indicates the loaded configuration failed structural validation.
	ErrInvalidConfig Error = "invalid configuration"
	// ErrInsecureConfig indicates a security invariant (such as TLS or auth) was violated.
	ErrInsecureConfig Error = "insecure configuration"
)

// StorageMode selects the active database backend and online migration behavior.
type StorageMode string

const (
	// StorageModeMSSQL serves all traffic directly from SQL Server via Kerberos/GSSAPI + TLS.
	StorageModeMSSQL StorageMode = "mssql"
	// StorageModeMSSQLSync serves traffic from SQL Server while running online sync to local SQLite.
	StorageModeMSSQLSync StorageMode = "mssql+sync"
	// StorageModeSQLite serves all traffic purely from local pure-Go SQLite.
	StorageModeSQLite StorageMode = "sqlite"
)

// NotifyMode selects workflow email notification ownership (mutually exclusive with seki's digest_mailer).
type NotifyMode string

const (
	// NotifyModeQueueDB writes workflow digests into dbo.SAMMELEMAIL* for seki's digest_mailer.
	NotifyModeQueueDB NotifyMode = "queue_db"
	// NotifyModeZTMail sends authenticated notifications directly via github.com/otuschhoff/ztmail.
	NotifyModeZTMail NotifyMode = "ztmail"
	// NotifyModeDisabled disables outbound workflow email notifications.
	NotifyModeDisabled NotifyMode = "disabled"
)

// Default operational limits and timeouts (named constants — zero magic numbers).
const (
	DefaultListenAddr        = "127.0.0.1:8443"
	DefaultReadTimeout       = 15 * time.Second
	DefaultWriteTimeout      = 30 * time.Second
	DefaultIdleTimeout       = 120 * time.Second
	DefaultShutdownTimeout   = 20 * time.Second
	DefaultMaxBodyBytes      = 1 << 20 // 1 MiB
	DefaultMSSQLPort         = 1433
	DefaultMaxOpenConns      = 20
	DefaultMaxIdleConns      = 5
	DefaultConnMaxLifetime   = 30 * time.Minute
	DefaultConnMaxIdleTime   = 5 * time.Minute
	DefaultSQLiteReadConns   = 4
	DefaultSQLiteBusyTime    = 5 * time.Second
	DefaultSessionIdleTTL    = 30 * time.Minute
	DefaultSessionAbsTTL     = 8 * time.Hour
	DefaultMaxSessions       = 2048
	DefaultSekiBridgeTimeout = 10 * time.Second
	DefaultSMTPPort          = 25
	DefaultLogLevel          = "info"
	DefaultLogFormat         = "json"
	DefaultTimezone          = "Europe/Berlin"

	minTCPPort            = 1
	maxTCPPort            = 65535
	maxConfigFileBytes    = 1 << 20 // 1 MiB YAML config size cap
	minRotatedPasswordLen = 12
	maxRotatedPasswordLen = 128
	schemeHTTP            = "http"
	schemeHTTPS           = "https"
	schemeUnix            = "unix"
	schemeNPipe           = "npipe"
	ztAuthGSSAPI          = "gssapi"
	ztAuthMTLS            = "mtls"
	ztAuthMTLSExt         = "mtls-external"
	tlsModeRequired       = "required"
	tlsModeImplicit       = "implicit"
)

// Config is the root kintai configuration structure.
type Config struct {
	Timezone   string           `yaml:"timezone"`
	Server     ServerConfig     `yaml:"server"`
	Storage    StorageConfig    `yaml:"storage"`
	Auth       AuthConfig       `yaml:"auth"`
	Notify     NotifyConfig     `yaml:"notify"`
	SekiBridge SekiBridgeConfig `yaml:"seki_bridge"`
	Logging    LoggingConfig    `yaml:"logging"`
}

// ServerConfig controls HTTP/HTTPS listener binding, TLS, timeouts, and request limits.
type ServerConfig struct {
	ListenAddr        string        `yaml:"listen_addr"`
	ExternalURL       string        `yaml:"external_url"`
	TLSCertFile       string        `yaml:"tls_cert_file"`
	TLSKeyFile        string        `yaml:"tls_key_file"`
	AllowInsecureHTTP bool          `yaml:"allow_insecure_http"`
	ReadTimeout       time.Duration `yaml:"read_timeout"`
	WriteTimeout      time.Duration `yaml:"write_timeout"`
	IdleTimeout       time.Duration `yaml:"idle_timeout"`
	ShutdownTimeout   time.Duration `yaml:"shutdown_timeout"`
	MaxBodyBytes      int64         `yaml:"max_body_bytes"`
	ReadOnly          *bool         `yaml:"read_only"`
	DevMode           bool          `yaml:"dev_mode"`
}

// EffectiveReadOnly reports whether read-only mode is active (defaults to true when omitted).
func (s ServerConfig) EffectiveReadOnly() bool {
	if s.ReadOnly == nil {
		return true
	}
	return *s.ReadOnly
}

// StorageConfig selects the storage mode and configures MSSQL and/or pure-Go SQLite.
type StorageConfig struct {
	Mode   StorageMode  `yaml:"mode"`
	MSSQL  MSSQLConfig  `yaml:"mssql"`
	SQLite SQLiteConfig `yaml:"sqlite"`
}

// MSSQLConfig configures Kerberos/GSSAPI + mandatory TLS SQL Server connectivity.
// SQL passwords are intentionally omitted by design.
type MSSQLConfig struct {
	Host                   string        `yaml:"host"`
	Port                   int           `yaml:"port"`
	Database               string        `yaml:"database"`
	Encrypt                bool          `yaml:"encrypt"`
	TrustServerCertificate bool          `yaml:"trust_server_certificate"`
	UseSSPI                bool          `yaml:"use_sspi"`
	UseCCache              bool          `yaml:"use_ccache"`
	KeytabPath             string        `yaml:"keytab_path"`
	Principal              string        `yaml:"principal"`
	Realm                  string        `yaml:"realm"`
	Krb5ConfPath           string        `yaml:"krb5_conf_path"`
	MaxOpenConns           int           `yaml:"max_open_conns"`
	MaxIdleConns           int           `yaml:"max_idle_conns"`
	ConnMaxLifetime        time.Duration `yaml:"conn_max_lifetime"`
	ConnMaxIdleTime        time.Duration `yaml:"conn_max_idle_time"`
}

// SQLiteConfig configures the local pure-Go SQLite backend.
type SQLiteConfig struct {
	Path         string        `yaml:"path"`
	BackupDir    string        `yaml:"backup_dir"`
	MaxReadConns int           `yaml:"max_read_conns"`
	BusyTimeout  time.Duration `yaml:"busy_timeout"`
}

// AuthConfig configures user/admin authentication (Entra ID OIDC and/or Kerberos SPNEGO only).
type AuthConfig struct {
	OIDC           OIDCConfig           `yaml:"oidc"`
	SPNEGO         SPNEGOConfig         `yaml:"spnego"`
	KeytabRotation KeytabRotationConfig `yaml:"keytab_rotation"`
	SessionIdleTTL time.Duration        `yaml:"session_idle_ttl"`
	SessionAbsTTL  time.Duration        `yaml:"session_abs_ttl"`
	MaxSessions    int                  `yaml:"max_sessions"`
}

// KeytabRotationConfig configures automatic and on-demand RFC 3244 (kpasswd)
// password and keytab rotation via adkit for the service principal(s) in the
// service keytab. When enabled, the keytab's parent directory must be writable
// by the kintai service user for atomic rename and <keytab>.lock locking.
type KeytabRotationConfig struct {
	Enabled             bool          `yaml:"enabled"`
	Domain              string        `yaml:"domain"`
	KeytabPath          string        `yaml:"keytab_path"`
	Principal           string        `yaml:"principal"`
	Interval            time.Duration `yaml:"interval"`
	PasswordLength      int           `yaml:"password_length"`
	RetainPreviousKVNOs int           `yaml:"retain_previous_kvnos"`
	DropPreviousKVNOs   bool          `yaml:"drop_previous_kvnos"`
	AdditionalSPNs      []string      `yaml:"additional_spns"`
}

// OIDCConfig configures Microsoft Entra ID OIDC (Authorization Code + PKCE).
type OIDCConfig struct {
	Enabled         bool     `yaml:"enabled"`
	TenantID        string   `yaml:"tenant_id"`
	IssuerURL       string   `yaml:"issuer_url"`
	ClientID        string   `yaml:"client_id"`
	ClientSecretEnv string   `yaml:"client_secret_env"`
	RedirectURL     string   `yaml:"redirect_url"`
	EmployeeGroups  []string `yaml:"employee_groups"`
	ManagerGroups   []string `yaml:"manager_groups"`
	HRGroups        []string `yaml:"hr_groups"`
	AdminGroups     []string `yaml:"admin_groups"`
}

// SPNEGOConfig configures Kerberos HTTP Negotiate (GSSAPI/SPNEGO) authentication via adkit.
type SPNEGOConfig struct {
	Enabled          bool     `yaml:"enabled"`
	Domain           string   `yaml:"domain"`
	KeytabPath       string   `yaml:"keytab_path"`
	ServicePrincipal string   `yaml:"service_principal"`
	Krb5ConfPath     string   `yaml:"krb5_conf_path"`
	EmployeeGroups   []string `yaml:"employee_groups"`
	ManagerGroups    []string `yaml:"manager_groups"`
	HRGroups         []string `yaml:"hr_groups"`
	AdminGroups      []string `yaml:"admin_groups"`
}

// NotifyConfig configures workflow email delivery (mutually exclusive between queue_db and ztmail).
// Plaintext SMTP password fields are intentionally omitted.
type NotifyConfig struct {
	Mode           NotifyMode `yaml:"mode"`
	Domain         string     `yaml:"domain"`
	Relay          string     `yaml:"relay"`
	Port           int        `yaml:"port"`
	Auth           string     `yaml:"auth"`     // "gssapi", "mtls", or "mtls-external"
	TLSMode        string     `yaml:"tls_mode"` // "required" or "implicit"
	KeytabPath     string     `yaml:"keytab_path"`
	Principal      string     `yaml:"principal"`
	ClientCertPath string     `yaml:"client_cert_path"`
	ClientKeyPath  string     `yaml:"client_key_path"`
	TLSCA          string     `yaml:"tls_ca"`
	From           string     `yaml:"from"`
}

// SekiBridgeConfig configures optional direct HTTP/IPC communication with seki.
type SekiBridgeConfig struct {
	Enabled       bool          `yaml:"enabled"`
	URL           string        `yaml:"url"`
	SekiWebURL    string        `yaml:"sekiweb_url"`
	Timeout       time.Duration `yaml:"timeout"`
	TLSCACertFile string        `yaml:"tls_ca_cert_file"`
}

// LoggingConfig configures structured slog output.
type LoggingConfig struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

// Load reads, strictly decodes, applies defaults to, and validates a YAML configuration file.
func Load(path string) (Config, error) {
	if strings.TrimSpace(path) == "" {
		return Config{}, fmt.Errorf("%w: config path is required", ErrInvalidConfig)
	}
	f, err := os.Open(path) //nolint:gosec // G304: explicit operator-supplied config file path
	if err != nil {
		return Config{}, fmt.Errorf("open config %q: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, maxConfigFileBytes+1))
	if err != nil {
		return Config{}, fmt.Errorf("read config %q: %w", path, err)
	}
	if int64(len(data)) > maxConfigFileBytes {
		return Config{}, fmt.Errorf("%w: config file exceeds %d bytes", ErrInvalidConfig, maxConfigFileBytes)
	}
	return Parse(data)
}

// Parse strictly decodes YAML bytes (rejecting unknown fields and multi-document streams),
// applies operational defaults, and validates all security and functional invariants.
func Parse(data []byte) (Config, error) {
	var cfg Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("%w: decode yaml: %w", ErrInvalidConfig, err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("%w: multi-document YAML is not permitted", ErrInvalidConfig)
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// ApplyDefaults populates safe operational defaults for omitted fields.
func (c *Config) ApplyDefaults() {
	if strings.TrimSpace(c.Timezone) == "" {
		c.Timezone = DefaultTimezone
	}
	applyServerDefaults(&c.Server)
	applyStorageDefaults(&c.Storage)
	applyAuthDefaults(&c.Auth)
	applyNotifyDefaults(&c.Notify)
	if c.SekiBridge.Timeout <= 0 {
		c.SekiBridge.Timeout = DefaultSekiBridgeTimeout
	}
	if strings.TrimSpace(c.Logging.Level) == "" {
		c.Logging.Level = DefaultLogLevel
	}
	if strings.TrimSpace(c.Logging.Format) == "" {
		c.Logging.Format = DefaultLogFormat
	}
}

func applyServerDefaults(s *ServerConfig) {
	if strings.TrimSpace(s.ListenAddr) == "" {
		s.ListenAddr = DefaultListenAddr
	}
	if s.ReadTimeout <= 0 {
		s.ReadTimeout = DefaultReadTimeout
	}
	if s.WriteTimeout <= 0 {
		s.WriteTimeout = DefaultWriteTimeout
	}
	if s.IdleTimeout <= 0 {
		s.IdleTimeout = DefaultIdleTimeout
	}
	if s.ShutdownTimeout <= 0 {
		s.ShutdownTimeout = DefaultShutdownTimeout
	}
	if s.MaxBodyBytes <= 0 {
		s.MaxBodyBytes = DefaultMaxBodyBytes
	}
}

func applyStorageDefaults(s *StorageConfig) {
	if s.MSSQL.Port == 0 {
		s.MSSQL.Port = DefaultMSSQLPort
	}
	if s.MSSQL.MaxOpenConns <= 0 {
		s.MSSQL.MaxOpenConns = DefaultMaxOpenConns
	}
	if s.MSSQL.MaxIdleConns <= 0 {
		s.MSSQL.MaxIdleConns = DefaultMaxIdleConns
	}
	if s.MSSQL.ConnMaxLifetime <= 0 {
		s.MSSQL.ConnMaxLifetime = DefaultConnMaxLifetime
	}
	if s.MSSQL.ConnMaxIdleTime <= 0 {
		s.MSSQL.ConnMaxIdleTime = DefaultConnMaxIdleTime
	}
	if s.SQLite.MaxReadConns <= 0 {
		s.SQLite.MaxReadConns = DefaultSQLiteReadConns
	}
	if s.SQLite.BusyTimeout <= 0 {
		s.SQLite.BusyTimeout = DefaultSQLiteBusyTime
	}
}

func applyAuthDefaults(a *AuthConfig) {
	if a.SessionIdleTTL <= 0 {
		a.SessionIdleTTL = DefaultSessionIdleTTL
	}
	if a.SessionAbsTTL <= 0 {
		a.SessionAbsTTL = DefaultSessionAbsTTL
	}
	if a.MaxSessions <= 0 {
		a.MaxSessions = DefaultMaxSessions
	}
}

func applyNotifyDefaults(n *NotifyConfig) {
	if n.Mode == "" {
		n.Mode = NotifyModeQueueDB
	}
	if n.Port == 0 {
		n.Port = DefaultSMTPPort
	}
	if n.Mode == NotifyModeZTMail && strings.TrimSpace(n.Auth) == "" {
		n.Auth = ztAuthGSSAPI
	}
	if n.Mode == NotifyModeZTMail && strings.TrimSpace(n.TLSMode) == "" {
		n.TLSMode = tlsModeRequired
	}
}

// Validate enforces fail-closed security and structural checks across all configuration sections.
func (c Config) Validate() error {
	if _, err := time.LoadLocation(c.Timezone); err != nil {
		return fmt.Errorf("%w: invalid timezone %q: %w", ErrInvalidConfig, c.Timezone, err)
	}
	if err := validateServer(c.Server); err != nil {
		return err
	}
	if err := validateStorage(c.Storage, c.Server.DevMode); err != nil {
		return err
	}
	if err := validateAuth(c.Auth, c.Server.AllowInsecureHTTP); err != nil {
		return err
	}
	if err := c.validateKeytabRotation(); err != nil {
		return err
	}
	if err := validateNotify(c.Notify); err != nil {
		return err
	}
	if err := validateSekiBridge(c.SekiBridge); err != nil {
		return err
	}
	return validateLogging(c.Logging)
}

func validateServer(s ServerConfig) error {
	host, portStr, err := net.SplitHostPort(s.ListenAddr)
	if err != nil {
		return fmt.Errorf("%w: server.listen_addr %q: %w", ErrInvalidConfig, s.ListenAddr, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < minTCPPort || port > maxTCPPort {
		return fmt.Errorf("%w: server.listen_addr invalid port %q", ErrInvalidConfig, portStr)
	}
	if !s.AllowInsecureHTTP {
		if strings.TrimSpace(s.TLSCertFile) == "" || strings.TrimSpace(s.TLSKeyFile) == "" {
			return fmt.Errorf("%w: server.tls_cert_file and server.tls_key_file are required unless allow_insecure_http is true", ErrInsecureConfig)
		}
	} else if !s.DevMode && !isLoopbackHost(host) {
		return fmt.Errorf("%w: server.allow_insecure_http is only permitted on loopback or dev_mode", ErrInsecureConfig)
	}
	if strings.TrimSpace(s.ExternalURL) != "" {
		if err := validateExternalURL(s.ExternalURL, s.AllowInsecureHTTP); err != nil {
			return err
		}
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validateExternalURL(raw string, allowHTTP bool) error {
	if strings.HasSuffix(raw, "/") {
		return fmt.Errorf("%w: server.external_url must not have a trailing slash", ErrInvalidConfig)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: invalid server.external_url %q", ErrInvalidConfig, raw)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%w: server.external_url must not contain query or fragment", ErrInvalidConfig)
	}
	if u.Scheme == schemeHTTPS {
		return nil
	}
	if allowHTTP && u.Scheme == schemeHTTP {
		return nil
	}
	return fmt.Errorf("%w: server.external_url must use https", ErrInsecureConfig)
}

func validateStorage(s StorageConfig, devMode bool) error {
	switch s.Mode {
	case StorageModeMSSQL:
		return validateMSSQL(s.MSSQL, devMode)
	case StorageModeSQLite:
		return validateSQLite(s.SQLite)
	case StorageModeMSSQLSync:
		if err := validateMSSQL(s.MSSQL, devMode); err != nil {
			return err
		}
		return validateSQLite(s.SQLite)
	default:
		return fmt.Errorf("%w: storage.mode must be mssql, mssql+sync, or sqlite (got %q)", ErrInvalidConfig, s.Mode)
	}
}

func validateMSSQL(m MSSQLConfig, devMode bool) error {
	if strings.TrimSpace(m.Host) == "" {
		return fmt.Errorf("%w: storage.mssql.host is required", ErrInvalidConfig)
	}
	if m.Port < minTCPPort || m.Port > maxTCPPort {
		return fmt.Errorf("%w: storage.mssql.port must be 1..65535", ErrInvalidConfig)
	}
	if strings.TrimSpace(m.Database) == "" {
		return fmt.Errorf("%w: storage.mssql.database is required", ErrInvalidConfig)
	}
	if !m.Encrypt {
		return fmt.Errorf("%w: storage.mssql.encrypt must be true (mandatory TLS)", ErrInsecureConfig)
	}
	if m.TrustServerCertificate && !devMode {
		return fmt.Errorf("%w: storage.mssql.trust_server_certificate is forbidden outside dev_mode", ErrInsecureConfig)
	}
	if !m.UseSSPI && !m.UseCCache && (strings.TrimSpace(m.KeytabPath) == "" || strings.TrimSpace(m.Principal) == "" || strings.TrimSpace(m.Realm) == "") {
		return fmt.Errorf("%w: storage.mssql requires use_sspi=true, use_ccache=true, or keytab_path+principal+realm", ErrInsecureConfig)
	}
	if m.MaxIdleConns > m.MaxOpenConns {
		return fmt.Errorf("%w: storage.mssql.max_idle_conns must not exceed max_open_conns", ErrInvalidConfig)
	}
	return nil
}

func validateSQLite(sq SQLiteConfig) error {
	if strings.TrimSpace(sq.Path) == "" {
		return fmt.Errorf("%w: storage.sqlite.path is required", ErrInvalidConfig)
	}
	return nil
}

func validateAuth(a AuthConfig, allowHTTP bool) error {
	if !a.OIDC.Enabled && !a.SPNEGO.Enabled {
		return fmt.Errorf("%w: at least one auth provider (oidc or spnego) must be enabled", ErrInsecureConfig)
	}
	if a.SessionIdleTTL > a.SessionAbsTTL {
		return fmt.Errorf("%w: auth.session_idle_ttl must not exceed auth.session_abs_ttl", ErrInvalidConfig)
	}
	if a.OIDC.Enabled {
		if err := validateOIDC(a.OIDC, allowHTTP); err != nil {
			return err
		}
	}
	if a.SPNEGO.Enabled {
		if err := validateSPNEGO(a.SPNEGO); err != nil {
			return err
		}
	}
	return nil
}

// EffectiveKeytabRotation resolves keytab rotation settings by inheriting
// omitted domain, keytab_path, principal, and shared SPNEGO service_principal
// from auth.spnego and storage.mssql.
func (c Config) EffectiveKeytabRotation() KeytabRotationConfig {
	kr := c.Auth.KeytabRotation
	kr.KeytabPath = strings.TrimSpace(kr.KeytabPath)
	if kr.KeytabPath == "" {
		kr.KeytabPath = strings.TrimSpace(c.Auth.SPNEGO.KeytabPath)
	}
	if kr.KeytabPath == "" {
		kr.KeytabPath = strings.TrimSpace(c.Storage.MSSQL.KeytabPath)
	}

	kr.Domain = strings.TrimSpace(kr.Domain)
	if kr.Domain == "" {
		kr.Domain = strings.TrimSpace(c.Auth.SPNEGO.Domain)
	}
	if kr.Domain == "" {
		kr.Domain = strings.TrimSpace(c.Storage.MSSQL.Realm)
	}

	kr.Principal = strings.TrimSpace(kr.Principal)
	if kr.Principal == "" {
		kr.Principal = strings.TrimSpace(c.Storage.MSSQL.Principal)
	}

	seen := make(map[string]struct{}, len(kr.AdditionalSPNs)+1)
	if kr.Principal != "" {
		seen[strings.ToLower(kr.Principal)] = struct{}{}
	}
	spns := make([]string, 0, len(kr.AdditionalSPNs)+1)
	addSPN := func(raw string) {
		s := strings.TrimSpace(raw)
		if s == "" {
			return
		}
		key := strings.ToLower(s)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		spns = append(spns, s)
	}
	for _, s := range kr.AdditionalSPNs {
		addSPN(s)
	}
	if c.Auth.SPNEGO.Enabled &&
		strings.TrimSpace(c.Auth.SPNEGO.KeytabPath) != "" &&
		strings.TrimSpace(c.Auth.SPNEGO.KeytabPath) == kr.KeytabPath {
		addSPN(c.Auth.SPNEGO.ServicePrincipal)
	}
	kr.AdditionalSPNs = spns
	return kr
}

func (c Config) validateKeytabRotation() error {
	kr := c.EffectiveKeytabRotation()
	if kr.Interval < 0 || kr.PasswordLength < 0 || kr.RetainPreviousKVNOs < 0 {
		return fmt.Errorf("%w: auth.keytab_rotation interval, password_length, and retain_previous_kvnos must be non-negative", ErrInvalidConfig)
	}
	if kr.DropPreviousKVNOs && kr.RetainPreviousKVNOs > 0 {
		return fmt.Errorf("%w: auth.keytab_rotation cannot combine drop_previous_kvnos with retain_previous_kvnos > 0", ErrInvalidConfig)
	}
	if kr.PasswordLength != 0 && (kr.PasswordLength < minRotatedPasswordLen || kr.PasswordLength > maxRotatedPasswordLen) {
		return fmt.Errorf(
			"%w: auth.keytab_rotation.password_length must be between %d and %d",
			ErrInvalidConfig, minRotatedPasswordLen, maxRotatedPasswordLen,
		)
	}
	if !kr.Enabled {
		return nil
	}
	if kr.KeytabPath == "" || strings.ContainsRune(kr.KeytabPath, '\x00') {
		return fmt.Errorf("%w: auth.keytab_rotation requires a valid keytab_path", ErrInvalidConfig)
	}
	if kr.Domain == "" {
		return fmt.Errorf("%w: auth.keytab_rotation requires domain (or auth.spnego.domain / storage.mssql.realm)", ErrInvalidConfig)
	}
	return nil
}

func validateOIDC(o OIDCConfig, allowHTTP bool) error {
	if strings.TrimSpace(o.TenantID) == "" && strings.TrimSpace(o.IssuerURL) == "" {
		return fmt.Errorf("%w: auth.oidc requires tenant_id or issuer_url", ErrInvalidConfig)
	}
	if strings.TrimSpace(o.ClientID) == "" {
		return fmt.Errorf("%w: auth.oidc.client_id is required", ErrInvalidConfig)
	}
	if strings.TrimSpace(o.RedirectURL) == "" {
		return fmt.Errorf("%w: auth.oidc.redirect_url is required", ErrInvalidConfig)
	}
	u, err := url.Parse(o.RedirectURL)
	if err != nil || u.Host == "" || (u.Scheme != schemeHTTPS && (!allowHTTP || u.Scheme != schemeHTTP)) {
		return fmt.Errorf("%w: auth.oidc.redirect_url must be a valid https URL", ErrInsecureConfig)
	}
	if !hasAnyRoleGroup(o.EmployeeGroups, o.ManagerGroups, o.HRGroups, o.AdminGroups) {
		return fmt.Errorf("%w: auth.oidc requires at least one role group mapping", ErrInsecureConfig)
	}
	return nil
}

func validateSPNEGO(s SPNEGOConfig) error {
	if strings.TrimSpace(s.Domain) == "" {
		return fmt.Errorf("%w: auth.spnego.domain is required", ErrInvalidConfig)
	}
	if strings.TrimSpace(s.KeytabPath) == "" {
		return fmt.Errorf("%w: auth.spnego.keytab_path is required", ErrInvalidConfig)
	}
	if strings.TrimSpace(s.ServicePrincipal) == "" {
		return fmt.Errorf("%w: auth.spnego.service_principal is required", ErrInvalidConfig)
	}
	if !hasAnyRoleGroup(s.EmployeeGroups, s.ManagerGroups, s.HRGroups, s.AdminGroups) {
		return fmt.Errorf("%w: auth.spnego requires at least one role group mapping", ErrInsecureConfig)
	}
	return nil
}

func hasAnyRoleGroup(groups ...[]string) bool {
	for _, g := range groups {
		if len(g) > 0 {
			return true
		}
	}
	return false
}

func validateNotify(n NotifyConfig) error {
	switch n.Mode {
	case NotifyModeQueueDB, NotifyModeDisabled:
		if strings.TrimSpace(n.Relay) != "" || strings.TrimSpace(n.ClientCertPath) != "" {
			return fmt.Errorf("%w: notify ztmail settings must not be set when notify.mode is %q", ErrInvalidConfig, n.Mode)
		}
		return nil
	case NotifyModeZTMail:
		if strings.TrimSpace(n.Domain) == "" && strings.TrimSpace(n.Relay) == "" {
			return fmt.Errorf("%w: notify.ztmail requires domain or relay", ErrInvalidConfig)
		}
		if n.Port < minTCPPort || n.Port > maxTCPPort {
			return fmt.Errorf("%w: notify.port must be 1..65535", ErrInvalidConfig)
		}
		if n.TLSMode != tlsModeRequired && n.TLSMode != tlsModeImplicit {
			return fmt.Errorf("%w: notify.tls_mode must be required or implicit", ErrInsecureConfig)
		}
		return validateZTMailAuth(n)
	default:
		return fmt.Errorf("%w: notify.mode must be queue_db, ztmail, or disabled (got %q)", ErrInvalidConfig, n.Mode)
	}
}

func validateZTMailAuth(n NotifyConfig) error {
	switch n.Auth {
	case ztAuthGSSAPI:
		return nil
	case ztAuthMTLS, ztAuthMTLSExt:
		if strings.TrimSpace(n.ClientCertPath) == "" || strings.TrimSpace(n.ClientKeyPath) == "" || strings.TrimSpace(n.From) == "" {
			return fmt.Errorf("%w: notify %s requires client_cert_path, client_key_path, and from", ErrInvalidConfig, n.Auth)
		}
		return nil
	default:
		return fmt.Errorf("%w: notify.auth must be gssapi, mtls, or mtls-external (got %q)", ErrInsecureConfig, n.Auth)
	}
}

func validateSekiBridge(sb SekiBridgeConfig) error {
	if strings.TrimSpace(sb.SekiWebURL) != "" {
		wu, err := url.Parse(sb.SekiWebURL)
		if err != nil || wu.Host == "" || wu.Scheme != schemeHTTPS {
			return fmt.Errorf("%w: seki_bridge.sekiweb_url must be a valid https URL", ErrInsecureConfig)
		}
	}
	if !sb.Enabled {
		return nil
	}
	u, err := url.Parse(sb.URL)
	if err != nil || u.Scheme == "" {
		return fmt.Errorf("%w: seki_bridge.url must be a valid URL", ErrInvalidConfig)
	}
	switch u.Scheme {
	case schemeHTTPS, schemeUnix, schemeNPipe:
		return nil
	default:
		return fmt.Errorf("%w: seki_bridge.url must use https, unix, or npipe", ErrInsecureConfig)
	}
}

func validateLogging(l LoggingConfig) error {
	switch strings.ToLower(strings.TrimSpace(l.Level)) {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("%w: logging.level must be debug, info, warn, or error", ErrInvalidConfig)
	}
	switch strings.ToLower(strings.TrimSpace(l.Format)) {
	case "json", "text":
		return nil
	default:
		return fmt.Errorf("%w: logging.format must be json or text", ErrInvalidConfig)
	}
}
