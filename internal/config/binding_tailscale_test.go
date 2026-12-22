package config

import (
	"strings"
	"testing"
)

const tailscaleConfigHeader = `version: 1
sources:
  ts:
    kind: tailscale
    base_url: https://api.tailscale.com/api/v2
services:
  - id: media
    sources:
      tailscale:
`

func parseTailscale(t *testing.T, body string) (*Config, error) {
	t.Helper()
	return Parse([]byte(tailscaleConfigHeader + body))
}

func TestTailscaleBindingParses(t *testing.T) {
	cfg, err := parseTailscale(t, `        source: ts
        tailnet: example.com
        devices:
          - nmedia0001CNTRL
          - noffline002CNTRL
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ref, ok := cfg.Services[0].Sources.Binding("tailscale").(TailscaleRef)
	if !ok {
		t.Fatalf("binding type %T", cfg.Services[0].Sources.Binding("tailscale"))
	}
	if ref.Source != "ts" || ref.Tailnet != "example.com" || len(ref.Devices) != 2 {
		t.Fatalf("binding %+v", ref)
	}
	if ref.Devices[0] != "nmedia0001CNTRL" || ref.Devices[1] != "noffline002CNTRL" {
		t.Fatalf("devices %v", ref.Devices)
	}
}

func TestTailscaleBindingDefaults(t *testing.T) {
	cfg, err := parseTailscale(t, `        source: ts
        devices:
          - nmedia0001CNTRL
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ref := cfg.Services[0].Sources.Binding("tailscale").(TailscaleRef)
	if ref.Tailnet != "-" {
		t.Fatalf("tailnet %q", ref.Tailnet)
	}
}

func TestTailscaleBindingBoundsAccepted(t *testing.T) {
	devices := make([]string, tailscaleMaxDevices)
	for index := range devices {
		devices[index] = "        - ndevice" + string(rune('A'+index/26)) + string(rune('a'+index%26)) + "CNTRL"
	}
	cfg, err := parseTailscale(t, "        source: ts\n        devices:\n"+strings.Join(devices, "\n")+"\n")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got := len(cfg.Services[0].Sources.Binding("tailscale").(TailscaleRef).Devices); got != tailscaleMaxDevices {
		t.Fatalf("devices %d", got)
	}
}

func TestTailscaleBindingBounds(t *testing.T) {
	tooMany := make([]string, tailscaleMaxDevices+1)
	for index := range tooMany {
		tooMany[index] = "        - ndevice" + string(rune('A'+index/26)) + string(rune('a'+index%26)) + "CNTRL"
	}
	cases := []struct {
		name string
		body string
		want string
	}{
		{"missing devices", "        source: ts\n", ".devices"},
		{"empty devices", "        source: ts\n        devices: []\n", ".devices"},
		{"too many devices", "        source: ts\n        devices:\n" + strings.Join(tooMany, "\n") + "\n", ".devices"},
		{"duplicate device", "        source: ts\n        devices:\n          - nmedia0001CNTRL\n          - nmedia0001CNTRL\n", "must not repeat"},
		{"bad device id", "        source: ts\n        devices:\n          - ../device\n", ".devices"},
		{"bad tailnet", "        source: ts\n        tailnet: a/b\n        devices:\n          - nmedia0001CNTRL\n", ".tailnet"},
		{"unknown key", "        source: ts\n        devices:\n          - nmedia0001CNTRL\n        extra: value\n", "unknown key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseTailscale(t, tc.body)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want %q", err, tc.want)
			}
		})
	}
}
