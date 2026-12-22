package main

import (
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"unicode"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/initconfig"
)

// initArgs holds the flags of the template initializer.
type initArgs struct {
	list        bool
	init        bool // --init is present, also with an empty name
	name        string
	output      string
	force       bool
	validate    bool
	doctor      bool
	jsonOutput  bool
	redactTest  bool
	configPath  string
	redactCases string
	redactRules string
}

// runInit runs --list-templates or --init. A usage error returns 2, an input
// or output fault returns 1, and a written file or template list returns 0.
func runInit(args initArgs, stdout, stderr io.Writer) int {
	if args.list {
		if args.init || args.output != "" || args.force || args.validate ||
			args.doctor || args.jsonOutput || args.redactTest || args.configPath != "" ||
			args.redactCases != "-" || args.redactRules != "" {
			initError(stderr, errors.New("use --list-templates alone"))
			return 2
		}
		for _, template := range initconfig.Templates() {
			_, _ = fmt.Fprintf(stdout, "%s: %s\n", template.Name, template.Description)
		}
		return 0
	}
	if !args.init {
		initError(stderr, errors.New("--output and --force require --init"))
		return 2
	}
	if args.configPath != "" || args.validate || args.doctor || args.jsonOutput ||
		args.redactTest || args.redactCases != "-" || args.redactRules != "" {
		initError(stderr, errors.New("--init cannot be used with --config, --validate, --doctor, --json, or --redact-test"))
		return 2
	}
	if args.output == "" && args.name != "" {
		initError(stderr, errors.New("--output is required with --init"))
		return 2
	}
	if strings.IndexFunc(args.output, unicode.IsControl) >= 0 {
		initError(stderr, errors.New("--output must not contain a control character"))
		return 2
	}
	template, ok := initconfig.Lookup(args.name)
	if !ok {
		names := make([]string, 0, len(initconfig.Templates()))
		for _, entry := range initconfig.Templates() {
			names = append(names, entry.Name)
		}
		initError(stderr, fmt.Errorf("unknown template %q; valid templates: %s", args.name, strings.Join(names, ", ")))
		return 2
	}
	if err := initconfig.Write(template, args.output, args.force); err != nil {
		initError(stderr, err)
		if errors.Is(err, initconfig.ErrExists) {
			return 2
		}
		return 1
	}
	writeInitNextSteps(stdout, template, args.output)
	return 0
}

// initError prints one sanitized line. It follows sanitizeStartupError, so no
// local path or secret reaches the terminal.
func initError(stderr io.Writer, err error) {
	_, _ = fmt.Fprintf(stderr, "error: %s\n", sanitizeStartupError(err))
}

func writeInitNextSteps(stdout io.Writer, template initconfig.Template, output string) {
	_, _ = fmt.Fprintf(stdout, "Wrote %s\n", output)
	_, _ = fmt.Fprintln(stdout, "Next steps:")
	if envVars := initconfig.EnvVars(template); len(envVars) > 0 {
		_, _ = fmt.Fprintf(stdout, "  1. Set these environment variables: %s\n", strings.Join(envVars, ", "))
	} else {
		_, _ = fmt.Fprintln(stdout, "  1. Set no environment variable.")
	}
	_, _ = fmt.Fprintln(stdout, "  2. Change these base_url values:")
	for _, entry := range initconfig.BaseURLs(template) {
		_, _ = fmt.Fprintf(stdout, "       source %s: %s\n", entry.Source, entry.URL)
	}
	_, _ = fmt.Fprintln(stdout, "  3. Change the example names under services, and each username and token_id, to the names in your sources.")
	_, _ = fmt.Fprintf(stdout, "  4. Validate: homelab-evidence-mcp --config %s --validate\n", shellArgument(runtime.GOOS, output))
	if runtime.GOOS == "windows" {
		_, _ = fmt.Fprintln(stdout, "On Windows, the file takes the access control list of its directory. The initializer does not restrict it.")
	} else {
		_, _ = fmt.Fprintln(stdout, "The file has mode 0600.")
	}
}

// shellArgument quotes a path for the command that the user copies. A POSIX
// shell takes each character between single quotes literally. On Windows,
// PowerShell expands $ and a backtick between double quotes, and cmd.exe does
// not know single quotes.
func shellArgument(goos, path string) string {
	windows := goos == "windows"
	special := func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') &&
			!strings.ContainsRune("/._-:", r) && (!windows || r != '\\')
	}
	switch {
	case strings.IndexFunc(path, special) < 0:
		return path
	case !windows:
		return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
	case strings.ContainsAny(path, "$`"):
		return "'" + strings.ReplaceAll(path, "'", "''") + "'"
	default:
		return `"` + path + `"`
	}
}
