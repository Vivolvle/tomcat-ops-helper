// helper is the customer-side process: it loads config.json from its own
// directory, opens a reverse wss connection, and dispatches commands received
// from the operator.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"tomcat-ops-helper/internal/actions"
	"tomcat-ops-helper/internal/config"
	"tomcat-ops-helper/internal/dbop"
	"tomcat-ops-helper/internal/execshell"
	"tomcat-ops-helper/internal/protocol"
	"tomcat-ops-helper/internal/wsclient"
)

const helperVersion = "0.1.0"

func main() {
	var (
		configPath = flag.String("config", "config.json", "path to config.json")
		insecure   = flag.Bool("insecure-skip-verify", false, "skip TLS verification (test only)")
		quiet      = flag.Bool("quiet", false, "suppress non-error logs")
	)
	flag.Parse()

	if *configPath == "" {
		fatal(fmt.Errorf("config path is empty"))
	}
	abs, err := filepath.Abs(*configPath)
	if err != nil {
		fatal(fmt.Errorf("resolve config path: %w", err))
	}
	cfg, err := config.LoadHelper(abs)
	if err != nil {
		fatal(fmt.Errorf("load config: %w", err))
	}

	logger := log.New(os.Stdout, "", log.LstdFlags|log.Lmicroseconds)
	if *quiet {
		logger.SetOutput(os.Stderr)
	}
	logger.Printf("helper %s starting; server=%s", helperVersion, cfg.ServerURL)
	logStartupWarnings(logger, cfg)

	// Audit log: append JSONL entries per executed command.
	auditPath := cfg.LogFile
	if !filepath.IsAbs(auditPath) {
		auditPath = filepath.Join(filepath.Dir(abs), auditPath)
	}
	auditFile, err := os.OpenFile(auditPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		fatal(fmt.Errorf("open audit log: %w", err))
	}
	defer auditFile.Close()
	audit := func(e execshell.AuditEntry) {
		b, err := json.Marshal(e)
		if err != nil {
			return
		}
		b = append(b, '\n')
		_, _ = auditFile.Write(b)
	}

	exec := execshell.NewExecutor(cfg).WithAuditor(audit)
	registry := actions.NewRegistry(cfg, exec).WithConfigPath(abs)

	hostname, _ := os.Hostname()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Database connectors. Eagerly opened at startup; failure is logged
	// as a warning rather than fatal so the helper still serves its
	// primary purpose (Tomcat / log / exec) even when the DB is
	// unreachable. The corresponding tool simply does not show up in
	// Tools() and dispatching it returns a clear "not configured".
	// An esb/erp block with enabled:false is parsed but skipped here,
	// so the matching dbop tool does not get registered at all.
	if cfg.ESB != nil {
		if cfg.ESB.IsEnabled() {
			wireDB(ctx, logger, registry, "esb_db_operator", cfg.ESB)
		} else {
			logger.Printf("info: esb_db_operator disabled by config (esb.enabled=false); tool will not be registered")
		}
	}
	if cfg.ERP != nil {
		if cfg.ERP.IsEnabled() {
			wireDB(ctx, logger, registry, "erp_db_operator", cfg.ERP)
		} else {
			logger.Printf("info: erp_db_operator disabled by config (erp.enabled=false); tool will not be registered")
		}
	}

	// Handle Ctrl+C / task-manager kill: stop the client cleanly.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	go func() {
		s := <-sigs
		logger.Printf("helper: signal %s received, shutting down", s)
		cancel()
	}()

	// Periodic cleanup of stale upload sessions (orphaned .tmp files).
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				registry.CleanupPlatformDownloads()
				if n := registry.CleanupStaleUploads(10 * time.Minute); n > 0 {
					logger.Printf("upload cleanup: removed %d stale session(s)", n)
				}
			}
		}
	}()

	// Keep the handshake and Authorization header on the same startup credentials after reload_config.
	clientID, token := cfg.ClientID, cfg.Token
	if clientID == "" {
		clientID = "helper-" + hostname
	}
	client, err := wsclient.New(wsclient.Options{
		URL:                cfg.ServerURL,
		Token:              cfg.Token,
		InsecureSkipVerify: *insecure || cfg.InsecureSkipVerify,
		HeartbeatInterval:  cfg.HeartbeatInterval,
		HeartbeatTimeout:   cfg.HeartbeatTimeout,
		ReconnectInterval:  cfg.ReconnectInterval,
		Logger:             logger,
		Hello: func() protocol.Hello {
			return protocol.Hello{
				ClientID: clientID,
				Token:    token,
				Version:  helperVersion,
				Hostname: hostname,
				SentAt:   time.Now().UnixMilli(),
			}
		},
		PostConnect: postConnectToolList(registry),
		Handler: func(ctx context.Context, cmd protocol.Command) protocol.Result {
			return dispatch(ctx, registry, cmd)
		},
	})
	if err != nil {
		fatal(err)
	}

	// reload_config hooks. dbReloader closes and re-wires the DB
	// connectors from the swapped config (same eager-ping-but-not-fatal
	// semantics as startup); toolsChanged pushes a fresh ToolList on the
	// live connection so the server's cached tool list updates without a
	// reconnect (server handles TypeToolList frames any time).
	registry.SetDBReloader(func() {
		for _, name := range []string{"esb_db_operator", "erp_db_operator"} {
			registry.CloseDB(name)
		}
		if cfg.ESB != nil && cfg.ESB.IsEnabled() {
			wireDB(ctx, logger, registry, "esb_db_operator", cfg.ESB)
		}
		if cfg.ERP != nil && cfg.ERP.IsEnabled() {
			wireDB(ctx, logger, registry, "erp_db_operator", cfg.ERP)
		}
	})
	registry.SetToolsChanged(func() error {
		if err := client.PushToolList(toolMetas(registry)); err != nil {
			logger.Printf("warn: reload_config: tool list push failed (will re-send on next reconnect): %v", err)
			return err
		}
		return nil
	})

	if err := client.Run(ctx); err != nil && err != context.Canceled {
		fatal(err)
	}
	registry.ClosePlatformDownloads()
	logger.Printf("helper: stopped")
}

// toolMetas snapshots the registry's current tool list as wire metadata.
// Shared by PostConnect (every reconnect) and reload_config's push so
// both advertise exactly the same thing.
func toolMetas(reg *actions.Registry) []protocol.ToolMeta {
	tools := reg.Tools()
	meta := make([]protocol.ToolMeta, 0, len(tools))
	for _, t := range tools {
		meta = append(meta, protocol.ToolMeta{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: t.InputSchema,
		})
	}
	return meta
}

// postConnectToolList returns the PostConnect callback that advertises
// the tool list right after the server accepts Hello.
func postConnectToolList(reg *actions.Registry) wsclient.PostConnect {
	return func(conn interface {
		WriteJSON(v any) error
	}) error {
		return conn.WriteJSON(protocol.ToolList{Tools: toolMetas(reg)}.ToEnvelope())
	}
}

// logStartupWarnings surfaces missing/invalid configured paths right in
// the helper log. The 2026-09-15 report (todo G1③) showed the operator
// guessing for six calls why exec kept failing: cfg.tomcat_home did not
// exist and was not in allowed_dirs, which only the deep error path
// mentioned.
func logStartupWarnings(logger *log.Logger, cfg *config.HelperConfig) {
	bad := 0
	check := func(label, path string) {
		st, err := os.Stat(path)
		switch {
		case err != nil:
			bad++
			logger.Printf("warn: %s not found: %s (%v)", label, path, err)
		case !st.IsDir():
			bad++
			logger.Printf("warn: %s is not a directory: %s", label, path)
		}
	}
	check("tomcat_home", cfg.TomcatHome)
	check("jdk_home", cfg.JDKHome)
	check("log_dir", cfg.LogDir)
	for _, d := range cfg.AllowedDirs {
		check("allowed_dirs entry", d)
	}
	if bad > 0 {
		logger.Printf("warn: %d configured path(s) missing or invalid; exec calls without work_dir fall back to the first existing allowed_dirs entry", bad)
	}
}

func dispatch(ctx context.Context, reg *actions.Registry, cmd protocol.Command) protocol.Result {
	started := time.Now()
	res := protocol.Result{ID: cmd.ID}
	data, err := reg.Dispatch(ctx, cmd.Action, cmd.Params)
	if err != nil {
		res.Success = false
		res.Error = err.Error()
	} else {
		res.Success = true
		res.Data = data
	}
	res.TookMs = time.Since(started).Milliseconds()
	return res
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "helper fatal:", err)
	os.Exit(1)
}

// wireDB opens a dbop.Op for the given toolName and registers it on
// the registry. Eager ping failure is logged as a warning — the Op is
// still registered so the tool shows up in Tools(), and dispatch will
// surface the failure on the first call (with a fresh retry attempt).
func wireDB(ctx context.Context, logger *log.Logger, reg *actions.Registry, toolName string, cfg *config.DBConfig) {
	driver := cfg.Driver()
	roTag := ""
	if cfg.ForbidCmd {
		roTag = ", read-only"
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	op, err := dbop.NewSQLOp(pingCtx, cfg)
	if err != nil {
		logger.Printf("warn: %s (%s@%s:%d/%s%s): startup ping failed: %v — tool will retry on first use",
			toolName, cfg.User, cfg.Host, cfg.EffectivePort(driver), cfg.Database, roTag, err)
		// Still register the Op: it has the retry-once machinery and
		// will reconnect lazily when the operator actually uses the
		// tool. Otherwise the operator gets a confusing "not
		// configured" instead of a useful "connection refused".
		if op != nil {
			reg.WithDB(toolName, op)
		}
		return
	}
	logger.Printf("info: %s connected (%s@%s:%d/%s%s)",
		toolName, cfg.User, cfg.Host, cfg.EffectivePort(driver), cfg.Database, roTag)
	reg.WithDB(toolName, op)
}
