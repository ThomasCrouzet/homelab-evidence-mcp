package config

import (
	"reflect"
	"strings"
	"testing"
)

// alertmanagerDocument puts service entries below an alertmanager source and a
// source of another kind. The first service line is line 10 of the document.
func alertmanagerDocument(services string) []byte {
	return []byte(`version: 1
sources:
  am: {kind: alertmanager, base_url: "http://127.0.0.1:9"}
  gatus: {kind: gatus, base_url: "http://127.0.0.1:9"}
services:
` + services)
}

// parseAlertmanagerBinding binds one alertmanager binding in the first service
// of the test document.
func parseAlertmanagerBinding(binding string) (*Config, error) {
	return Parse(alertmanagerDocument(`  - id: media
    display_name: Media
    sources:
      alertmanager: ` + binding + "\n"))
}

func TestAlertmanagerBindingTakesItsFiltersFromTheConfig(t *testing.T) {
	cfg, err := parseAlertmanagerBinding(`{source: am, alert_filter: ['alertname="ServiceDown"', 'severity=~"critical|page"'], silence_filter: ['alertname="ServiceDown"']}`)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Services[0].Sources.Binding("alertmanager")
	want := AlertmanagerRef{
		Source:         "am",
		AlertFilters:   []string{`alertname="ServiceDown"`, `severity=~"critical|page"`},
		SilenceFilters: []string{`alertname="ServiceDown"`},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("binding = %#v, want %#v", got, want)
	}
	if got.Kind() != "alertmanager" {
		t.Fatalf("kind = %q", got.Kind())
	}
	if got.SourceName() != "am" {
		t.Fatalf("source name = %q", got.SourceName())
	}
}

func TestAlertmanagerBindingAcceptsNoFilter(t *testing.T) {
	cfg, err := parseAlertmanagerBinding("{source: am}")
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Services[0].Sources.Binding("alertmanager")
	if !reflect.DeepEqual(got, AlertmanagerRef{Source: "am"}) {
		t.Fatalf("binding = %#v", got)
	}
}

func TestAlertmanagerBindingRefusesBadReferences(t *testing.T) {
	tests := map[string]struct{ binding, want string }{
		"missing": {"{alert_filter: ['alertname=\"x\"']}",
			"services[0].sources.alertmanager.source: invalid source reference"},
		"unknown source": {"{source: nope}",
			"services[0].sources.alertmanager.source: unknown source nope"},
		"other kind": {"{source: gatus}",
			"services[0].sources.alertmanager.source: source gatus is kind gatus, want alertmanager"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := parseAlertmanagerBinding(test.binding)
			if err == nil {
				t.Fatal("expected an error")
			}
			if got := err.Error(); got != test.want {
				t.Fatalf("error %q, want %q", got, test.want)
			}
		})
	}
}

func TestAlertmanagerBindingRefusesUnsafeFilters(t *testing.T) {
	long := strings.Repeat("a", 257)
	tests := map[string]string{
		"empty entry":   `alert_filter: ['']`,
		"control char":  "alert_filter: [\"alertname=\\\"a\\tb\\\"\"]",
		"too long":      `alert_filter: ['` + long + `']`,
		"too many":      `alert_filter: ['` + strings.Join(repeatFilter(9), "', '") + `']`,
		"silence count": `silence_filter: ['` + strings.Join(repeatFilter(9), "', '") + `']`,
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := parseAlertmanagerBinding("{" + body + ", source: am}"); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestAlertmanagerBindingTrimsFilterSpace(t *testing.T) {
	cfg, err := parseAlertmanagerBinding(`{source: am, alert_filter: ['  alertname="x"  ']}`)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Services[0].Sources.Binding("alertmanager").(AlertmanagerRef)
	if !reflect.DeepEqual(got.AlertFilters, []string{`alertname="x"`}) {
		t.Fatalf("filters = %#v", got.AlertFilters)
	}
}

func repeatFilter(n int) []string {
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, `alertname="a"`)
	}
	return out
}
