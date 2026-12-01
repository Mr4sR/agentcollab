package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"agentcollab/internal/agent"
	"agentcollab/internal/app"
	"agentcollab/internal/audit"
	"agentcollab/internal/auth"
	"agentcollab/internal/config"
	"agentcollab/internal/database"
	"agentcollab/internal/event"
	"agentcollab/internal/mcpserver"
	"agentcollab/internal/setup"
	"agentcollab/internal/workspace"

	"github.com/google/uuid"
	"golang.org/x/term"
)

// runSetupCLI performs a headless installation. Passwords are read from a
// prompt without echo or from AC_SETUP_ADMIN_PASSWORD, never from argv, so they
// do not land in shell history.
func runSetupCLI(args []string) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "configuration error:", err)
		return 1
	}
	log := newLogger(cfg.LogLevel)
	ctx := context.Background()

	if len(args) > 0 && args[0] == "status" {
		return printSetupStatus(ctx, cfg)
	}
	fmt.Println("AgentCollab headless installation")
	fmt.Println("---------------------------------")

	dbURL := cfg.DatabaseURL
	redisURL := cfg.RedisURL
	reader := bufio.NewReader(os.Stdin)
	if dbURL == "" {
		fmt.Print("PostgreSQL URL: ")
		line, _ := reader.ReadString('\n')
		dbURL = strings.TrimSpace(line)
	}
	fmt.Print("Test connections? [Y/n]: ")
	line, _ := reader.ReadString('\n')
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "n") {
		probe := app.ProbeDependencies(ctx, dbURL, redisURL)
		for k, v := range probe {
			fmt.Printf("  %-10s %s\n", k+":", v)
		}
	}
	if err := app.MigrateOnly(ctx, dbURL, log); err != nil {
		fmt.Fprintln(os.Stderr, "migration failed:", err)
		return 1
	}

	db, err := database.Open(ctx, dbURL, log)
	if err != nil {
		fmt.Fprintln(os.Stderr, "database error:", err)
		return 1
	}
	defer db.Close()
	auditWriter := audit.New(db.Pool, log)
	wsSvc := workspace.New(db.Pool)
	authSvc := auth.NewService(db.Pool, nil, cfg.SessionTTL, cfg.RememberTTL)
	setupSvc := setup.New(db.Pool, authSvc, wsSvc, auditWriter, cfg, log)

	status, err := setupSvc.Status(ctx, "")
	if err != nil {
		fmt.Fprintln(os.Stderr, "status error:", err)
		return 1
	}
	if status.Installed {
		fmt.Println("AgentCollab is already installed. Use the web UI to log in.")
		return 0
	}

	in := setup.CompleteInput{}
	in.AdminFullName = prompt(reader, "Administrator full name", "")
	in.AdminEmail = prompt(reader, "Administrator email", "")
	in.AdminUsername = prompt(reader, "Administrator username", "")
	for {
		pw, err := readPassword("Administrator password (min 12 chars): ")
		if err != nil {
			fmt.Fprintln(os.Stderr, "cannot read password:", err)
			return 1
		}
		again, err := readPassword("Confirm password: ")
		if err != nil {
			fmt.Fprintln(os.Stderr, "cannot read password:", err)
			return 1
		}
		if pw != again {
			fmt.Println("Passwords do not match, try again.")
			continue
		}
		if len(pw) < 12 {
			fmt.Println("Password must be at least 12 characters.")
			continue
		}
		in.AdminPassword = pw
		break
	}
	in.OrgName = prompt(reader, "Organization name", "AgentCollab")
	in.OrgSlug = prompt(reader, "Organization slug", workspace.Slugify(in.OrgName))
	in.Timezone = prompt(reader, "Timezone", "UTC")
	in.WorkspaceName = prompt(reader, "First workspace name", "Default Workspace")
	in.AppName = "AgentCollab"
	in.PublicURL = cfg.PublicURL
	in.LockTTLSeconds = int(cfg.DefaultLockTTL.Seconds())
	in.SessionHours = int(cfg.SessionTTL.Hours())
	in.Registration = "invite_only"

	owner, err := setupSvc.Begin(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "setup lock error:", err)
		return 1
	}
	res, err := setupSvc.Complete(ctx, owner, in)
	if err != nil {
		fmt.Fprintln(os.Stderr, "installation failed:", err)
		return 1
	}
	fmt.Println()
	fmt.Println("Installation complete.")
	fmt.Println("  Administrator:", res.AdminEmail)
	fmt.Println("  Organization: ", res.OrgID)
	fmt.Println("  Workspace:    ", res.WorkspaceID)
	fmt.Println("  MCP endpoint: ", res.MCPEndpoint)
	fmt.Println("Log in at", strings.TrimRight(cfg.PublicURL, "/")+"/login")
	return 0
}

// printSetupStatus reports installation state and dependency health.
func printSetupStatus(ctx context.Context, cfg config.Config) int {
	log := newLogger(cfg.LogLevel)
	if cfg.DatabaseURL == "" {
		fmt.Println("installed: no (database not configured)")
		return 0
	}
	db, err := database.Open(ctx, cfg.DatabaseURL, log)
	if err != nil {
		fmt.Println("database: unreachable:", err)
		return 1
	}
	defer db.Close()
	auditWriter := audit.New(db.Pool, log)
	svc := setup.New(db.Pool, auth.NewService(db.Pool, nil, cfg.SessionTTL, cfg.RememberTTL),
		workspace.New(db.Pool), auditWriter, cfg, log)
	st, err := svc.Status(ctx, "")
	if err != nil {
		fmt.Println("status: error:", err)
		return 1
	}
	fmt.Printf("installed: %v\n", st.Installed)
	if st.CompletedAt != nil {
		fmt.Printf("completed_at: %s\n", st.CompletedAt.Format(time.RFC3339))
	}
	applied, pending, err := db.MigrationStatus(ctx)
	if err == nil {
		fmt.Printf("migrations: %d applied, %d pending\n", len(applied), len(pending))
	}
	probe := app.ProbeDependencies(ctx, cfg.DatabaseURL, cfg.RedisURL)
	fmt.Println("database:", probe["database"])
	fmt.Println("redis:   ", probe["redis"])
	return 0
}

// runMigrateCLI applies pending migrations without starting HTTP. The server
// already migrates on start; this exists for deploy pipelines that want a
// separate, observable migration step.
func runMigrateCLI() int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "configuration error:", err)
		return 1
	}
	if cfg.DatabaseURL == "" {
		fmt.Fprintln(os.Stderr, "AC_DATABASE_URL is not set")
		return 1
	}
	log := newLogger(cfg.LogLevel)
	ctx := context.Background()
	if err := app.MigrateOnly(ctx, cfg.DatabaseURL, log); err != nil {
		fmt.Fprintln(os.Stderr, "migration failed:", err)
		return 1
	}
	db, err := database.Open(ctx, cfg.DatabaseURL, log)
	if err != nil {
		fmt.Fprintln(os.Stderr, "database error:", err)
		return 1
	}
	defer db.Close()
	applied, pending, err := db.MigrationStatus(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "status error:", err)
		return 1
	}
	fmt.Printf("migrations: %d applied, %d pending\n", len(applied), len(pending))
	return 0
}

// runMCPCLI runs the stdio MCP bridge for local clients.
func runMCPCLI(args []string) int {
	if len(args) == 0 || args[0] != "stdio" {
		fmt.Fprintln(os.Stderr, "usage: agentcollab mcp stdio")
		return 2
	}
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	log := newLogger(cfg.LogLevel)
	ctx := context.Background()
	db, err := database.Open(ctx, cfg.DatabaseURL, log)
	if err != nil {
		fmt.Fprintln(os.Stderr, "database error:", err)
		return 1
	}
	defer db.Close()
	bus := event.NewBus(db.Pool, nil, log)
	srv := mcpserver.New(mcpserver.Deps{
		Log: log, Auth: auth.NewService(db.Pool, nil, cfg.SessionTTL, cfg.RememberTTL),
		Workspace: workspace.New(db.Pool), Agents: agent.New(db.Pool, bus), Version: setup.Version,
	})
	key := os.Getenv("AC_AGENT_API_KEY")
	if key == "" {
		fmt.Fprintln(os.Stderr, "AC_AGENT_API_KEY is required for stdio MCP sessions")
		return 1
	}
	if err := srv.ServeStdio(ctx, key); err != nil {
		fmt.Fprintln(os.Stderr, "mcp session error:", err)
		return 1
	}
	_ = uuid.Nil
	return 0
}

// runStatusCLI prints installation and dependency status.
func runStatusCLI() int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "configuration error:", err)
		return 1
	}
	return printSetupStatus(context.Background(), cfg)
}

func prompt(r *bufio.Reader, label, def string) string {
	if def != "" {
		fmt.Printf("%s [%s]: ", label, def)
	} else {
		fmt.Printf("%s: ", label)
	}
	line, _ := r.ReadString('\n')
	line = strings.TrimSpace(line)
	if line == "" {
		return def
	}
	return line
}

// readPassword reads a password without echo when stdin is a terminal.
func readPassword(label string) (string, error) {
	fmt.Print(label)
	if term.IsTerminal(int(os.Stdin.Fd())) {
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Println()
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	// Non-interactive: read one line. The caller must not pass passwords via
	// argv for the same reason.
	r := bufio.NewReader(os.Stdin)
	line, err := r.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	fmt.Println()
	return strings.TrimSpace(line), nil
}
