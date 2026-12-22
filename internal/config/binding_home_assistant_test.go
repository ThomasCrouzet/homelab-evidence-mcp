package config

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// homeAssistantDocument puts service entries below a Home Assistant source and
// a source of another kind.
func homeAssistantDocument(services string) []byte {
	return []byte(`version: 1
sources:
  ha: {kind: home_assistant, base_url: "http://127.0.0.1:9"}
  gatus: {kind: gatus, base_url: "http://127.0.0.1:9"}
services:
` + services)
}

func parseHomeAssistantBinding(binding string) (*Config, error) {
	return Parse(homeAssistantDocument(`  - id: boiler
    display_name: Boiler
    sources:
      home_assistant: ` + binding + "\n"))
}

func TestHomeAssistantBindingTakesItsScopeFromTheConfig(t *testing.T) {
	cfg, err := parseHomeAssistantBinding(`{source: ha, entities: [sensor.a, binary_sensor.b], history: true, logbook: true, history_retention: 12h, max_window: 6h, logbook_limit: 50}`)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Services[0].Sources.Binding("home_assistant")
	want := HomeAssistantRef{
		Source:           "ha",
		Entities:         []string{"sensor.a", "binary_sensor.b"},
		History:          true,
		Logbook:          true,
		HistoryRetention: 12 * time.Hour,
		MaxWindow:        6 * time.Hour,
		LogbookLimit:     50,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("binding = %#v, want %#v", got, want)
	}
	if got.Kind() != "home_assistant" || got.SourceName() != "ha" {
		t.Fatalf("kind=%q source=%q", got.Kind(), got.SourceName())
	}
}

func TestHomeAssistantBindingKeepsTheOptionalKeysEmpty(t *testing.T) {
	cfg, err := parseHomeAssistantBinding(`{source: ha, entities: [sensor.a]}`)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Services[0].Sources.Binding("home_assistant").(HomeAssistantRef)
	if got.History || got.Logbook || got.HistoryRetention != 0 || got.MaxWindow != 0 || got.LogbookLimit != 0 {
		t.Fatalf("optional keys = %#v, want the zero value", got)
	}
	if !reflect.DeepEqual(got.Entities, []string{"sensor.a"}) {
		t.Fatalf("entities = %#v", got.Entities)
	}
}

func TestHomeAssistantBindingRefusesBadReferences(t *testing.T) {
	tests := map[string]struct{ binding, want string }{
		"missing":    {"{entities: [sensor.a]}", "services[0].sources.home_assistant.source: invalid source reference"},
		"unknown":    {"{source: nope, entities: [sensor.a]}", "services[0].sources.home_assistant.source: unknown source nope"},
		"other kind": {"{source: gatus, entities: [sensor.a]}", "services[0].sources.home_assistant.source: source gatus is kind gatus, want home_assistant"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := parseHomeAssistantBinding(test.binding)
			if err == nil {
				t.Fatal("expected an error")
			}
			if got := err.Error(); got != test.want {
				t.Fatalf("error %q, want %q", got, test.want)
			}
		})
	}
}

func TestHomeAssistantBindingRefusesUnsafeValues(t *testing.T) {
	entities := func(n int) string {
		out := ""
		for index := 0; index < n; index++ {
			if index > 0 {
				out += ", "
			}
			out += "sensor.e" + strings.Repeat("a", index%3+1) + string(rune('a'+index%26)) + string(rune('a'+index/26))
		}
		return out
	}
	tests := map[string]string{
		"missing entities":    `{source: ha}`,
		"empty entities":      `{source: ha, entities: []}`,
		"no dot":              `{source: ha, entities: [sensor]}`,
		"upper":               `{source: ha, entities: [Sensor.a]}`,
		"slash":               `{source: ha, entities: ["sensor.a/b"]}`,
		"double dot":          `{source: ha, entities: [sensor..a]}`,
		"double underscore":   `{source: ha, entities: [sensor.a__b]}`,
		"leading underscore":  `{source: ha, entities: [sensor._a]}`,
		"trailing underscore": `{source: ha, entities: [sensor.a_]}`,
		"too long":            `{source: ha, entities: ["sensor.` + strings.Repeat("a", 256) + `"]}`,
		"too many":            `{source: ha, entities: [` + entities(65) + `]}`,
		"duplicate":           `{source: ha, entities: [sensor.a, sensor.a]}`,
		"person":              `{source: ha, entities: [person.resident]}`,
		"person upper":        `{source: ha, entities: [Person.resident]}`,
		"device tracker":      `{source: ha, entities: [device_tracker.phone]}`,
		"zone":                `{source: ha, entities: [zone.home]}`,
		"bad retention":       `{source: ha, entities: [sensor.a], history_retention: soon}`,
		"short retention":     `{source: ha, entities: [sensor.a], history_retention: 30m}`,
		"long retention":      `{source: ha, entities: [sensor.a], history_retention: 721h}`,
		"bad window":          `{source: ha, entities: [sensor.a], max_window: soon}`,
		"short window":        `{source: ha, entities: [sensor.a], max_window: 30s}`,
		"long window":         `{source: ha, entities: [sensor.a], max_window: 721h}`,
		"zero logbook":        `{source: ha, entities: [sensor.a], logbook_limit: 0}`,
		"negative logbook":    `{source: ha, entities: [sensor.a], logbook_limit: -1}`,
		"large logbook":       `{source: ha, entities: [sensor.a], logbook_limit: 201}`,
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := parseHomeAssistantBinding(body); err == nil {
				t.Fatalf("expected an error for %s", body)
			}
		})
	}
}

func TestHomeAssistantBindingRefusesAnUnknownKey(t *testing.T) {
	if _, err := parseHomeAssistantBinding(`{source: ha, entities: [sensor.a], entity: sensor.a}`); err == nil {
		t.Fatal("expected an error for an unknown key")
	}
}
