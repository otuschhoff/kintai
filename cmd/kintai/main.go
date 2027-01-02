// Command kintai is the single-binary employee, manager, and HR time-attendance
// and leave-management web application.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/otuschhoff/kintai/approval"
	"github.com/otuschhoff/kintai/attendance"
	"github.com/otuschhoff/kintai/audit"
	"github.com/otuschhoff/kintai/auth"
	"github.com/otuschhoff/kintai/config"
	"github.com/otuschhoff/kintai/db"
	"github.com/otuschhoff/kintai/hradmin"
	"github.com/otuschhoff/kintai/leave"
	"github.com/otuschhoff/kintai/migrate"
	"github.com/otuschhoff/kintai/notify"
	"github.com/otuschhoff/kintai/reports"
	"github.com/otuschhoff/kintai/sekibridge"
	"github.com/otuschhoff/kintai/store"
	"github.com/otuschhoff/kintai/web"
)

var version = "0.1.0-dev"

const (
	exitCodeOK         = 0
	exitCodeError      = 1
	exitCodePanic      = 2
	healthcheckTimeout = 5 * time.Second
	dbVerifyTimeout    = 10 * time.Second
)

type cliError string

func (e cliError) Error() string { return string(e) }

const (
	errNotImplemented cliError = "subcommand not yet wired (planned in a later implementation phase)"
	errUnhealthy      cliError = "healthcheck returned non-200 status"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	logger := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	code := exitCodeOK
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				logger.ErrorContext(
					context.Background(),
					"unhandled panic recovered at CLI boundary",
					"panic", rec,
					"stack", string(debug.Stack()),
				)
				code = exitCodePanic
			}
		}()

		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		cmd := newRootCommand(logger, stdout)
		cmd.SetOut(stdout)
		cmd.SetErr(stderr)
		cmd.SetArgs(args)

		if err := cmd.ExecuteContext(ctx); err != nil {
			if !errors.Is(err, context.Canceled) {
				logger.ErrorContext(ctx, "command failed", "error", err.Error())
			}
			code = exitCodeError
		}
	}()
	return code
}

func newRootCommand(logger *slog.Logger, stdout io.Writer) *cobra.Command {
	var cfgPath string

	root := &cobra.Command{
		Use:           "kintai",
		Short:         "Clean-room employee, manager, and HR time-attendance & leave-management service",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().StringVarP(&cfgPath, "config", "c", "config.yaml", "Path to YAML configuration file")

	root.AddCommand(
		newVersionCommand(stdout),
		newVerifyConfigCommand(logger, &cfgPath),
		newVerifyDBCommand(logger, &cfgPath),
		newServeCommand(logger, &cfgPath),
		newHealthcheckCommand(logger),
		newMigrateCommand(logger, &cfgPath),
		newKeytabCommand(logger, stdout, &cfgPath),
	)
	return root
}

func newVersionCommand(stdout io.Writer) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print kintai version information",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			if _, err := fmt.Fprintf(stdout, "kintai %s\n", version); err != nil {
				return fmt.Errorf("write version: %w", err)
			}
			return nil
		},
	}
}

func newVerifyConfigCommand(logger *slog.Logger, cfgPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "verify-config",
		Short: "Load and validate a YAML configuration file",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load(*cfgPath)
			if err != nil {
				return fmt.Errorf("load config: %w", err)
			}
			logger.InfoContext(
				cmd.Context(),
				"configuration valid",
				"storage_mode", string(cfg.Storage.Mode),
				"oidc_enabled", cfg.Auth.OIDC.Enabled,
				"spnego_enabled", cfg.Auth.SPNEGO.Enabled,
				"notify_mode", string(cfg.Notify.Mode),
				"seki_bridge_enabled", cfg.SekiBridge.Enabled,
			)
			return nil
		},
	}
}

func newVerifyDBCommand(logger *slog.Logger, cfgPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "verify-db",
		Short: "Verify configured SQLite and/or Kerberos/TLS SQL Server connectivity",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load(*cfgPath)
			if err != nil {
				return fmt.Errorf("load config: %w", err)
			}
			probeCtx, cancel := context.WithTimeout(cmd.Context(), dbVerifyTimeout)
			defer cancel()

			switch cfg.Storage.Mode {
			case config.StorageModeSQLite:
				return probeSQLite(probeCtx, logger, cfg.Storage.SQLite)
			case config.StorageModeMSSQL:
				return probeMSSQL(probeCtx, logger, cfg.Storage.MSSQL, cfg.Server.DevMode)
			case config.StorageModeMSSQLSync:
				if err := probeMSSQL(probeCtx, logger, cfg.Storage.MSSQL, cfg.Server.DevMode); err != nil {
					return err
				}
				return probeSQLite(probeCtx, logger, cfg.Storage.SQLite)
			default:
				return fmt.Errorf("%w: unsupported storage.mode %q", config.ErrInvalidConfig, cfg.Storage.Mode)
			}
		},
	}
}

func probeSQLite(ctx context.Context, logger *slog.Logger, cfg config.SQLiteConfig) error {
	h, err := db.OpenSQLite(ctx, cfg)
	if err != nil {
		return fmt.Errorf("open sqlite: %w", err)
	}
	defer func() { _ = h.Close() }()
	st := db.Ping(ctx, h)
	if !st.Healthy {
		return fmt.Errorf("sqlite unhealthy: %s", st.Error)
	}
	logger.InfoContext(ctx, "database verified", "dialect", string(st.Dialect), "latency_ms", st.Latency.Milliseconds())
	return nil
}

func probeMSSQL(ctx context.Context, logger *slog.Logger, cfg config.MSSQLConfig, devMode bool) error {
	h, err := db.OpenMSSQL(ctx, cfg, devMode)
	if err != nil {
		return fmt.Errorf("open mssql: %w", err)
	}
	defer func() { _ = h.Close() }()
	st := db.Ping(ctx, h)
	if !st.Healthy {
		return fmt.Errorf("mssql unhealthy: %s", st.Error)
	}
	logger.InfoContext(ctx, "database verified", "dialect", string(st.Dialect), "latency_ms", st.Latency.Milliseconds())
	return nil
}

func newServeCommand(logger *slog.Logger, cfgPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "Run the kintai HTTPS web application server",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load(*cfgPath)
			if err != nil {
				return fmt.Errorf("load config: %w", err)
			}
			return serveApp(cmd.Context(), logger, cfg)
		},
	}
}

func serveApp(ctx context.Context, logger *slog.Logger, cfg config.Config) error {
	handle, err := openPrimaryDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = handle.Close() }()

	archiveHandle, closeArchive, err := openArchiveDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer closeArchive()

	st, err := store.New(handle)
	if err != nil {
		return fmt.Errorf("init store: %w", err)
	}
	sekiCli, err := sekibridge.NewClient(cfg.SekiBridge.Enabled, cfg.SekiBridge.URL, cfg.SekiBridge.Timeout, nil)
	if err != nil {
		return fmt.Errorf("init seki bridge: %w", err)
	}
	notifier, err := initNotifier(cfg.Notify, st)
	if err != nil {
		return err
	}

	auditor := audit.New(os.Stderr)
	sessions := auth.NewSessionStore(
		cfg.Auth.SessionIdleTTL, cfg.Auth.SessionAbsTTL,
		cfg.Auth.MaxSessions, cfg.Server.AllowInsecureHTTP, nil,
	)
	authRes, err := initAuthHandlers(ctx, cfg, sessions, newIdentityBinder(st), logger)
	if err != nil {
		return err
	}
	defer authRes.close()

	leaveSvc := leave.NewService(st, nil)
	attSvc := attendance.NewService(st, leaveSvc, auditor, nil)
	appSvc := approval.NewService(st, leaveSvc, notifier, auditor, nil)
	hrSvc := hradmin.NewService(st, leaveSvc, sekiCli, auditor, nil)

	webSrv, err := web.NewServer(web.Dependencies{
		Config:        cfg,
		Logger:        logger,
		Auditor:       auditor,
		DB:            handle,
		ArchiveDB:     archiveHandle,
		Store:         st,
		Sessions:      sessions,
		OIDC:          authRes.oidc,
		SPNEGO:        authRes.spnego,
		KeytabRotator: authRes.rotator,
		ReloadKeytab:  authRes.reloadKeytab,
		Attendance:    attSvc,
		Leave:         leaveSvc,
		Approval:      appSvc,
		HRAdmin:       hrSvc,
		PDF:           reports.NewPDFRenderer("", nil),
	})
	if err != nil {
		return fmt.Errorf("init web server: %w", err)
	}
	defer webSrv.Close()

	httpSrv := &http.Server{
		Addr:              cfg.Server.ListenAddr,
		Handler:           webSrv.Handler(),
		ReadTimeout:       cfg.Server.ReadTimeout,
		ReadHeaderTimeout: cfg.Server.ReadTimeout,
		WriteTimeout:      cfg.Server.WriteTimeout,
		IdleTimeout:       cfg.Server.IdleTimeout,
	}

	errCh := make(chan error, 1)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				logger.ErrorContext(ctx, "http server goroutine panic recovered", "panic", rec, "stack", string(debug.Stack()))
				errCh <- fmt.Errorf("http server panic: %v", rec)
			}
		}()
		logger.InfoContext(ctx, "kintai server listening", "addr", cfg.Server.ListenAddr, "tls", !cfg.Server.AllowInsecureHTTP)
		if cfg.Server.AllowInsecureHTTP {
			errCh <- httpSrv.ListenAndServe()
		} else {
			errCh <- httpSrv.ListenAndServeTLS(cfg.Server.TLSCertFile, cfg.Server.TLSKeyFile)
		}
	}()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.Server.ShutdownTimeout)
		defer cancel()
		if err := httpSrv.Shutdown(shutCtx); err != nil {
			return fmt.Errorf("graceful shutdown: %w", err)
		}
		return nil
	case srvErr := <-errCh:
		if errors.Is(srvErr, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("http server exited: %w", srvErr)
	}
}

func identityLookupCandidates(id auth.Identity) []string {
	var out []string
	if bare, _, ok := strings.Cut(strings.TrimSpace(id.Principal), "@"); ok && bare != "" {
		out = append(out, bare)
	}
	if p := strings.TrimSpace(id.Principal); p != "" {
		out = append(out, p)
	}
	if em := strings.TrimSpace(id.Email); em != "" {
		out = append(out, em)
	}
	return out
}

func newIdentityBinder(st *store.Store) auth.IdentityBinder {
	return func(ctx context.Context, id auth.Identity) auth.Identity {
		if st == nil || (id.CompanyID > 0 && id.EmployeeNo > 0) {
			return id
		}
		for _, cand := range identityLookupCandidates(id) {
			wu, err := st.GetWebUserByUsername(ctx, nil, cand)
			if err == nil && wu.Employee.CompanyID > 0 && wu.Employee.EmployeeNo > 0 {
				id.CompanyID = wu.Employee.CompanyID
				id.EmployeeNo = wu.Employee.EmployeeNo
				id.WebUserID = wu.ID
				return id
			}
		}
		if emp, err := st.GetEmployeeByEmail(ctx, nil, id.Email); err == nil && emp.Key.CompanyID > 0 && emp.Key.EmployeeNo > 0 {
			id.CompanyID = emp.Key.CompanyID
			id.EmployeeNo = emp.Key.EmployeeNo
		}
		return id
	}
}

type authWiring struct {
	oidc         *auth.OIDCHandler
	spnego       *auth.SPNEGOHandler
	rotator      auth.KeytabRotator
	reloadKeytab func() error
	close        func()
}

func buildKeytabRotationOptions(kr config.KeytabRotationConfig) auth.KeytabRotationOptions {
	return auth.KeytabRotationOptions{
		Enabled:             kr.Enabled,
		Principal:           kr.Principal,
		Interval:            kr.Interval,
		Background:          true,
		PasswordLength:      kr.PasswordLength,
		RetainPreviousKVNOs: kr.RetainPreviousKVNOs,
		DropPreviousKVNOs:   kr.DropPreviousKVNOs,
		AdditionalSPNs:      kr.AdditionalSPNs,
	}
}

func buildOIDCHandler(cfg config.Config, sessions *auth.SessionStore, binder auth.IdentityBinder) *auth.OIDCHandler {
	if !cfg.Auth.OIDC.Enabled {
		return nil
	}
	issuer := strings.TrimSpace(cfg.Auth.OIDC.IssuerURL)
	if issuer == "" && strings.TrimSpace(cfg.Auth.OIDC.TenantID) != "" {
		issuer = fmt.Sprintf("https://login.microsoftonline.com/%s/v2.0", strings.TrimSpace(cfg.Auth.OIDC.TenantID))
	}
	secret := ""
	if envName := strings.TrimSpace(cfg.Auth.OIDC.ClientSecretEnv); envName != "" {
		secret = os.Getenv(envName)
	}
	return auth.NewOIDCHandler(auth.OIDCHandlerOptions{
		IssuerURL:    issuer,
		ClientID:     cfg.Auth.OIDC.ClientID,
		ClientSecret: secret,
		RedirectURL:  cfg.Auth.OIDC.RedirectURL,
		Mapper: auth.NewRoleMapper(
			cfg.Auth.OIDC.EmployeeGroups,
			cfg.Auth.OIDC.ManagerGroups,
			cfg.Auth.OIDC.HRGroups,
			cfg.Auth.OIDC.AdminGroups,
		),
		Binder:       binder,
		SecureCookie: !cfg.Server.AllowInsecureHTTP,
	}, sessions)
}

func initSPNEGOHandler(
	ctx context.Context,
	cfg config.Config,
	kr config.KeytabRotationConfig,
	rotOpts auth.KeytabRotationOptions,
	sessions *auth.SessionStore,
	binder auth.IdentityBinder,
	sharesKeytab bool,
) (*auth.SPNEGOHandler, *auth.ADGroupAuthorizer, func() error, func(), error) {
	verifier, err := auth.NewAdkitAcceptor(cfg.Auth.SPNEGO.KeytabPath, cfg.Auth.SPNEGO.ServicePrincipal)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("init spnego verifier: %w", err)
	}
	adDomain := strings.TrimSpace(cfg.Auth.SPNEGO.Domain)
	if adDomain == "" {
		adDomain = strings.TrimSpace(cfg.Storage.MSSQL.Realm)
	}
	authorizerOpts := auth.ADGroupAuthorizerOptions{
		Domain:         adDomain,
		KeytabFile:     cfg.Auth.SPNEGO.KeytabPath,
		Principal:      kr.Principal,
		AdminGroups:    cfg.Auth.SPNEGO.AdminGroups,
		HRGroups:       cfg.Auth.SPNEGO.HRGroups,
		ManagerGroups:  cfg.Auth.SPNEGO.ManagerGroups,
		EmployeeGroups: cfg.Auth.SPNEGO.EmployeeGroups,
	}
	if sharesKeytab {
		authorizerOpts.Rotation = rotOpts
	}
	authorizer, err := auth.NewADGroupAuthorizer(authorizerOpts)
	if err != nil {
		_ = verifier.Close()
		return nil, nil, nil, nil, fmt.Errorf("init spnego authorizer: %w", err)
	}
	cleanup := func() {
		shutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), config.DefaultShutdownTimeout)
		defer cancel()
		_ = authorizer.Close(shutCtx)
		_ = verifier.Close()
	}
	handler := auth.NewSPNEGOHandler(verifier, authorizer, sessions, time.Now)
	handler.SetIdentityBinder(binder)
	return handler, authorizer, verifier.Reload, cleanup, nil
}

func initAuthHandlers(
	ctx context.Context,
	cfg config.Config,
	sessions *auth.SessionStore,
	binder auth.IdentityBinder,
	logger *slog.Logger,
) (authWiring, error) {
	var cleanups []func()
	closeAll := func() {
		for _, fn := range slices.Backward(cleanups) {
			fn()
		}
	}

	res := authWiring{
		oidc:  buildOIDCHandler(cfg, sessions, binder),
		close: closeAll,
	}

	kr := cfg.EffectiveKeytabRotation()
	rotOpts := buildKeytabRotationOptions(kr)
	spnegoSharesKeytab := cfg.Auth.SPNEGO.Enabled && kr.Enabled && strings.TrimSpace(cfg.Auth.SPNEGO.KeytabPath) == kr.KeytabPath

	if cfg.Auth.SPNEGO.Enabled {
		handler, authorizer, reloadFn, cleanup, err := initSPNEGOHandler(ctx, cfg, kr, rotOpts, sessions, binder, spnegoSharesKeytab)
		if err != nil {
			closeAll()
			return authWiring{}, err
		}
		cleanups = append(cleanups, cleanup)
		res.spnego = handler
		if spnegoSharesKeytab {
			res.rotator = authorizer
		}
		res.reloadKeytab = reloadFn
	}

	if kr.Enabled && res.rotator == nil {
		standalone, err := auth.NewStandaloneKeytabRotator(kr.Domain, kr.KeytabPath, rotOpts)
		if err != nil {
			closeAll()
			return authWiring{}, fmt.Errorf("init standalone keytab rotator: %w", err)
		}
		cleanups = append(cleanups, func() {
			shutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), config.DefaultShutdownTimeout)
			defer cancel()
			_ = standalone.Close(shutCtx)
		})
		res.rotator = standalone
	}

	if res.rotator != nil {
		if err := res.rotator.StartPasswordRotation(); err != nil {
			closeAll()
			return authWiring{}, fmt.Errorf("start background keytab rotation: %w", err)
		}
		if logger != nil {
			st := res.rotator.RotationStatus()
			logger.InfoContext(ctx, "adkit automatic principal password/keytab rotation started",
				"principal", kr.Principal,
				"domain", kr.Domain,
				"keytab_path", kr.KeytabPath,
				"interval", st.Interval.String(),
				"additional_spns", kr.AdditionalSPNs,
			)
		}
	}

	return res, nil
}

func openArchiveDB(ctx context.Context, cfg config.Config) (*db.Handle, func(), error) {
	if cfg.Storage.Mode != config.StorageModeMSSQLSync || strings.TrimSpace(cfg.Storage.SQLite.Path) == "" {
		return nil, func() {}, nil
	}
	h, err := db.OpenSQLite(ctx, cfg.Storage.SQLite)
	if err != nil {
		return nil, nil, fmt.Errorf("open archive sqlite: %w", err)
	}
	return h, func() { _ = h.Close() }, nil
}

func openPrimaryDB(ctx context.Context, cfg config.Config) (*db.Handle, error) {
	if cfg.Storage.Mode == config.StorageModeSQLite {
		h, err := db.OpenSQLite(ctx, cfg.Storage.SQLite)
		if err != nil {
			return nil, fmt.Errorf("open sqlite: %w", err)
		}
		return h, nil
	}
	h, err := db.OpenMSSQL(ctx, cfg.Storage.MSSQL, cfg.Server.DevMode)
	if err != nil {
		return nil, fmt.Errorf("open mssql: %w", err)
	}
	return h, nil
}

func initNotifier(cfg config.NotifyConfig, st *store.Store) (*notify.Notifier, error) {
	if cfg.Mode == config.NotifyModeZTMail {
		cli, err := notify.NewZTMailClient(cfg)
		if err != nil {
			return nil, fmt.Errorf("init ztmail: %w", err)
		}
		n, err := notify.New(cfg.Mode, cfg.From, nil, cli)
		if err != nil {
			return nil, fmt.Errorf("init ztmail notifier: %w", err)
		}
		return n, nil
	}
	n, err := notify.New(cfg.Mode, cfg.From, st, nil)
	if err != nil {
		return nil, fmt.Errorf("init notifier: %w", err)
	}
	return n, nil
}

func newHealthcheckCommand(logger *slog.Logger) *cobra.Command {
	var targetURL string
	cmd := &cobra.Command{
		Use:   "healthcheck",
		Short: "Probe a running kintai HTTP/HTTPS health endpoint",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(targetURL) == "" {
				return fmt.Errorf("%w: --url is required", config.ErrInvalidConfig)
			}
			probeCtx, cancel := context.WithTimeout(cmd.Context(), healthcheckTimeout)
			defer cancel()

			req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, targetURL, http.NoBody)
			if err != nil {
				return fmt.Errorf("build healthcheck request: %w", err)
			}
			client := &http.Client{Timeout: healthcheckTimeout}
			resp, err := client.Do(req)
			if err != nil {
				return fmt.Errorf("healthcheck request failed: %w", err)
			}
			defer func() { _ = resp.Body.Close() }()
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, config.DefaultMaxBodyBytes))

			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("%w: HTTP %d", errUnhealthy, resp.StatusCode)
			}
			logger.InfoContext(cmd.Context(), "healthcheck ok", "status", resp.StatusCode)
			return nil
		},
	}
	cmd.Flags().StringVar(&targetURL, "url", "https://127.0.0.1:8443/healthz", "Health endpoint URL to probe")
	return cmd
}

func newMigrateCommand(logger *slog.Logger, cfgPath *string) *cobra.Command {
	migrateCmd := &cobra.Command{
		Use:   "migrate",
		Short: "Full-schema online MSSQL to SQLite migration and cutover commands",
	}
	var backupOut string
	backupCmd := &cobra.Command{
		Use:   "backup",
		Short: "Create a consistent hot SQLite backup via VACUUM INTO",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load(*cfgPath)
			if err != nil {
				return fmt.Errorf("load config: %w", err)
			}
			dst, err := db.OpenSQLite(cmd.Context(), cfg.Storage.SQLite)
			if err != nil {
				return fmt.Errorf("open sqlite for backup: %w", err)
			}
			defer func() { _ = dst.Close() }()
			if err := db.HotBackup(cmd.Context(), dst, backupOut); err != nil {
				return fmt.Errorf("hot backup: %w", err)
			}
			logger.InfoContext(cmd.Context(), "sqlite backup created", "path", backupOut)
			return nil
		},
	}
	backupCmd.Flags().StringVar(&backupOut, "out", "", "Destination path for SQLite hot backup")

	migrateCmd.AddCommand(
		newMigrateStepCommand(logger, cfgPath, "init", "Introspect MSSQL schema and initialize local SQLite database"),
		newMigrateStepCommand(logger, cfgPath, "sync", "Run resumable bulk copy and incremental delta synchronization"),
		newMigrateStepCommand(logger, cfgPath, "verify", "Verify row counts and streaming SHA-256 checksums across all tables"),
		newMigrateStepCommand(logger, cfgPath, "cutover", "Drain traffic, run final sync/verify, backup, and switch to sqlite mode"),
		newMigrateOptimizeCommand(logger),
		backupCmd,
	)
	return migrateCmd
}

func newMigrateOptimizeCommand(logger *slog.Logger) *cobra.Command {
	var legacyPath, outPath string
	cmd := &cobra.Command{
		Use:   "optimize",
		Short: "Transform a Tier-1 legacy-mirror SQLite DB into a Tier-2 optimized native kintai SQLite DB",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(legacyPath) == "" || strings.TrimSpace(outPath) == "" {
				return fmt.Errorf("%w: --legacy and --out are required", config.ErrInvalidConfig)
			}
			src, err := db.OpenSQLite(cmd.Context(), config.SQLiteConfig{Path: legacyPath})
			if err != nil {
				return fmt.Errorf("open legacy sqlite: %w", err)
			}
			defer func() { _ = src.Close() }()
			dst, err := db.OpenSQLite(cmd.Context(), config.SQLiteConfig{Path: outPath})
			if err != nil {
				return fmt.Errorf("open native sqlite: %w", err)
			}
			defer func() { _ = dst.Close() }()
			sum, err := migrate.TransformLegacyToNative(cmd.Context(), src, dst)
			if err != nil {
				return fmt.Errorf("optimize sqlite: %w", err)
			}
			logger.InfoContext(cmd.Context(), "native sqlite optimization complete",
				"legacy_rows", sum.TotalLegacy, "native_rows", sum.TotalNative, "pruned_rows", sum.TotalPruned)
			return nil
		},
	}
	cmd.Flags().StringVar(&legacyPath, "legacy", "", "Path to Tier-1 legacy-mirror SQLite database")
	cmd.Flags().StringVar(&outPath, "out", "", "Destination path for Tier-2 native optimized kintai SQLite database")
	return cmd
}

func newMigrateStepCommand(logger *slog.Logger, cfgPath *string, step, short string) *cobra.Command {
	var backupOut string
	cmd := &cobra.Command{
		Use:   step,
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load(*cfgPath)
			if err != nil {
				return fmt.Errorf("load config: %w", err)
			}
			src, err := db.OpenMSSQL(cmd.Context(), cfg.Storage.MSSQL, cfg.Server.DevMode)
			if err != nil {
				return fmt.Errorf("open source mssql: %w", err)
			}
			defer func() { _ = src.Close() }()
			dst, err := db.OpenSQLite(cmd.Context(), cfg.Storage.SQLite)
			if err != nil {
				return fmt.Errorf("open target sqlite: %w", err)
			}
			defer func() { _ = dst.Close() }()
			return runMigrateStep(cmd.Context(), logger, step, src, dst, backupOut)
		},
	}
	if step == "cutover" {
		cmd.Flags().StringVar(&backupOut, "backup", "", "Optional pre-cutover SQLite hot backup path")
	}
	return cmd
}

func runMigrateStep(ctx context.Context, logger *slog.Logger, step string, src, dst *db.Handle, backupOut string) error {
	tables, err := migrate.IntrospectSource(ctx, src)
	if err != nil {
		return fmt.Errorf("introspect source: %w", err)
	}
	switch step {
	case "init":
		if err := migrate.ApplySchema(ctx, dst, tables); err != nil {
			return fmt.Errorf("apply schema: %w", err)
		}
		logger.InfoContext(ctx, "migration schema initialized", "tables", len(tables))
		return nil
	case "sync":
		sum, err := migrate.SyncAll(ctx, src, dst, tables, migrate.DefaultSyncBatchSize)
		if err != nil {
			return fmt.Errorf("sync all: %w", err)
		}
		logger.InfoContext(ctx, "migration sync complete", "tables", len(sum.Tables), "rows", sum.TotalRows)
		return nil
	case "verify":
		rep, err := migrate.VerifyAll(ctx, src, dst, tables)
		if err != nil {
			return fmt.Errorf("verify all: %w", err)
		}
		logger.InfoContext(ctx, "migration verify passed", "tables", len(rep.Tables))
		return nil
	case "cutover":
		res, err := migrate.Cutover(ctx, src, dst, tables, backupOut, nil)
		if err != nil {
			return fmt.Errorf("cutover: %w", err)
		}
		logger.InfoContext(ctx, "migration cutover complete", "tables", len(res.Verify.Tables), "backup", res.BackupPath)
		return nil
	default:
		return fmt.Errorf("unknown migrate step %q: %w", step, errNotImplemented)
	}
}
