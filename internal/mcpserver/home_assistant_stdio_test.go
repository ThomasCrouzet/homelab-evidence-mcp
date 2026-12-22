package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestStdioHomeAssistantEvidence runs the executable against a synthetic Home
// Assistant server. It proves that the adapter reads only the entity state
// route, reports the plain unavailable state, redacts a state change, never
// shows logbook text, reports retention_limited, and sends GET requests only.
func TestStdioHomeAssistantEvidence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	base := time.Now().UTC().Truncate(time.Second)
	var nonGET atomic.Int32
	var forbidden atomic.Int32

	leakToken := strings.Repeat("ha", 2) + "_" + "tok" + "en"
	stateAvailable := `{"entity_id":"sensor.boiler_room_temperature","state":"21.5",` +
		`"attributes":{"unit_of_measurement":"C","device_class":"temperature","friendly_name":"Boiler"},` +
		`"last_changed":"2026-12-20T08:30:00+00:00"}`
	stateUnavailable := `{"entity_id":"binary_sensor.gate","state":"unavailable",` +
		`"attributes":{"friendly_name":"Gate"},"last_changed":"2026-12-20T09:00:00+00:00"}`
	historyBody := fmt.Sprintf(`[[`+
		`{"entity_id":"sensor.boiler_room_temperature","state":"off","attributes":{},"last_changed":%q},`+
		`{"state":"on credential=%s","last_changed":%q}]]`,
		base.Add(-3*time.Hour).Format(time.RFC3339Nano), leakToken, base.Add(-5*time.Minute).Format(time.RFC3339Nano))
	logbookBody := fmt.Sprintf(`[`+
		`{"when":%q,"state":"on","entity_id":"sensor.boiler_room_temperature",`+
		`"name":"Synthetic Name","message":"synthetic-message-text"}]`,
		base.Add(-3*time.Minute).Format("2006-01-02T15:04:05.000000+00:00"))

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			nonGET.Add(1)
		}
		switch {
		case r.URL.Path == "/api/states/sensor.boiler_room_temperature":
			_, _ = w.Write([]byte(stateAvailable))
		case r.URL.Path == "/api/states/binary_sensor.gate":
			_, _ = w.Write([]byte(stateUnavailable))
		case r.URL.Path == "/api/states":
			forbidden.Add(1)
			http.NotFound(w, r)
		case strings.HasPrefix(r.URL.Path, "/api/history/period/"):
			if r.URL.Query().Get("filter_entity_id") == "binary_sensor.gate" {
				_, _ = w.Write([]byte("[]"))
				return
			}
			_, _ = w.Write([]byte(historyBody))
		case strings.HasPrefix(r.URL.Path, "/api/logbook/"):
			if r.URL.Query().Get("entity") == "binary_sensor.gate" {
				_, _ = w.Write([]byte("[]"))
				return
			}
			_, _ = w.Write([]byte(logbookBody))
		default:
			forbidden.Add(1)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	configText := fmt.Sprintf(`version: 1
limits:
  default_window: 15m
  max_incident_window: 3h
  source_cache_ttl: 0s
redact:
  - exact: %s
sources:
  ha:
    kind: home_assistant
    base_url: %s
services:
  - id: boiler
    display_name: Boiler
    sources:
      home_assistant:
        source: ha
        entities: [sensor.boiler_room_temperature, binary_sensor.gate]
        history: true
        logbook: true
        history_retention: 1h
        max_window: 6h
        logbook_limit: 100
`, leakToken, upstream.URL)
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}

	binary := stdioTestBinary(t, ctx)
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	client := mcp.NewClient(&mcp.Implementation{Name: "homeassistant-fixture", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v", err)
	}
	defer func() { _ = session.Close() }()

	statusRaw := executableE2ECall(t, ctx, session, "service_status", map[string]any{"service_id": "boiler"})
	var status executableE2EResponse
	executableE2EDecode(t, statusRaw, &status)
	executableE2EAssertSourceStatus(t, status.Sources, "home_assistant", "ok")
	if len(status.Items) != 2 {
		t.Fatalf("item count=%d, want two entity states: %s", len(status.Items), statusRaw)
	}
	executableE2EAssertContains(t, statusRaw, `"state": "21.5"`, `"state": "unavailable"`, `"unit_of_measurement": "C"`)
	for _, source := range status.Sources {
		if source.Kind == "home_assistant" && (!source.Complete || source.Reason != "") {
			t.Fatalf("a complete entity state read must be complete without a reason: %+v", source)
		}
	}
	for _, hidden := range []string{leakToken, "synthetic-attribute-value"} {
		if strings.Contains(string(statusRaw), hidden) {
			t.Fatalf("the state evidence shows %q: %s", hidden, statusRaw)
		}
	}

	window := map[string]any{
		"service_id": "boiler",
		"start":      base.Add(-2 * time.Hour).Format(time.RFC3339),
		"end":        base.Add(time.Minute).Format(time.RFC3339),
	}
	incidentRaw := executableE2ECall(t, ctx, session, "incident_context", window)
	var incident executableE2EResponse
	executableE2EDecode(t, incidentRaw, &incident)
	executableE2EAssertSourceStatus(t, incident.Sources, "home_assistant", "ok")
	if len(incident.Items) != 2 {
		t.Fatalf("window item count=%d, want one history event and one logbook entry: %s", len(incident.Items), incidentRaw)
	}
	executableE2EAssertContains(t, incidentRaw, "home assistant entity state changed", "home assistant logbook entry", "[REDACTED]")
	if strings.Contains(string(incidentRaw), leakToken) {
		t.Fatalf("the event evidence shows the credential: %s", incidentRaw)
	}
	for _, hidden := range []string{"synthetic-message-text", "Synthetic Name"} {
		if strings.Contains(string(incidentRaw), hidden) {
			t.Fatalf("the logbook evidence shows source text %q: %s", hidden, incidentRaw)
		}
	}
	for _, source := range incident.Sources {
		if source.Kind == "home_assistant" && (source.Complete || source.Reason != "retention_limited") {
			t.Fatalf("a window before the configured retention must be limited: %+v", source)
		}
	}

	if nonGET.Load() != 0 {
		t.Fatalf("the upstream received %d non-GET requests", nonGET.Load())
	}
	if forbidden.Load() != 0 {
		t.Fatalf("the adapter called %d forbidden routes", forbidden.Load())
	}
}
