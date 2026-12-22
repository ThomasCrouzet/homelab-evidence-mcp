package mcpserver

import (
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// TestReadOriginClockComesFromTheKind detects a kind whose instance dates its
// records and whose reads look like reads with different clocks. The order of
// two such items would then report approximate without a reason.
func TestReadOriginClockComesFromTheKind(t *testing.T) {
	want := map[evidence.SourceKind]bool{
		evidence.SourceGatus:        true,
		evidence.SourceHealthchecks: true,
		evidence.SourceNtfy:         true,
		"prometheus":                true,
		"uptime_kuma":               true,
		"gotify":                    true,
	}
	for _, kind := range builtinCatalog().Kinds() {
		origin := readOrigin(kind, synthRef{source: "lab"}, "read-key")
		clock := "read-key"
		if want[kind.Name] {
			clock = "lab"
		}
		if origin.Read != "read-key" || origin.Clock != clock {
			t.Errorf("%s: origin %+v, want clock %q", kind.Name, origin, clock)
		}
	}
}
