// Package version holds the version shared by the CLI, MCP, and User-Agent.
package version

import (
	_ "embed"
	"strings"
)

// version.txt is the authoritative source version. It works with go install
// from a tagged module and with local builds. The linker can set Version for an
// explicit build override.
//
//go:embed version.txt
var versionFile string

// Version is the resolved release version. The linker can set it for an
// explicit build. The embedded file supplies the default.
var Version string

func init() {
	if Version == "" {
		Version = strings.TrimSpace(versionFile)
	}
}

// SchemaVersion is the explicit version of the public schema contract. It is
// independent of the project Version: a release can keep the same schema
// version when its schemas did not change. The server reports it as
// schema_version in evidence_capabilities, and the versioned schema bundle
// at schemas/v<SchemaVersion>/ carries it in its manifest. Bump it when the
// public schemas change. The bundle records the digest of each schema file
// in released.sha256, and a test refuses a change of a recorded file under
// an unchanged version, so the bundle of a published schema version stays
// immutable.
const SchemaVersion = "2"

// UserAgent gives the HTTP User-Agent used by adapters.
func UserAgent() string {
	return "homelab-evidence-mcp/" + Version
}
