package config

import (
	"reflect"
	"testing"
	"time"
)

func adGuardHomeDocument(services string) []byte {
	return []byte(`version: 1
sources:
  agh: {kind: adguard_home, base_url: "http://127.0.0.1:9"}
  gatus: {kind: gatus, base_url: "http://127.0.0.1:9"}
services:
` + services)
}

func parseAdGuardHomeBinding(binding string) (*Config, error) {
	return Parse(adGuardHomeDocument(`  - id: dns
    display_name: DNS
    sources:
      adguard_home: ` + binding + "\n"))
}

func TestAdGuardHomeBindingDefaults(t *testing.T) {
	cfg, err := parseAdGuardHomeBinding(`{source: agh}`)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Services[0].Sources.Binding("adguard_home")
	want := AdGuardHomeRef{
		Source:         "agh",
		QueryLog:       false,
		QueryLogLimit:  100,
		QueryLogWindow: 24 * time.Hour,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("binding = %#v, want %#v", got, want)
	}
	if got.Kind() != "adguard_home" || got.SourceName() != "agh" {
		t.Fatalf("kind=%q source=%q", got.Kind(), got.SourceName())
	}
}

func TestAdGuardHomeBindingValues(t *testing.T) {
	cfg, err := parseAdGuardHomeBinding(`{source: agh, query_log: true, query_log_limit: 50, query_log_window: 2h, query_log_reason: FilteredBlackList}`)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Services[0].Sources.Binding("adguard_home")
	want := AdGuardHomeRef{
		Source:         "agh",
		QueryLog:       true,
		QueryLogLimit:  50,
		QueryLogWindow: 2 * time.Hour,
		QueryLogReason: "FilteredBlackList",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("binding = %#v, want %#v", got, want)
	}
}

func TestAdGuardHomeBindingRefusesUnsafeValues(t *testing.T) {
	tests := map[string]string{
		"missing source":  `{}`,
		"other kind":      `{source: gatus}`,
		"zero limit":      `{source: agh, query_log_limit: 0}`,
		"large limit":     `{source: agh, query_log_limit: 501}`,
		"short window":    `{source: agh, query_log_window: 30s}`,
		"long window":     `{source: agh, query_log_window: 200h}`,
		"bad reason":      `{source: agh, query_log_reason: Blocked}`,
		"unknown key":     `{source: agh, query_log_topics: true}`,
		"bad window unit": `{source: agh, query_log_window: soon}`,
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := parseAdGuardHomeBinding(body); err == nil {
				t.Fatalf("expected an error for %s", body)
			}
		})
	}
}

// The documented example uses safe values for this kind.
func TestAdGuardHomeExampleBindingWorks(t *testing.T) {
	body := `{source: agh, query_log: true, query_log_limit: 50, query_log_window: 1h, query_log_reason: NotFilteredError}`
	if _, err := parseAdGuardHomeBinding(body); err != nil {
		t.Fatalf("documented binding refused: %v", err)
	}
}
