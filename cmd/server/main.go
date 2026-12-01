// Command agentcollab runs the AgentCollab server, the installation CLI and the
// stdio MCP bridge.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"agentcollab/internal/app"
	"agentcollab/internal/config"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "setup":
			os.Exit(runSetupCLI(os.Args[2:]))
		case "status":
			os.Exit(runStatusCLI())
		case "mcp":
			os.Exit(runMCPCLI(os.Args[2:]))
		case "migrate":
			os.Exit(runMigrateCLI())
		case "version", "--version", "-v":
			fmt.Println("agentcollab 1.0.0")
			return
		case "serve":
			// fall through to server
		default:
			fmt.Fprintf(os.Stderr, "unknown command %q\nusage: agentcollab [serve|setup|status|migrate|mcp stdio|version]\n", os.Args[1])
			os.Exit(2)
		}
	}
	if err := runServer(); err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

func newLogger(level string) *slog.Logger {
	var lvl slog.Level
	switch level {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	h := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl})
	return slog.New(h)
}

func runServer() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := newLogger(cfg.LogLevel)
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The wizard needs a reachable server before the database is configured, so
	// a missing database is not fatal here: the app starts in setup mode and the
	// status endpoint reports it.
	a, appErr := app.New(ctx, cfg, log)
	if appErr != nil {
		if !isSetupError(appErr) {
			return appErr
		}
		log.Warn("starting in installation mode", "reason", appErr.Error())
		return runSetupMode(ctx, cfg, log)
	}
	defer a.Close()
	a.Run(ctx)

	// Unattended installation. AC_SETUP_AUTO alone is enough: the installer
	// generates an administrator password when none is supplied.
	if cfg.AutoSetup {
		res, err := a.Setup.AutoInstall(ctx)
		switch {
		case err != nil:
			log.Warn("automatic setup skipped", "err", err)
		default:
			log.Info("automatic installation completed",
				"admin_username", res.AdminUsername, "admin_email", res.AdminEmail,
				"organization_id", res.OrgID, "workspace_id", res.WorkspaceID,
				"mcp_endpoint", res.MCPEndpoint)
			if res.GeneratedPassword != "" {
				// Printed once, on the boot that created the account, and also
				// written to $AC_DATA_DIR/bootstrap-credentials.json (0600).
				log.Warn("administrator credentials generated — sign in and change the password",
					"username", res.AdminUsername,
					"email", res.AdminEmail,
					"password", res.GeneratedPassword,
					"login_url", strings.TrimRight(cfg.PublicURL, "/")+"/login",
					"saved_to", filepath.Join(cfg.DataDir, "bootstrap-credentials.json"))
			}
		}
	}

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           a.HTTP,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      0, // SSE and MCP streams must not be cut
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	errCh := make(chan error, 1)
	go func() {
		log.Info("agentcollab listening", "addr", cfg.HTTPAddr, "public_url", cfg.PublicURL, "version", "1.0.0")
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	log.Info("shutting down")
	return srv.Shutdown(shutdownCtx)
}

// isSetupError reports whether the failure is a missing/unreachable database,
// which the wizard is designed to repair rather than a crash.
func isSetupError(err error) bool {
	return errors.Is(err, app.ErrNotConfigured) || app.IsDependencyError(err)
}

// runSetupMode serves the wizard with a degraded app: the status and checks
// endpoints work from environment state, and the UI explains what to fix.
func runSetupMode(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           app.SetupOnlyHandler(cfg, log),
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      30 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		log.Warn("agentcollab running in installation mode", "addr", cfg.HTTPAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}
