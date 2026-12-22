package config

import (
	"strings"
	"testing"
)

const opnsenseConfigHeader = `version: 1
sources:
  opn:
    kind: opnsense
    base_url: https://opnsense.example.internal
    auth:
      scheme: basic
      username: evidence-reader-key
      password_env: OPNSENSE_API_SECRET
services:
  - id: edge
    sources:
      opnsense:
`

func parseOpnsense(t *testing.T, body string) (*Config, error) {
	t.Helper()
	return Parse([]byte(opnsenseConfigHeader + body))
}

func TestOpnsenseBindingParses(t *testing.T) {
	cfg, err := parseOpnsense(t, `        source: opn
        gateways: [WAN_GW, WAN2_GW]
        interfaces: [wan, opt1]
        services: [openssh, unbound]
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ref, ok := cfg.Services[0].Sources.Binding("opnsense").(OpnsenseRef)
	if !ok {
		t.Fatalf("binding type %T", cfg.Services[0].Sources.Binding("opnsense"))
	}
	if ref.Source != "opn" {
		t.Fatalf("source %q", ref.Source)
	}
	if strings.Join(ref.Gateways, ",") != "WAN_GW,WAN2_GW" ||
		strings.Join(ref.Interfaces, ",") != "wan,opt1" ||
		strings.Join(ref.Services, ",") != "openssh,unbound" {
		t.Fatalf("binding %+v", ref)
	}
}

func TestOpnsenseBindingEmptyListsAreValid(t *testing.T) {
	cfg, err := parseOpnsense(t, `        source: opn
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ref := cfg.Services[0].Sources.Binding("opnsense").(OpnsenseRef)
	if len(ref.Gateways)+len(ref.Interfaces)+len(ref.Services) != 0 {
		t.Fatalf("binding %+v", ref)
	}
}

func TestOpnsenseBindingRejects(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"missing source", `        gateways: [WAN_GW]
`, "opnsense.source"},
		{"wrong source kind", `        source: gatus
`, "opnsense.source"},
		{"bad gateway name", `        source: opn
        gateways: ["bad name"]
`, "opnsense.gateways"},
		{"empty interface name", `        source: opn
        interfaces: [""]
`, "opnsense.interfaces"},
		{"long service name", `        source: opn
        services: ["` + strings.Repeat("a", 65) + `"]
`, "opnsense.services"},
		{"duplicate gateway", `        source: opn
        gateways: [WAN_GW, WAN_GW]
`, "opnsense.gateways"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			_, err := parseOpnsense(t, test.body)
			if err == nil {
				t.Fatal("parse accepted the binding")
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error %q does not name %s", err, test.want)
			}
		})
	}
}

func TestOpnsenseBindingRejectsTooManyNames(t *testing.T) {
	names := make([]string, 65)
	for index := range names {
		names[index] = "gw" + string(rune('a'+index%26)) + string(rune('a'+index/26))
	}
	_, err := parseOpnsense(t, "        source: opn\n        gateways: ["+strings.Join(names, ", ")+"]\n")
	if err == nil || !strings.Contains(err.Error(), "opnsense.gateways") {
		t.Fatalf("error %v", err)
	}
}
