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
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/otuschhoff/kintai/config"
	"github.com/otuschhoff/kintai/db"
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
		newServeCommand(&cfgPath),
		newHealthcheckCommand(logger),
		newMigrateCommand(&cfgPath),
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

func newServeCommand(cfgPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "Run the kintai HTTPS web application server",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			if _, err := config.Load(*cfgPath); err != nil {
				return fmt.Errorf("load config: %w", err)
			}
			return fmt.Errorf("serve: %w", errNotImplemented)
		},
	}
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

func newMigrateCommand(cfgPath *string) *cobra.Command {
	migrateCmd := &cobra.Command{
		Use:   "migrate",
		Short: "Full-schema online MSSQL to SQLite migration and cutover commands",
	}
	for _, sub := range []struct {
		use   string
		short string
	}{
		{use: "init", short: "Introspect MSSQL schema and initialize local SQLite database"},
		{use: "sync", short: "Run resumable bulk copy and incremental delta synchronization"},
		{use: "verify", short: "Verify row counts and streaming SHA-256 checksums across all tables"},
		{use: "cutover", short: "Drain traffic, run final sync/verify, backup, and switch to sqlite mode"},
		{use: "backup", short: "Create a consistent hot SQLite backup via VACUUM INTO"},
	} {
		name := sub.use
		migrateCmd.AddCommand(&cobra.Command{
			Use:   sub.use,
			Short: sub.short,
			Args:  cobra.NoArgs,
			RunE: func(_ *cobra.Command, _ []string) error {
				if _, err := config.Load(*cfgPath); err != nil {
					return fmt.Errorf("load config: %w", err)
				}
				return fmt.Errorf("migrate %s: %w", name, errNotImplemented)
			},
		})
	}
	return migrateCmd
}
