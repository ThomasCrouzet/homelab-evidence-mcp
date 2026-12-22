package config

import (
	"strings"
	"testing"
	"time"
)

const opensearchConfigHeader = `version: 1
sources:
  os:
    kind: opensearch
    base_url: https://opensearch.example.internal
    auth:
      scheme: bearer
      token_env: OPENSEARCH_TOKEN
services:
  - id: logs
    sources:
      opensearch:
`

func parseOpensearch(t *testing.T, body string) (*Config, error) {
	t.Helper()
	return Parse([]byte(opensearchConfigHeader + body))
}

func TestOpensearchBindingParsesSearch(t *testing.T) {
	cfg, err := parseOpensearch(t, `        source: os
        indices: [app-logs, "logs-2026.12.*"]
        query: "level:ERROR AND service:api"
        time_field: "@timestamp"
        message_field: message
        fields: ["@timestamp", message, level, service]
        size: 50
        timeout: 2s
        terminate_after: 500
        max_window: 12h
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ref, ok := cfg.Services[0].Sources.Binding("opensearch").(OpensearchRef)
	if !ok {
		t.Fatalf("binding type %T", cfg.Services[0].Sources.Binding("opensearch"))
	}
	if ref.Source != "os" || strings.Join(ref.Indices, ",") != "app-logs,logs-2026.12.*" {
		t.Fatalf("binding %+v", ref)
	}
	if ref.Query != "level:ERROR AND service:api" || ref.TimeField != "@timestamp" || ref.MessageField != "message" {
		t.Fatalf("binding %+v", ref)
	}
	if strings.Join(ref.Fields, ",") != "@timestamp,message,level,service" {
		t.Fatalf("fields %+v", ref.Fields)
	}
	if ref.Size != 50 || ref.Timeout != 2*time.Second || ref.TerminateAfter != 500 || ref.MaxWindow != 12*time.Hour {
		t.Fatalf("limits %+v", ref)
	}
}

func TestOpensearchBindingHealthOnlyDefaults(t *testing.T) {
	cfg, err := parseOpensearch(t, "        source: os\n")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ref := cfg.Services[0].Sources.Binding("opensearch").(OpensearchRef)
	if len(ref.Indices) != 0 || ref.Query != "" || ref.Size != 100 || ref.Timeout != time.Second ||
		ref.TerminateAfter != 10000 || ref.MaxWindow != 24*time.Hour {
		t.Fatalf("health-only binding %+v", ref)
	}
}

func TestOpensearchBindingSearchDefaults(t *testing.T) {
	cfg, err := parseOpensearch(t, `        source: os
        indices: [app-logs]
        query: "level:ERROR"
        time_field: "@timestamp"
        message_field: message
        fields: ["@timestamp", message]
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ref := cfg.Services[0].Sources.Binding("opensearch").(OpensearchRef)
	if ref.Size != 100 || ref.Timeout != time.Second || ref.TerminateAfter != 10000 || ref.MaxWindow != 24*time.Hour {
		t.Fatalf("search defaults %+v", ref)
	}
}

func TestOpensearchBindingRejects(t *testing.T) {
	full := `        source: os
        indices: [app-logs]
        query: "level:ERROR"
        time_field: "@timestamp"
        message_field: message
        fields: ["@timestamp", message]
`
	cases := []struct {
		name string
		body string
		want string
	}{
		{"missing source", "        indices: [app-logs]\n", "opensearch.source"},
		{"wrong source kind", "        source: gatus\n", "opensearch.source"},
		{"wildcard index", strings.Replace(full, "[app-logs]", "[\"*\"]", 1), "opensearch.indices"},
		{"all index", strings.Replace(full, "[app-logs]", "[_all]", 1), "opensearch.indices"},
		{"system index", strings.Replace(full, "[app-logs]", "[_cluster]", 1), "opensearch.indices"},
		{"index comma", strings.Replace(full, "[app-logs]", "[\"app,logs\"]", 1), "opensearch.indices"},
		{"index slash", strings.Replace(full, "[app-logs]", "[\"app/logs\"]", 1), "opensearch.indices"},
		{"duplicate index", strings.Replace(full, "[app-logs]", "[app-logs, app-logs]", 1), "opensearch.indices"},
		{"too many indices", full[:strings.Index(full, "indices:")] + "indices: [" + strings.Repeat("logs, ", 9) + "logs]\n" + full[strings.Index(full, "        query:"):], "opensearch.indices"},
		{"missing query", strings.Replace(full, "        query: \"level:ERROR\"\n", "", 1), "opensearch.query"},
		{"empty query", strings.Replace(full, "query: \"level:ERROR\"", "query: \"  \"", 1), "opensearch.query"},
		{"control query", strings.Replace(full, "query: \"level:ERROR\"", "query: \"level:ERROR\\nGET /_cat\"", 1), "opensearch.query"},
		{"missing time field", strings.Replace(full, "        time_field: \"@timestamp\"\n", "", 1), "opensearch.time_field"},
		{"time field not in fields", strings.Replace(full, "fields: [\"@timestamp\", ", "fields: [", 1), "opensearch.time_field"},
		{"bad time field", strings.Replace(full, "time_field: \"@timestamp\"", "time_field: \"bad field\"", 1), "opensearch.time_field"},
		{"missing message field", strings.Replace(full, "        message_field: message\n", "", 1), "opensearch.message_field"},
		{"message field not in fields", strings.Replace(full, "message_field: message", "message_field: msg", 1), "opensearch.message_field"},
		{"missing fields", strings.Replace(full, "        fields: [\"@timestamp\", message]\n", "", 1), "opensearch.fields"},
		{"duplicate field", strings.Replace(full, "fields: [\"@timestamp\", message]", "fields: [message, message]", 1), "opensearch.fields"},
		{"bad field", strings.Replace(full, "fields: [\"@timestamp\", message]", "fields: [\"@timestamp\", \"msg\", \"*\"]", 1), "opensearch.fields"},
		{"too many fields", strings.Replace(full, "fields: [\"@timestamp\", message]", "fields: ["+strings.Repeat("a, ", 32)+"z]", 1), "opensearch.fields"},
		{"size zero", full + "        size: 0\n", "opensearch.size"},
		{"size above bound", full + "        size: 501\n", "opensearch.size"},
		{"short timeout", full + "        timeout: 10ms\n", "opensearch.timeout"},
		{"long timeout", full + "        timeout: 11s\n", "opensearch.timeout"},
		{"terminate zero", full + "        terminate_after: 0\n", "opensearch.terminate_after"},
		{"terminate above bound", full + "        terminate_after: 100001\n", "opensearch.terminate_after"},
		{"short window", full + "        max_window: 30s\n", "opensearch.max_window"},
		{"long window", full + "        max_window: 169h\n", "opensearch.max_window"},
		{"partial search keys", "        source: os\n        indices: [app-logs]\n", "opensearch.query"},
		{"health only with search limit", "        source: os\n        size: 50\n", "opensearch.size"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			_, err := parseOpensearch(t, test.body)
			if err == nil {
				t.Fatal("parse accepted the binding")
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error %q does not name %s", err, test.want)
			}
		})
	}
}

// #265: the binding can name the severity field. The name must be an
// allowlisted field, and it must not be the message field.
func TestOpensearchBindingParsesSeverityField(t *testing.T) {
	cfg, err := parseOpensearch(t, `        source: os
        indices: [app-logs]
        query: "level:ERROR"
        time_field: "t"
        message_field: message
        fields: ["t", message, "log.level"]
        severity_field: "log.level"
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ref := cfg.Services[0].Sources.Binding("opensearch").(OpensearchRef)
	if ref.SeverityField != "log.level" {
		t.Fatalf("severity field %q", ref.SeverityField)
	}
}

func TestOpensearchBindingRejectsSeverityField(t *testing.T) {
	full := `        source: os
        indices: [app-logs]
        query: "level:ERROR"
        time_field: "t"
        message_field: message
        fields: ["t", message, "log.level"]
        severity_field: "log.level"
`
	cases := []struct {
		name string
		body string
		want string
	}{
		{"not allowlisted", strings.Replace(full, `severity_field: "log.level"`, `severity_field: "log.severity"`, 1), "opensearch.severity_field"},
		{"message field", strings.Replace(full, `severity_field: "log.level"`, `severity_field: "message"`, 1), "opensearch.severity_field"},
		{"unsafe name", strings.Replace(full, `severity_field: "log.level"`, `severity_field: "bad field"`, 1), "opensearch.severity_field"},
		{"health only", "        source: os\n        severity_field: \"log.level\"\n", "opensearch.severity_field"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			_, err := parseOpensearch(t, test.body)
			if err == nil {
				t.Fatal("parse accepted the binding")
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error %q does not name %s", err, test.want)
			}
		})
	}
}

// #271: the binding declares the product. The default is opensearch, and any
// other value than the two product names is a validation error.
func TestOpensearchBindingParsesProduct(t *testing.T) {
	body := `        source: os
        indices: [app-logs]
        query: "level:ERROR"
        time_field: "t"
        message_field: message
        fields: ["t", message]
`
	cases := []struct{ name, extra, want string }{
		{"default", "", "opensearch"},
		{"explicit", "        product: elasticsearch\n", "elasticsearch"},
		{"explicit opensearch", "        product: opensearch\n", "opensearch"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			cfg, err := parseOpensearch(t, body+test.extra)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			ref := cfg.Services[0].Sources.Binding("opensearch").(OpensearchRef)
			if ref.Product != test.want {
				t.Fatalf("product %q, want %q", ref.Product, test.want)
			}
		})
	}
}

func TestOpensearchBindingRejectsProduct(t *testing.T) {
	body := `        source: os
        indices: [app-logs]
        query: "level:ERROR"
        time_field: "t"
        message_field: message
        fields: ["t", message]
        product: kibana
`
	_, err := parseOpensearch(t, body)
	if err == nil || !strings.Contains(err.Error(), "opensearch.product") {
		t.Fatalf("error %v does not name opensearch.product", err)
	}
}
