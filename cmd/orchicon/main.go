// Command orchicon is the Orchicon control plane binary.
//
// It is a single Go binary (docs/01_Architecture_Vision.md §2) that
// serves the API, runs reconcilers, the outbox relay, recovery engine,
// policy engine, and AI gateway. v0.1 ships a minimal HTTP server with
// health/version endpoints; later phases add the full surface.
//
// Subcommands:
//
//	(default)        Run the control plane (serve API + relay + reconcilers)
//	dev              Manage the full local dev stack (compose → migrate → serve)
//	version          Print version info
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	assets "github.com/beardedparrott/orchicon"
	"github.com/beardedparrott/orchicon/internal/askorchicon"
	"github.com/beardedparrott/orchicon/internal/backup"
	"github.com/beardedparrott/orchicon/internal/config"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/e2e"
	"github.com/beardedparrott/orchicon/internal/mcp"
	"github.com/beardedparrott/orchicon/internal/mcpclient"
	"github.com/beardedparrott/orchicon/internal/secretcrypto"
	"github.com/beardedparrott/orchicon/internal/server"
	"github.com/beardedparrott/orchicon/internal/telemetry"
	"github.com/beardedparrott/orchicon/internal/version"
	"github.com/beardedparrott/orchicon/internal/worktree"
)

func main() {
	// Wire the OTel slog bridge so the default-mode control plane (not just the dev subcommand) also
	// streams its structured log records into the Telemetry logs tab.
	log := slog.New(telemetry.MultiHandler(
		slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}),
		telemetry.NewOtelSlogHandler(),
	))

	// Subcommand dispatch. If the first arg matches a known subcommand,
	// dispatch to it; otherwise run the control plane (default).
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "serve":
			os.Exit(runServe(os.Args[2:]))
		case "host-services":
			os.Exit(runHostServices(os.Args[2:]))
		case "mcp":
			os.Exit(runMCP(context.Background(), os.Args[2:], log))
		case "mcp-proxy":
			os.Exit(runMCPProxy(context.Background(), os.Args[2:]))
		case "mcp-gateway":
			os.Exit(runMCPGateway(context.Background()))
		case "db":
			os.Exit(runDB(os.Args[2:], log))
		case "backfill-pr":
			os.Exit(runBackfillPR(os.Args[2:], log))
		case "prune-executions":
			os.Exit(runPruneExecutions(os.Args[2:], log))
		case "claude-hook":
			os.Exit(runClaudeHook(os.Stdin, os.Stdout))
		case "run-context":
			os.Exit(runRunContext(os.Args[2:], log))
		case "secret":
			// `orchicon secret get <NAME>` — the worker's fetch-on-demand credential door. See secret.go
			// for why this is a command and not an environment variable.
			os.Exit(runSecret(os.Args[2:], os.Stdout, os.Stderr))
		case "runtime-daemon":
			os.Exit(exitOnErr(runRuntimeDaemon(os.Args[2:], log)))
		case "runtime-supervisor":
			os.Exit(exitOnErr(runRuntimeSupervisor(os.Args[2:], log)))
		case "runtime-client":
			os.Exit(exitOnErr(runRuntimeClient(os.Args[2:], log)))
		case "uninstall":
			// Takes the instance state off this machine: stops everything, removes the binaries and the
			// generated config, and KEEPS the data unless --purge.
			os.Exit(exitOnErr(runUninstall(os.Args[2:], os.Stdout)))
		case "install":
			os.Exit(exitOnErr(runInstall(os.Args[2:], log)))
		case "start":
			// The one-verb lifeline: services then plane, composed from the primitives below.
			os.Exit(exitOnErr(runStart(os.Args[2:], log)))
		case "stop":
			// The mirror of start: plane then services. Both halves are idempotent.
			os.Exit(exitOnErr(runStop(os.Args[2:])))
		case "restart":
			os.Exit(exitOnErr(runRestart(os.Args[2:], log)))
		case "plane":
			// THE shared local plane-control mechanism (internal/planecontrol): status | start | stop | restart.
			// Local process invocation only — no lifecycle RPC exists, and none is added here.
			os.Exit(exitOnErr(runPlane(os.Args[2:])))
		case "services":
			os.Exit(runServices(os.Args[2:]))
		case "version", "--version", "-v":
			fmt.Println(version.Current().String())
			return
		case "status":
			os.Exit(exitOnErr(runStatus(os.Args[2:])))
		case "logs":
			os.Exit(exitOnErr(runLogs(os.Args[2:])))
		case "notices":
			os.Exit(runNotices(os.Args[2:]))
		case "tls":
			os.Exit(exitOnErr(runTLS(os.Args[2:], os.Stdout)))
		case "e2e":
			// AN INTERRUPT IS NOT A FAILURE. Ctrl-C cancels the run's context so its cleanup can fire,
			// which surfaces as context.Canceled — reporting that as an error buries the fact that the
			// run stopped on purpose and cleaned up.
			if err := e2e.Run(os.Args[2:]); err != nil {
				if errors.Is(err, context.Canceled) {
					fmt.Println("interrupted")
					os.Exit(130)
				}
				os.Exit(exitOnErr(err))
			}
			// THE SUBCOMMAND MUST EXIT HERE. Falling through runs the control plane, and a harness that
			// finishes successfully then tries to BIND :8091 — which fails with "address already in use"
			// and reports a successful run as an error.
			os.Exit(0)
		case "--help", "-h":
			printHelp()
			return
		default:
			fmt.Fprintf(os.Stderr, "unknown subcommand: %s\n", os.Args[1])
			printHelp()
			os.Exit(1)
		}
	}

	// BARE `orchicon` IS NOW A LIFECYCLE COMMAND, NOT A PLANE.
	fmt.Fprintln(os.Stderr, "orchicon is a control-plane BINARY; it does not run the plane in your terminal.")
	fmt.Fprintln(os.Stderr, "")
	fmt.Fprintln(os.Stderr, "  orchicon start [instance]    start the services and the plane, in the background")
	fmt.Fprintln(os.Stderr, "  orchicon stop [instance]     stop the plane and the services")
	fmt.Fprintln(os.Stderr, "  orchicon status [instance]   is it up, and where")
	fmt.Fprintln(os.Stderr, "  orchicon install [instance]  set this machine up for the first time")
	fmt.Fprintln(os.Stderr, "")
	fmt.Fprintln(os.Stderr, "  To watch the logs of a running plane:")
	fmt.Fprintln(os.Stderr, "    orchicon logs dev")
	fmt.Fprintln(os.Stderr, "")
	fmt.Fprintln(os.Stderr, "  To run the plane in the foreground (for debugging):")
	fmt.Fprintln(os.Stderr, "    orchicon serve")
	fmt.Fprintln(os.Stderr, "")
	log.Info("orchicon control plane", "version", version.Current().String())

	cfg := config.Default()
	if err := cfg.Validate(); err != nil {
		log.Error("invalid configuration", "error", err)
		os.Exit(1)
	}

	// Platform-dependent stop signals: SIGINT+SIGTERM on Unix, os.Interrupt on Windows (signals_*.go).
	ctx, cancel := signal.NotifyContext(context.Background(), shutdownSignals()...)
	defer cancel()

	// MIGRATE HERE TOO.
	if !migrateOnBoot(ctx, cfg, log) {
		os.Exit(1)
	}

	srv, err := server.New(cfg, log, nil)
	if err != nil {
		log.Error("failed to construct server", "error", err)
		os.Exit(1)
	}
	if err := srv.Run(ctx); err != nil {
		log.Error("server exited with error", "error", err)
		os.Exit(1)
	}
	log.Info("orchicon stopped")
}

func runDB(args []string, log *slog.Logger) int {
	if len(args) == 0 {
		fmt.Fprintf(os.Stderr, "Usage: orchicon db <backup|restore|list|prune>\n")
		return 1
	}

	cfg := config.Default()
	if err := cfg.Validate(); err != nil {
		log.Error("invalid config", "error", err)
		return 1
	}

	dir, err := backup.DefaultDir()
	if err != nil {
		log.Error("backup directory", "error", err)
		return 1
	}

	ctx := context.Background()

	switch args[0] {
	case "backup":
		info, err := backup.Create(ctx, cfg.PostgresDSN, dir)
		if err != nil {
			log.Error("backup failed", "error", err)
			return 1
		}
		fmt.Printf("Created: %s (%d bytes)\n", info.Name, info.SizeBytes)
		return 0

	case "restore":
		if len(args) < 2 {
			fmt.Fprintf(os.Stderr, "Usage: orchicon db restore <backup-name>\n")
			fmt.Fprintf(os.Stderr, "Use \"orchicon db list\" to see available backups.\n")
			return 1
		}
		path := args[1]
		if !strings.Contains(path, string(filepath.Separator)) {
			path = filepath.Join(dir, path)
		}
		if err := backup.Restore(ctx, cfg.PostgresDSN, path); err != nil {
			log.Error("restore failed", "error", err)
			return 1
		}
		fmt.Println("Restore complete.")
		return 0

	case "list":
		backups, err := backup.List(dir)
		if err != nil {
			log.Error("list backups", "error", err)
			return 1
		}
		if len(backups) == 0 {
			fmt.Println("No backups found.")
			return 0
		}
		for _, b := range backups {
			age := time.Since(b.CreatedAt).Truncate(time.Second)
			sz := b.SizeBytes
			var unit string
			switch {
			case sz > 1<<30:
				sz /= 1 << 30
				unit = "GB"
			case sz > 1<<20:
				sz /= 1 << 20
				unit = "MB"
			case sz > 1<<10:
				sz /= 1 << 10
				unit = "KB"
			default:
				unit = "B"
			}
			fmt.Printf("%-40s %4d %-2s  %s ago\n", b.Name, sz, unit, age)
		}
		return 0

	case "prune":
		if len(args) < 2 {
			fmt.Fprintf(os.Stderr, "Usage: orchicon db prune <days>\n")
			return 1
		}
		var days int
		if _, err := fmt.Sscanf(args[1], "%d", &days); err != nil || days < 1 {
			fmt.Fprintf(os.Stderr, "days must be a positive integer\n")
			return 1
		}
		removed, err := backup.Prune(dir, days)
		if err != nil {
			log.Error("prune failed", "error", err)
			return 1
		}
		fmt.Printf("Pruned %d backup(s) older than %d day(s).\n", removed, days)
		return 0

	default:
		fmt.Fprintf(os.Stderr, "unknown db subcommand: %s\n", args[0])
		fmt.Fprintf(os.Stderr, "Usage: orchicon db <backup|restore|list|prune>\n")
		return 1
	}
}

// runNotices prints the embedded third-party license + notice text shipped
// in the binary (Apache-2.0 attribution for vendored libraries).
func runNotices(args []string) int {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Println("Usage: orchicon notices")
		return 0
	}
	entries, err := assets.ThirdPartyFS.ReadDir("third_party/oidc")
	if err != nil {
		fmt.Fprintf(os.Stderr, "notices: %v\n", err)
		return 1
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		data, err := assets.ThirdPartyFS.ReadFile("third_party/oidc/" + e.Name())
		if err != nil {
			fmt.Fprintf(os.Stderr, "notices: read %s: %v\n", e.Name(), err)
			return 1
		}
		fmt.Printf("=== %s ===\n\n%s\n\n", e.Name(), data)
	}
	return 0
}

// exitOnErr turns an error into a process exit code (1 on error, 0 nil).
// Used by the runtime subcommands, which return error values.
func exitOnErr(err error) int {
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

func printHelp() {
	bin := filepath.Base(os.Args[0])

	// THE ROWS ARE DATA, AND THE COMMAND COLUMN IS MEASURED FROM THEM.
	type row struct {
		section string // non-empty starts a new section
		cmd     string
		desc    []string
	}

	rows := []row{
		{section: "Setting up and driving an instance:"},
		{cmd: bin + " install", desc: []string{
			"Set up this machine: resolve the host ports and binaries, start Postgres + NATS",
			"as host processes, then start the plane. No container is created and no image is",
			"pulled — runtime images are optional and fetched later, per project, on demand.",
			"IDEMPOTENT — re-running converges an existing instance and upgrades a superseded",
			"plane. It does NOT restart a plane that is already healthy on the installed binary,",
			"which is why it is not the way to pick up an environment change."}},
		{cmd: bin + " uninstall [instance] [--purge]", desc: []string{
			"Take this instance OFF the machine: stop everything it runs, then remove the",
			"services, their downloaded binaries and the generated config.",
			"Your DATA is kept — the database cluster, the attachments and the secrets key —",
			"so a later install of the same instance reuses it. --purge destroys the data too,",
			"IRREVERSIBLY (it is the only path that removes the cluster or the secrets key)."}},
		{cmd: bin + " status [instance]", desc: []string{
			"Report whether the instance is up: the plane, the services, where the logs are",
			"and where the web UI is. Also names the start and stop commands."}},
		{cmd: bin + " tls <install|uninstall|status|path>", desc: []string{
			"Manage the per-user local Root CA, localhost leaf certificate, and OS/browser",
			"trust store registration so local browsers use HTTP/2 over HTTPS cleanly."}},
		{cmd: bin + " logs [instance]", desc: []string{
			"Print the plane's recent log lines and then follow it, the way `tail -f` does.",
			"The path is also printed by `status` and by `start`."}},
		{cmd: bin + " e2e [flags]", desc: []string{
			"Exercise Ask in both modes across every adapter, build an eight-task epic pinned to",
			"Quick Work (local + runtime across up to 4 adapters), launch it (with -launch) and report.",
			"Uses your `orch` profile for the plane and credential, so an INSTALLED copy needs no Makefile or Go toolchain.",
			"-local-only skips runtime-mode tasks (no container engine); -cleanup removes created artifacts."}},
		{cmd: bin + " restart", desc: []string{
			"Restart the instance so its components re-read their environment.",
			"Use this after installing an adapter CLI or changing PATH: a plane inherits its",
			"environment when it STARTS, so `install` alone will not refresh it."}},
		{cmd: bin + " start [instance]", desc: []string{
			"Start an INSTALLED instance: its services (Postgres + NATS), then its plane.",
			"Idempotent, and it never installs — use `install` for a machine with nothing on it.",
			"This is the verb for `serve --start`, which does NOT exist."}},
		{cmd: bin + " stop [instance]", desc: []string{
			"Stop an instance: its plane, then its services. Idempotent, so running it on a",
			"stopped instance is a successful no-op."}},
		{cmd: bin + " plane", desc: []string{
			"status | start | stop | restart one instance's plane (the same local mechanism the",
			"TUI and the desktop app call; `scripts/orchicon.sh` delegates to it too)."}},
		{cmd: bin + " services", desc: []string{
			"Start/stop this instance's Postgres + NATS on the HOST (no container engine needed).",
			"services up | down | status — the local backend `make run` and `make migrate` use.",
			"up is idempotent; down verifies the ports came free, and stops this instance's own",
			"container-era container if one still holds them. `down --force` also terminates this",
			"instance's own leftover processes — never a process it does not own."}},
		{cmd: bin + " version", desc: []string{"Print version info"}},
		{cmd: bin + " notices", desc: []string{"Print third-party license + notice text"}},

		{section: "Running the control plane directly:"},
		{cmd: bin, desc: []string{"Run the control plane (API + relay + reconcilers)"}},
		{cmd: bin + " serve", desc: []string{"Run the control plane with embedded frontend (headless)"}},
		{cmd: bin + " serve --detach", desc: []string{"Fork the server into the background (PID file + /healthz)"}},
		{cmd: bin + " serve --status", desc: []string{
			"Report the same thing as `plane status`: the instance, its residency, the plane PID, the",
			"serving binary and whether it has been superseded, plus health. One surface, two spellings."}},
		{cmd: bin + " serve --stop", desc: []string{"Stop a detached server"}},

		{section: "Operating an instance:"},
		{cmd: bin + " db", desc: []string{"Database snapshots: backup | list | restore | prune"}},
		{cmd: bin + " backfill-pr", desc: []string{"Backfill real PR URLs for completed git-backed runs"}},
		{cmd: bin + " prune-executions", desc: []string{"Report (or with --apply, delete) executions older than the newest N"}},
		{cmd: bin + " run-context", desc: []string{"Print a run's .orchicon archive (steps/summary) for context-by-reference"}},
		{cmd: bin + " secret get", desc: []string{"Print a tenant secret by name (audited; the fallback for a secret not attached to the work item)"}},

		{section: "Integration helpers (invoked by the runtime, not usually by hand):"},
		{cmd: bin + " mcp", desc: []string{"Run the MCP stdio server (for opencode tool integration)"}},
		{cmd: bin + " mcp-proxy", desc: []string{"Proxy a stdio MCP server and deduplicate duplicate tool names in tools/list"}},
		{cmd: bin + " mcp-gateway", desc: []string{"Serve many MCP servers (from " + mcpclient.GatewayEnv + ") behind four lazy tools, for agy's eager-tool cap"}},
		{cmd: bin + " claude-hook", desc: []string{"Run the PreToolUse permission hook for a claude worker session"}},

		// INTERNAL COMMANDS ARE LISTED TOO.
		{section: "Internal (started by the installer and the daemon; not for hand use):"},
		{cmd: bin + " runtime-daemon", desc: []string{"Run the runtime daemon (owns the container engine)"}},
		{cmd: bin + " runtime-supervisor", desc: []string{"Run a workflow container's supervisor"}},
		{cmd: bin + " host-services", desc: []string{"Supervise this instance's Postgres, NATS and telemetry as host processes", "(started by install/start; there is no container to run them in)"}},
		{cmd: bin + " runtime-client", desc: []string{"Talk to the runtime daemon over its socket"}},
	}

	width := 0
	for _, r := range rows {
		if len(r.cmd) > width {
			width = len(r.cmd)
		}
	}
	col := width + 2

	var b strings.Builder
	fmt.Fprintf(&b, "%s %s — Orchicon control plane\n", bin, version.Current().Tag)
	for _, r := range rows {
		if r.section != "" {
			fmt.Fprintf(&b, "\n%s\n", r.section)
			continue
		}
		fmt.Fprintf(&b, "  %-*s%s\n", col, r.cmd, r.desc[0])
		for _, extra := range r.desc[1:] {
			fmt.Fprintf(&b, "  %-*s%s\n", col, "", extra)
		}
	}

	fmt.Fprintf(&b, "\nAlmost every command acts on ONE instance (default: dev). Name it as a positional\n"+
		"(orchicon stop prod) or with --instance (orchicon stop --instance prod); ORCHICON_INSTANCE\n"+
		"is the fallback when neither is given.\n")
	fmt.Fprintf(&b, "\nThe binary embeds the service configs, migrations, and the frontend bundle, and it IS\n"+
		"the whole product: `%s install` puts the plane and its services on this host as\n"+
		"ordinary processes. There is no image to run and no engine to install; the only\n"+
		"container Orchicon uses is a workflow's runtime container, opt-in per project.\n", bin)

	fmt.Print(b.String())
}

// mcpStderrLogger is the logger a stdio MCP server must use: JSON on STDERR.
func mcpStderrLogger() *slog.Logger {
	return mcpLogger(os.Stderr)
}

// mcpLogger takes the writer rather than naming stderr, so the format can be asserted in a test
// without redirecting the real os.Stderr out from under the test runner.
func mcpLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo}))
}

func runMCPProxy(ctx context.Context, args []string) int {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: orchicon mcp-proxy -- <command> [args...]")
		return 2
	}
	sigCtx, cancel := signal.NotifyContext(ctx, os.Interrupt)
	defer cancel()
	if err := mcpclient.RunStdioDedupeProxy(sigCtx, args, os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "mcp-proxy: %v\n", err)
		return 1
	}
	return 0
}

func runMCPGateway(ctx context.Context) int {
	log := mcpStderrLogger()
	specs, err := mcpclient.DecodeGatewayServers(os.Getenv(mcpclient.GatewayEnv))
	if err != nil {
		fmt.Fprintf(os.Stderr, "mcp-gateway: %v\n", err)
		return 2
	}
	sigCtx, cancel := signal.NotifyContext(ctx, os.Interrupt)
	defer cancel()
	if err := mcpclient.RunGateway(sigCtx, specs, log); err != nil {
		fmt.Fprintf(os.Stderr, "mcp-gateway: %v\n", err)
		return 1
	}
	return 0
}

func runMCP(ctx context.Context, args []string, log *slog.Logger) int {
	// IT AFFECTED BOTH PLATFORMS AND BOTH CARD KINDS because the corrupted channel is the ONLY way this
	// sidecar is reached.
	log = mcpStderrLogger()
	slog.SetDefault(log)

	// Worktree-only mode: a worker's composite file tools (batch_read / batch_grep / batch_write) run
	// against a base directory and need no Postgres or valid plane config.
	if wd := os.Getenv("ORCHICON_MCP_WORKTREE_DIR"); wd != "" {
		pr := os.Getenv("ORCHICON_MCP_PROJECT_DIR")
		// SAY SO WHEN THE PROJECT DIR IS UNUSABLE, BY NAME.
		if pr != "" && !filepath.IsAbs(pr) {
			log.Warn("mcp sidecar: ORCHICON_MCP_PROJECT_DIR is NOT absolute — the run-state todo channel is disabled rather than creating .orchicon relative to the working directory",
				"project_dir", pr, "worktree", wd)
		}
		// The run-state dir is where the todo snapshot the PLANE reads is written.
		runState := worktree.RunStateDir(pr, os.Getenv("ORCHICON_MCP_WORKFLOW_RUN_ID"))
		reg := mcp.NewWorktreeRegistry(wd, pr, runState)
		// ORCHICON_MCP_TODOS_ONLY=1: the agent has its own file tools (agy), so expose ONLY
		// todowrite/todoread rather than duplicating read/write/edit.
		if os.Getenv("ORCHICON_MCP_TODOS_ONLY") == "1" {
			reg = mcp.NewTodosOnlyRegistry(wd, pr, runState)
		}
		mcpSrv := mcp.New(log, nil, reg)
		log.Info("mcp server started (worktree tools, stdio transport)",
			"worktree", wd, "project", pr, "run_state", runState)
		if err := mcpSrv.Run(ctx); err != nil {
			log.Error("mcp server", "error", err)
			return 1
		}
		return 0
	}

	// Plane-channel mode: the `orchicon-plane` MCP sidecar (role-bound worker executions) talks to the
	// REAL instance's Connect API with a short-lived, role-scoped credential — no Postgres, no sandbox.
	if url := os.Getenv("ORCHICON_PLANE_URL"); url != "" && os.Getenv("ORCHICON_PLANE_TOKEN") != "" {
		mcpSrv := mcp.New(log, nil, mcp.NewPlaneRegistry(url, os.Getenv("ORCHICON_PLANE_TOKEN"), log))
		log.Info("mcp server started (plane channel, stdio transport)", "url", url)
		if err := mcpSrv.Run(ctx); err != nil {
			log.Error("mcp server", "error", err)
			return 1
		}
		return 0
	}

	cfg := config.Default()
	if err := cfg.Validate(); err != nil {
		log.Error("invalid configuration", "error", err)
		return 1
	}

	// Secrets KEK for the MCP surface's secret tools: explicit override wins, else the per-instance
	// data-dir key (load-or-create on first boot) — same resolution as the control plane.
	secretsKEK, kekErr := secretcrypto.ResolveKEK(cfg.SecretsKEK, cfg.DataDir)
	if kekErr != nil {
		log.Warn("secrets KEK unavailable (secret tools disabled)", "error", kekErr)
	}

	pool, err := db.Open(ctx, cfg.PostgresDSN)
	if err != nil {
		log.Error("db open", "error", err)
		return 1
	}
	defer pool.Close()

	toolReg := askorchicon.NewToolRegistry(pool, log, secretsKEK)
	// The sidecar never builds an askorchicon.Service, so the service-scoped Ask tools (e.g.
	// list_adapter_kinds, advertised in the Ask prompt) have to be added here or they are invisible to
	// external-adapter Ask sessions running over `orchicon mcp`.
	askorchicon.RegisterSidecarTools(toolReg)
	mcpSrv := mcp.New(log, pool, mcp.NewAskOrchiconRegistry(toolReg))

	log.Info("mcp server started (stdio transport)")
	if err := mcpSrv.Run(ctx); err != nil {
		log.Error("mcp server", "error", err)
		return 1
	}
	return 0
}
