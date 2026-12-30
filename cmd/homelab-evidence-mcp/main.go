// Command homelab-evidence-mcp starts the read-only MCP stdio server.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/mcpserver"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redactcheck"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/version"
)

func main() {
	code := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	os.Exit(code)
}

// run executes the command. Tests pass their own streams, so no test reads the
// process standard input.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("homelab-evidence-mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "path to YAML configuration file")
	showVersion := fs.Bool("version", false, "print version and exit")
	validateOnly := fs.Bool("validate", false, "load and validate config (and tokens/destinations) then exit")
	doctor := fs.Bool("doctor", false, "run bounded read-only source diagnostics then exit")
	lintOnly := fs.Bool("lint", false, "lint the config offline for risky but valid choices then exit")
	migrateOnly := fs.Bool("migrate", false, "explain and emit the current schema form of the config then exit")
	jsonOutput := fs.Bool("json", false, "use JSON output with --doctor or --lint")
	logLevel := fs.String("log-level", "info", "log level: debug, info, warn, error")
	redactTest := fs.Bool("redact-test", false, "evaluate redaction rules against sanitized cases then exit")
	redactCases := fs.String("redact-cases", "-", "redaction test cases file, or - for standard input")
	redactRules := fs.String("redact-rules", "", "redaction test rules file (JSON)")
	listTemplates := fs.Bool("list-templates", false, "list the embedded stack templates and exit")
	initName := fs.String("init", "", "write the named stack template to --output and exit")
	outputPath := fs.String("output", "", "output file for --init or --migrate")
	force := fs.Bool("force", false, "replace an existing output file with --init or --migrate")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		_, _ = fmt.Fprintln(stderr, "error: you cannot use positional arguments")
		return 2
	}
	if *showVersion {
		_, _ = fmt.Fprintln(stdout, version.Version)
		return 0
	}
	initSet := false
	outputSet := false
	fs.Visit(func(f *flag.Flag) {
		initSet = initSet || f.Name == "init"
		outputSet = outputSet || f.Name == "output"
	})
	if *migrateOnly {
		if *listTemplates || initSet || *lintOnly || *validateOnly || *doctor || *redactTest ||
			*jsonOutput || *redactCases != "-" || *redactRules != "" {
			_, _ = fmt.Fprintln(stderr, "error: use --migrate alone with --config, --output, and --force")
			return 2
		}
		if *configPath == "" {
			_, _ = fmt.Fprintln(stderr, "error: --config is necessary")
			return 2
		}
		if outputSet && *outputPath == "" {
			_, _ = fmt.Fprintln(stderr, "error: --output must not be empty")
			return 2
		}
		return runMigrate(*configPath, *outputPath, *force, stdout, stderr)
	}
	if *lintOnly && (*listTemplates || initSet || *validateOnly || *doctor || *redactTest ||
		outputSet || *force || *redactCases != "-" || *redactRules != "") {
		_, _ = fmt.Fprintln(stderr, "error: use --lint alone with --config and --json")
		return 2
	}
	if *listTemplates || initSet || outputSet || *force {
		return runInit(initArgs{
			list:        *listTemplates,
			init:        initSet,
			name:        *initName,
			output:      *outputPath,
			force:       *force,
			validate:    *validateOnly,
			doctor:      *doctor,
			jsonOutput:  *jsonOutput,
			redactTest:  *redactTest,
			configPath:  *configPath,
			redactCases: *redactCases,
			redactRules: *redactRules,
		}, stdout, stderr)
	}
	if *redactTest {
		if *validateOnly || *doctor || *jsonOutput {
			_, _ = fmt.Fprintln(stderr, "error: use --redact-test alone")
			return 2
		}
		if *configPath != "" {
			_, _ = fmt.Fprintln(stderr, "error: use --redact-rules, not --config, with --redact-test")
			return 2
		}
		return redactcheck.Run(redactcheck.Options{
			CasesPath: *redactCases,
			RulesPath: *redactRules,
			Stdin:     stdin,
		}, stdout, stderr)
	}
	if *redactCases != "-" || *redactRules != "" {
		_, _ = fmt.Fprintln(stderr, "error: --redact-cases and --redact-rules require --redact-test")
		return 2
	}
	if *configPath == "" {
		_, _ = fmt.Fprintln(stderr, "error: --config is necessary")
		return 2
	}
	if *jsonOutput && !*doctor && !*lintOnly {
		_, _ = fmt.Fprintln(stderr, "error: --json is only valid with --doctor or --lint")
		return 2
	}
	if *doctor && *validateOnly {
		_, _ = fmt.Fprintln(stderr, "error: use only one of --validate or --doctor")
		return 2
	}

	level, ok := parseLevel(*logLevel)
	if !ok {
		_, _ = fmt.Fprintln(stderr, "error: --log-level must be debug, info, warn, or error")
		return 2
	}
	log := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: level}))

	cfg, err := config.LoadFile(*configPath)
	if err != nil {
		return startupError(startupMode(*doctor, *validateOnly, *lintOnly), *jsonOutput, stdout, stderr, log, "configuration_error", err)
	}
	if *lintOnly {
		return runLint(cfg, *jsonOutput, stdout, stderr)
	}

	auditOut := io.Writer(stderr)
	var closer io.Closer
	if !*validateOnly && !*doctor && cfg.Audit.File != "" {
		rf, err := audit.OpenRotating(cfg.Audit.File, cfg.Audit.MaxBytes, cfg.Audit.MaxFiles)
		if err != nil {
			log.Error("audit file open failed", "err", err)
			return 1
		}
		closer = rf
		auditOut = audit.MultiWriter(stderr, rf)
	}
	if closer != nil {
		defer func() { _ = closer.Close() }()
	}
	aud := audit.New(auditOut, stderr)

	app, err := mcpserver.NewApp(cfg, log, aud)
	if err != nil {
		return startupError(startupMode(*doctor, *validateOnly, *lintOnly), *jsonOutput, stdout, stderr, log, "startup_error", err)
	}

	if *validateOnly {
		log.Info("config ok", "version", version.Version, "services", app.Registry.Len(), "sources", len(cfg.Sources))
		_, _ = fmt.Fprintln(stdout, "config ok")
		return 0
	}

	if *doctor {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		report := app.Doctor(ctx)
		if *jsonOutput {
			encoder := json.NewEncoder(stdout)
			encoder.SetIndent("", "  ")
			if err := encoder.Encode(report); err != nil {
				log.Error("doctor output failed", "err", err)
				return 1
			}
		} else {
			writeDoctorHuman(stdout, report)
		}
		if !report.Complete {
			return 1
		}
		return 0
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log.Info("starting", "version", version.Version, "services", app.Registry.Len(), "sources", len(cfg.Sources))
	aud.Log(audit.Event{Action: "boot", Status: "ok", Detail: fmt.Sprintf("version=%s services=%d", version.Version, app.Registry.Len())})

	if err := mcpserver.RunStdio(ctx, app); err != nil &&
		!errors.Is(err, io.EOF) && ctx.Err() == nil {
		log.Error("server exited", "err", err)
		return 1
	}
	return 0
}

var startupPathRe = regexp.MustCompile(`(^|[\s"'(=])((?:[A-Za-z]:\\|/)[^\s"':,)]+)`)

// startupError sanitizes a failure before the application redaction engine is
// available. It keeps a category and field names, not local paths or secrets.
func startupMode(doctor, validate, lint bool) string {
	switch {
	case doctor:
		return "doctor"
	case validate:
		return "validate"
	case lint:
		return "lint"
	default:
		return "startup"
	}
}

func startupError(mode string, jsonOutput bool, stdout, stderr io.Writer, log *slog.Logger, reason string, err error) int {
	message := sanitizeStartupError(err)
	switch mode {
	case "doctor":
		if jsonOutput {
			encoder := json.NewEncoder(stdout)
			encoder.SetIndent("", "  ")
			_ = encoder.Encode(map[string]string{"error": message, "reason": reason})
		} else {
			_, _ = fmt.Fprintf(stderr, "doctor error: %s\n", message)
		}
		return 2
	case "validate", "lint":
		_, _ = fmt.Fprintf(stderr, "error: %s\n", message)
		return 2
	default:
		if reason == "configuration_error" {
			_, _ = fmt.Fprintf(stderr, "error: %s\n", message)
		} else {
			log.Error("startup failed", "err", message)
		}
		return 1
	}
}

func sanitizeStartupError(err error) string {
	if err == nil {
		return ""
	}
	message := err.Error()
	if engine, engineErr := redaction.New(nil); engineErr == nil {
		message, _ = engine.Apply(message)
	}
	message = startupPathRe.ReplaceAllString(message, "${1}[path]")
	// The cap matches the YAML error bound of internal/config, so a YAML
	// error keeps the permitted keys list of the largest block.
	message, _ = redaction.Truncate(message, 2000)
	return message
}

func writeDoctorHuman(out io.Writer, report mcpserver.DoctorReport) {
	_, _ = fmt.Fprintf(out, "doctor: version=%s readonly=%v sources=%d services=%d complete=%v\n",
		report.Version, report.ReadOnly, len(report.Sources), report.ServicesCount, report.Complete)
	for _, source := range report.Sources {
		_, _ = fmt.Fprintf(out, "source %s (%s): status=%s reason=%s complete=%v capabilities=%s\n",
			source.Name, source.Kind, source.Status, source.Reason, source.Complete,
			strings.Join(source.Capabilities, ","))
		if source.UpstreamVersion != nil {
			version := source.UpstreamVersion
			line := "  upstream version: status=" + version.Status
			if version.Reason != "" {
				line += " reason=" + version.Reason
			}
			if version.Version != "" {
				line += " version=" + version.Version
			}
			if version.Error != "" {
				line += " error=" + version.Error
			}
			_, _ = fmt.Fprintln(out, line)
		}
		for _, binding := range source.Bindings {
			_, _ = fmt.Fprintf(out, "  service %s: status=%s reason=%s complete=%v items=%d\n",
				binding.ServiceID, binding.Status, binding.Reason, binding.Complete, binding.ItemCount)
		}
	}
	for _, warning := range report.Warnings {
		_, _ = fmt.Fprintf(out, "warning: %s\n", warning)
	}
	for _, rec := range report.Recommendations {
		_, _ = fmt.Fprintf(out, "recommendation %s: %s (measured: %s)\n",
			rec.Code, rec.Text, rec.Measured)
	}
	_, _ = fmt.Fprintln(out, mcpserver.DoctorSummary(report))
}

func parseLevel(s string) (slog.Level, bool) {
	switch s {
	case "debug":
		return slog.LevelDebug, true
	case "info":
		return slog.LevelInfo, true
	case "warn":
		return slog.LevelWarn, true
	case "error":
		return slog.LevelError, true
	default:
		return slog.LevelInfo, false
	}
}
