package config

import (
	"strings"
	"testing"
)

const unifiConfigHeader = `version: 1
sources:
  ui:
    kind: unifi
    base_url: https://console.example.internal/proxy/network/integration
    auth:
      scheme: header
      header: X-API-KEY
      token_env: HEM_UNIFI_TOKEN
services:
  - id: edge
    sources:
      unifi:
`

func parseUnifi(t *testing.T, body string) (*Config, error) {
	t.Helper()
	return Parse([]byte(unifiConfigHeader + body))
}

func TestUnifiBindingParses(t *testing.T) {
	cfg, err := parseUnifi(t, `        source: ui
        site: example.internal
        devices:
          - ap.example.invalid
          - switch.example.invalid
        client_count: true
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ref, ok := cfg.Services[0].Sources.Binding("unifi").(UnifiRef)
	if !ok {
		t.Fatalf("binding type %T", cfg.Services[0].Sources.Binding("unifi"))
	}
	if ref.Source != "ui" || ref.Site != "example.internal" || len(ref.Devices) != 2 || !ref.ClientCount {
		t.Fatalf("binding %+v", ref)
	}
}

func TestUnifiBindingDefaultsClientCountFalse(t *testing.T) {
	cfg, err := parseUnifi(t, `        source: ui
        site: example.internal
        devices: [ap.example.invalid]
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if cfg.Services[0].Sources.Binding("unifi").(UnifiRef).ClientCount {
		t.Fatal("client_count defaults to true")
	}
}

func TestUnifiBindingBoundsAccepted(t *testing.T) {
	devices := make([]string, unifiMaxDevices)
	for index := range devices {
		devices[index] = "        - device" + string(rune('A'+index/26)) + string(rune('a'+index%26)) + ".example.invalid"
	}
	cfg, err := parseUnifi(t, "        source: ui\n        site: example.internal\n        devices:\n"+strings.Join(devices, "\n")+"\n")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got := len(cfg.Services[0].Sources.Binding("unifi").(UnifiRef).Devices); got != unifiMaxDevices {
		t.Fatalf("devices %d", got)
	}
}

func TestUnifiBindingBounds(t *testing.T) {
	tooMany := make([]string, unifiMaxDevices+1)
	for index := range tooMany {
		tooMany[index] = "        - device" + string(rune('A'+index/26)) + string(rune('a'+index%26)) + ".example.invalid"
	}
	cases := []struct {
		name string
		body string
	}{
		{"missing site", "        source: ui\n        devices: [ap.example.invalid]\n"},
		{"missing devices", "        source: ui\n        site: example.internal\n"},
		{"too many", "        source: ui\n        site: example.internal\n        devices:\n" + strings.Join(tooMany, "\n") + "\n"},
		{"unsafe device", "        source: ui\n        site: example.internal\n        devices: [\"bad/device\"]\n"},
		{"repeated device", "        source: ui\n        site: example.internal\n        devices: [ap.example.invalid, ap.example.invalid]\n"},
		{"unknown source", "        source: other\n        site: example.internal\n        devices: [ap.example.invalid]\n"},
	}
	for _, tc := range cases {
		if _, err := parseUnifi(t, tc.body); err == nil {
			t.Fatalf("%s: parse accepted", tc.name)
		}
	}
}

func TestUnifiBindingRefusesCloudConnectorHost(t *testing.T) {
	text := `version: 1
sources:
  ui:
    kind: unifi
    base_url: https://api.ui.com/v1/connector/consoles/example/proxy/network/integration
services:
  - id: edge
    sources:
      unifi:
        source: ui
        site: example.internal
        devices: [ap.example.invalid]
`
	if _, err := Parse([]byte(text)); err == nil || !strings.Contains(err.Error(), "cloud connector") {
		t.Fatalf("cloud host parse error %v", err)
	}
}
