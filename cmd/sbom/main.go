// Command sbom writes the SPDX document of a release candidate. It reads the
// build information that the release binaries carry, so the document names the
// modules of the actual build, and it names the source revision and the
// release file set that the flags give. The release workflow runs it in the
// verify job and publishes the document as sbom.spdx.json.
//
// usage: sbom --dist DIR --output FILE --version VERSION --revision COMMIT --created TIME
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/sbom"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

// run executes the command and returns the exit code. It writes every
// diagnostic to stderr, so the document file stays the only output.
func run(args []string, stderr io.Writer) int {
	flags := flag.NewFlagSet("sbom", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dist := flags.String("dist", "", "the directory that holds the release set")
	output := flags.String("output", "", "the file to write the document to")
	version := flags.String("version", "", "the project version of the candidate")
	revision := flags.String("revision", "", "the full git commit hash of the source")
	created := flags.String("created", "", "the commit time of the revision, as an RFC 3339 timestamp")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *dist == "" || *output == "" || *version == "" || *revision == "" || *created == "" {
		_, _ = fmt.Fprintln(stderr, "usage: sbom --dist DIR --output FILE --version VERSION --revision COMMIT --created TIME")
		return 2
	}
	createdTime, err := time.Parse(time.RFC3339, *created)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "sbom: invalid --created time: %v\n", err)
		return 2
	}
	data, err := sbom.Generate(sbom.Options{
		Version:  *version,
		Revision: *revision,
		Created:  createdTime,
		DistDir:  *dist,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "sbom: %v\n", err)
		return 1
	}
	if err := os.WriteFile(*output, data, 0o644); err != nil {
		_, _ = fmt.Fprintf(stderr, "sbom: write %s: %v\n", *output, err)
		return 1
	}
	return 0
}
