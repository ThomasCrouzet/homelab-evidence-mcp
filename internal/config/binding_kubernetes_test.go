package config

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"gopkg.in/yaml.v3"
)

// kubernetesDocument puts service entries below a kubernetes source and a
// source of another kind. The first service line is line 10 of the document.
func kubernetesDocument(services string) []byte {
	return []byte(`version: 1
sources:
  cluster: {kind: kubernetes, base_url: "https://127.0.0.1:9"}
  gatus: {kind: gatus, base_url: "http://127.0.0.1:9"}
services:
` + services)
}

// parseKubernetesBinding binds one kubernetes binding in the first service of
// the test document.
func parseKubernetesBinding(binding string) (*Config, error) {
	return Parse(kubernetesDocument(`  - id: media
    display_name: Media
    sources:
      kubernetes: ` + binding + "\n"))
}

func TestKubernetesBindingTakesItsScopeFromTheConfig(t *testing.T) {
	cfg, err := parseKubernetesBinding(`{source: cluster, namespaces: [media, edge], label_selector: 'app=media', page_limit: 50, restart_warning: 3, include_message: true, event_retention: 2h}`)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Services[0].Sources.Binding("kubernetes")
	want := KubernetesRef{
		Source:         "cluster",
		Namespaces:     []string{"media", "edge"},
		LabelSelector:  "app=media",
		PageLimit:      50,
		RestartWarning: 3,
		IncludeMessage: true,
		EventRetention: 2 * time.Hour,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("binding = %#v, want %#v", got, want)
	}
	if got.Kind() != "kubernetes" {
		t.Fatalf("kind = %q", got.Kind())
	}
	if got.SourceName() != "cluster" {
		t.Fatalf("source name = %q", got.SourceName())
	}
}

func TestKubernetesBindingNeedsOneNamespace(t *testing.T) {
	if _, err := parseKubernetesBinding(`{source: cluster}`); err == nil {
		t.Fatal("expected an error for a binding without a namespace")
	}
	if _, err := parseKubernetesBinding(`{source: cluster, namespaces: []}`); err == nil {
		t.Fatal("expected a namespace list that is refused")
	}
}

func TestKubernetesBindingKeepsTheOptionalKeysEmpty(t *testing.T) {
	cfg, err := parseKubernetesBinding(`{source: cluster, namespaces: [media]}`)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Services[0].Sources.Binding("kubernetes").(KubernetesRef)
	if got.PageLimit != 0 || got.RestartWarning != 0 || got.IncludeMessage {
		t.Fatalf("optional keys = %#v, want the zero value", got)
	}
	if got.EventRetention != 0 {
		t.Fatalf("event retention = %s, want no configured retention", got.EventRetention)
	}
}

func TestKubernetesBindingRefusesBadReferences(t *testing.T) {
	tests := map[string]struct{ binding, want string }{
		"missing": {"{namespaces: [media]}",
			"services[0].sources.kubernetes.source: invalid source reference"},
		"unknown source": {"{source: nope, namespaces: [media]}",
			"services[0].sources.kubernetes.source: unknown source nope"},
		"other kind": {"{source: gatus, namespaces: [media]}",
			"services[0].sources.kubernetes.source: source gatus is kind gatus, want kubernetes"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := parseKubernetesBinding(test.binding)
			if err == nil {
				t.Fatal("expected an error")
			}
			if got := err.Error(); got != test.want {
				t.Fatalf("error %q, want %q", got, test.want)
			}
		})
	}
}

func TestKubernetesBindingRefusesUnsafeValues(t *testing.T) {
	namespaces := func(n int) string {
		out := make([]string, 0, n)
		for index := 0; index < n; index++ {
			out = append(out, "ns-"+strings.Repeat("a", index%3+1)+string(rune('a'+index%26))+string(rune('a'+index/26)))
		}
		return strings.Join(out, ", ")
	}
	tests := map[string]string{
		"upper case namespace": `{source: cluster, namespaces: [Media]}`,
		"underscore":           `{source: cluster, namespaces: [me_dia]}`,
		"dot":                  `{source: cluster, namespaces: [media.evil]}`,
		"slash":                `{source: cluster, namespaces: ["media/../kube-system"]}`,
		"leading dash":         `{source: cluster, namespaces: [-media]}`,
		"trailing dash":        `{source: cluster, namespaces: [media-]}`,
		"too long":             `{source: cluster, namespaces: ["` + strings.Repeat("a", 64) + `"]}`,
		"too many":             `{source: cluster, namespaces: [` + namespaces(17) + `]}`,
		"duplicate":            `{source: cluster, namespaces: [media, media]}`,
		"control in selector":  "{source: cluster, namespaces: [media], label_selector: \"app=a\\tb\"}",
		"long selector":        `{source: cluster, namespaces: [media], label_selector: "` + strings.Repeat("a", 257) + `"}`,
		"page limit":           `{source: cluster, namespaces: [media], page_limit: 501}`,
		"negative page limit":  `{source: cluster, namespaces: [media], page_limit: -1}`,
		"restart threshold":    `{source: cluster, namespaces: [media], restart_warning: 1001}`,
		"bad retention":        `{source: cluster, namespaces: [media], event_retention: soon}`,
		"long retention":       `{source: cluster, namespaces: [media], event_retention: 200h}`,
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := parseKubernetesBinding(body); err == nil {
				t.Fatalf("expected an error for %s", body)
			}
		})
	}
}

func TestKubernetesBindingRefusesAnUnknownKey(t *testing.T) {
	if _, err := parseKubernetesBinding(`{source: cluster, namespaces: [media], namespace: [media]}`); err == nil {
		t.Fatal("expected an error for an unknown key")
	}
}

// TestKubernetesBindingNamesTheWorkloads detects a binding statement that the
// adapter does not read.
func TestKubernetesBindingNamesTheWorkloads(t *testing.T) {
	cfg, err := parseKubernetesBinding(`{source: cluster, namespaces: [media], label_selector: 'app=media', workloads: ['Deployment/media-api', 'StatefulSet/media-db']}`)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Services[0].Sources.Binding("kubernetes").(KubernetesRef)
	if !reflect.DeepEqual(got.Workloads, []string{"Deployment/media-api", "StatefulSet/media-db"}) {
		t.Fatalf("workloads = %#v", got.Workloads)
	}
}

func TestKubernetesBindingRefusesBadWorkloadNames(t *testing.T) {
	many := make([]string, 0, 17)
	for index := 0; index < 17; index++ {
		many = append(many, "'Deployment/media-"+string(rune('a'+index))+"'")
	}
	tests := map[string]string{
		"no kind":      `{source: cluster, namespaces: [media], workloads: [media-api]}`,
		"unknown kind": `{source: cluster, namespaces: [media], workloads: ['Secret/media-api']}`,
		"pod kind":     `{source: cluster, namespaces: [media], workloads: ['Pod/media-api-1']}`,
		"bad name":     `{source: cluster, namespaces: [media], workloads: ['Deployment/Media.API']}`,
		"empty name":   `{source: cluster, namespaces: [media], workloads: ['Deployment/']}`,
		"kind case":    `{source: cluster, namespaces: [media], workloads: ['deployment/media-api']}`,
		"space":        `{source: cluster, namespaces: [media], workloads: ['Deployment/media-api ']}`,
		"inner space":  `{source: cluster, namespaces: [media], workloads: ['Deployment/ media-api']}`,
		"empty label":  `{source: cluster, namespaces: [media], workloads: ['Deployment/app..api']}`,
		"bad label":    `{source: cluster, namespaces: [media], workloads: ['Deployment/app.-x']}`,
		"too many":     `{source: cluster, namespaces: [media], workloads: [` + strings.Join(many, ", ") + `]}`,
		"duplicate":    `{source: cluster, namespaces: [media], workloads: ['Deployment/media', 'Deployment/media']}`,
		"control":      "{source: cluster, namespaces: [media], workloads: ['Deployment/me\\tdia']}",
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := parseKubernetesBinding(body); err == nil {
				t.Fatalf("expected an error for %s", body)
			}
		})
	}
}

func TestKubernetesBindingTrimsSelectorSpace(t *testing.T) {
	cfg, err := parseKubernetesBinding(`{source: cluster, namespaces: [ media ], label_selector: "  app=media  "}`)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Services[0].Sources.Binding("kubernetes").(KubernetesRef)
	if !reflect.DeepEqual(got.Namespaces, []string{"media"}) {
		t.Fatalf("namespaces = %#v", got.Namespaces)
	}
	if got.LabelSelector != "app=media" {
		t.Fatalf("selector = %q", got.LabelSelector)
	}
}

// TestKubernetesBindingTakesADNSSubdomainWorkloadName detects a valid
// Deployment name that the binding refuses.
func TestKubernetesBindingTakesADNSSubdomainWorkloadName(t *testing.T) {
	long := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." +
		strings.Repeat("c", 63) + "." + strings.Repeat("d", 61)
	if len(long) != 253 {
		t.Fatalf("the fixture name has %d characters", len(long))
	}
	body := `{source: cluster, namespaces: [media], label_selector: 'app=media', workloads: ['Deployment/media.api.example', 'Deployment/` + long + `']}`
	cfg, err := parseKubernetesBinding(body)
	if err != nil {
		t.Fatalf("a Deployment name is a DNS subdomain: %v", err)
	}
	got := cfg.Services[0].Sources.Binding("kubernetes").(KubernetesRef)
	if !reflect.DeepEqual(got.Workloads, []string{"Deployment/media.api.example", "Deployment/" + long}) {
		t.Fatalf("workloads = %#v", got.Workloads)
	}
}

func TestKubernetesBindingRefusesALongWorkloadName(t *testing.T) {
	name := strings.Repeat("a", 254)
	body := `{source: cluster, namespaces: [media], workloads: ['Deployment/` + name + `']}`
	if _, err := parseKubernetesBinding(body); err == nil {
		t.Fatal("expected an error for a name above 253 characters")
	}
}

// TestKubernetesWorkloadsSchemaAgreesWithTheServer detects a workload list
// that the schema and the server do not judge in the same way.
func TestKubernetesWorkloadsSchemaAgreesWithTheServer(t *testing.T) {
	raw, err := os.ReadFile("../../config.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	type testCase struct {
		workloads string
		valid     bool
	}
	cases := []testCase{
		{"'Deployment/media.api'", true},
		{"'Deployment/media', 'Job/media'", true},
		{"'Deployment/media', 'Deployment/media'", false},
		{"'deployment/media'", false},
		{"' Deployment/media'", false},
		{"'Deployment/ media'", false},
		{"'Deployment/media '", false},
		{"'Deployment/app..api'", false},
		{"'Deployment/app.-x'", false},
		{"'Deployment/'", false},
		{"'Pod/media'", false},
	}
	for kind := range kubernetesWorkloadKinds {
		cases = append(cases,
			testCase{"'" + kind + "/" + strings.Repeat("a", kubernetesNameMax) + "'", true},
			testCase{"'" + kind + "/" + strings.Repeat("a", kubernetesNameMax+1) + "'", false})
	}
	for _, test := range cases {
		document := kubernetesDocument("  - id: media\n    display_name: Media\n    sources:\n      kubernetes: {source: cluster, namespaces: [media], workloads: [" + test.workloads + "]}\n")
		var value any
		if err := yaml.Unmarshal(document, &value); err != nil {
			t.Fatal(err)
		}
		_, serverErr := Parse(document)
		schemaErr := resolved.Validate(value)
		if (serverErr == nil) != test.valid || (schemaErr == nil) != test.valid {
			t.Errorf("workloads [%.40s] of %d bytes: server error %v, schema accepts %t, want valid %t",
				test.workloads, len(test.workloads), serverErr, schemaErr == nil, test.valid)
		}
	}
}
