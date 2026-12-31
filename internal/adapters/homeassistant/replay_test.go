package homeassistant

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "upstream", "testdata", "homeassistant", name))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestReplayDocumentedFixtures(t *testing.T) {
	const entity = "sensor.boiler_room_temperature"
	available, err := decodeStateObject(fixture(t, "state-available-2026.12.3.json"))
	if err != nil {
		t.Fatal(err)
	}
	if available.entityID != entity || available.state != "21.5" || !available.hasUnit || available.unit != "C" || available.deviceClass != "temperature" {
		t.Fatalf("available state = %+v", available)
	}
	unavailable, err := decodeStateObject(fixture(t, "state-unavailable-2026.12.3.json"))
	if err != nil || unavailable.state != "unavailable" {
		t.Fatalf("unavailable state = %+v, %v", unavailable, err)
	}
	unknown, err := decodeStateObject(fixture(t, "state-unknown-2026.12.3.json"))
	if err != nil || unknown.state != "unknown" {
		t.Fatalf("unknown state = %+v, %v", unknown, err)
	}
	if _, err := decodeStateObject(fixture(t, "entity-not-found-2026.12.3.json")); err == nil {
		t.Fatal("a 404 body must not decode as a state object")
	}

	start := time.Date(2026, 12, 20, 7, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	rows, empty, discarded, err := decodeHistory(fixture(t, "history-minimal-2026.12.3.json"), []string{entity}, start, end)
	if err != nil {
		t.Fatal(err)
	}
	if empty || discarded != 0 || len(rows[entity]) != 3 {
		t.Fatalf("history rows=%d empty=%t discarded=%d", len(rows[entity]), empty, discarded)
	}
	if !rows[entity][1].at.Equal(time.Date(2026, 12, 20, 8, 30, 0, 0, time.UTC)) || rows[entity][1].state != "on" {
		t.Fatalf("second history row = %+v", rows[entity][1])
	}
	rows, empty, discarded, err = decodeHistory(fixture(t, "history-empty-2026.12.3.json"), []string{entity}, start, end)
	if err != nil {
		t.Fatal(err)
	}
	if !empty || discarded != 0 || len(rows) != 0 {
		t.Fatalf("empty history rows=%d empty=%t discarded=%d", len(rows), empty, discarded)
	}

	entries, empty, discarded, err := decodeLogbook(fixture(t, "logbook-2026.12.3.json"))
	if err != nil {
		t.Fatal(err)
	}
	if empty || discarded != 0 || len(entries) != 1 {
		t.Fatalf("logbook entries=%d empty=%t discarded=%d", len(entries), empty, discarded)
	}
	if !entries[0].at.Equal(time.Date(2026, 12, 20, 8, 30, 0, 0, time.UTC)) {
		t.Fatalf("logbook time = %s", entries[0].at)
	}
}
