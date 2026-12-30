package main

import (
	"fmt"
	"io"
	"sort"
)

// scenario is one offline replay of the demo. It names the fixture files that
// answer each source route, the tool calls that the replay makes, and the
// fields that the output prints. The quickstart scenario is the default. The
// gallery scenarios teach one reading lesson each.
type scenario struct {
	name       string
	title      string
	fixtures   []*fixture
	calls      []toolCall
	listFields map[string][]string
	// planted lists the synthetic values that the fixtures of this scenario
	// hold. The output must never show them, so a test can prove redaction.
	planted []string
}

// quickstartListFields is the field selection of the quickstart page.
var quickstartListFields = map[string][]string{
	"services": {"id", "display_name", "coverage"},
	"items": {"source", "kind", "observed_at", "observed_at_quality", "summary", "severity",
		"freshness", "redactions_applied", "untrusted"},
	"sources": {"source_name", "kind", "status", "reason", "item_count", "complete"},
}

// stackFixtures gives the four fixture routes of the quickstart stack. The
// fixture bodies come from the given embedded directory.
func stackFixtures(dir string) []*fixture {
	return []*fixture{
		{configured: "http://127.0.0.1:18680", path: "/api/v1/endpoints/statuses", file: dir + "/gatus.json"},
		{configured: "http://127.0.0.1:18681", path: "/containers/json", query: "all=true", file: dir + "/docker.json"},
		{configured: "http://127.0.0.1:18682", path: "/loki/api/v1/query_range", file: dir + "/loki.json"},
		{configured: "http://127.0.0.1:18683", path: "/api/v3/checks/", file: dir + "/healthchecks.json", header: "X-Api-Key"},
	}
}

// quickstartCalls is the replay of the quickstart page.
var quickstartCalls = []toolCall{
	{"list_services", `{}`, []string{"services", "total", "offset", "limit"}},
	{"service_status", `{"service_id":"media"}`,
		[]string{"service_id", "display_name", "order_confidence", "complete", "items", "sources"}},
	{"incident_context", `{"service_id":"media","start":"2026-07-25T02:00:00Z","end":"2026-07-25T03:00:00Z"}`,
		[]string{"service_id", "effective_start", "effective_end", "retrieved_at", "order_confidence",
			"complete", "factual_summary", "items", "sources", "warnings"}},
	{"failed_crons", `{"service_id":"media","duration":"1h"}`,
		[]string{"effective_start", "effective_end", "time_basis", "complete", "items", "sources"}},
}

// quickstartScenario reproduces the output of the quickstart page.
var quickstartScenario = scenario{
	name:       "quickstart",
	title:      "the quickstart stack and its incident timeline",
	fixtures:   stackFixtures("quickstart/fixtures"),
	calls:      quickstartCalls,
	listFields: quickstartListFields,
}

// incidentWindow is the fixed history window that the gallery scenarios read.
const incidentWindow = `{"service_id":"media","start":"2026-07-25T02:00:00Z","end":"2026-07-25T03:00:00Z"}`

// statusCall reads the current state of the media service.
var statusCall = toolCall{"service_status", `{"service_id":"media"}`,
	[]string{"service_id", "display_name", "order_confidence", "complete", "items", "sources"}}

// incidentCall reads the fixed history window of the media service.
var incidentCall = toolCall{"incident_context", incidentWindow,
	[]string{"service_id", "effective_start", "effective_end", "retrieved_at", "order_confidence",
		"complete", "factual_summary", "items", "sources", "warnings"}}

// searchCall reads the log lines of the fixed history window.
var searchCall = toolCall{"search_logs", incidentWindow,
	[]string{"service_id", "effective_start", "effective_end", "complete", "items", "source"}}

// outcomeFields selects the printed fields of one source outcome, alone or
// in a list.
var outcomeFields = quickstartListFields["sources"]

// galleryListFields gives the field selection of a gallery scenario. It adds
// the singular source outcome of search_logs to the quickstart selection.
func galleryListFields(itemFields []string) map[string][]string {
	return map[string][]string{
		"items":   itemFields,
		"sources": outcomeFields,
		"source":  outcomeFields,
	}
}

// withItemFields returns the quickstart item fields plus the given extras.
func withItemFields(extra ...string) []string {
	return append(append([]string{}, quickstartListFields["items"]...), extra...)
}

// fullDiskScenario shows a full disk: error log lines, an exited container,
// and one failed endpoint check. The backup check still reports up.
var fullDiskScenario = scenario{
	name:       "full-disk",
	title:      "a full disk: error logs, an exited container, one failed check",
	fixtures:   stackFixtures("gallery/full-disk"),
	calls:      []toolCall{statusCall, incidentCall, searchCall},
	listFields: galleryListFields(withItemFields()),
	planted:    []string{"demo-not-a-real-token", "demo-ping-key-not-real"},
}

// failedBackupScenario shows a failed backup: the check is down, the endpoint
// answers success, and the log search returns no line. An empty result is not
// a healthy result.
var failedBackupScenario = scenario{
	name:     "failed-backup",
	title:    "a failed backup: a down check, a healthy endpoint, no log lines",
	fixtures: stackFixtures("gallery/failed-backup"),
	calls: []toolCall{
		{"failed_crons", `{"service_id":"media","duration":"1h"}`,
			[]string{"effective_start", "effective_end", "time_basis", "complete", "items", "sources"}},
		statusCall,
		incidentCall,
	},
	listFields: galleryListFields(withItemFields()),
	planted:    []string{"demo-not-a-real-token", "demo-ping-key-not-real"},
}

// dnsOutageScenario shows a DNS outage: resolution errors in the logs and a
// failed check, while the container keeps running.
var dnsOutageScenario = scenario{
	name:       "dns-outage",
	title:      "a DNS outage: resolution errors with a running container",
	fixtures:   stackFixtures("gallery/dns-outage"),
	calls:      []toolCall{incidentCall, statusCall, searchCall},
	listFields: galleryListFields(withItemFields()),
	planted:    []string{"demo-not-a-real-token", "demo-ping-key-not-real"},
}

// clockSkewScenario shows clock skew: the check timestamps carry no zone, so
// their order against the exact log times is uncertain.
var clockSkewScenario = scenario{
	name:     "clock-skew",
	title:    "clock skew: zone-less check times against exact log times",
	fixtures: stackFixtures("gallery/clock-skew"),
	calls: []toolCall{
		{"incident_context", incidentWindow,
			[]string{"service_id", "effective_start", "effective_end", "retrieved_at", "order_confidence",
				"approximate_order_pairs", "uncertain_order_refs", "complete", "factual_summary", "items", "sources", "warnings"}},
		{"service_status", `{"service_id":"media"}`,
			[]string{"service_id", "display_name", "order_confidence", "approximate_order_pairs",
				"uncertain_order_refs", "complete", "items", "sources"}},
	},
	listFields: galleryListFields(withItemFields("time_uncertainty_seconds")),
	planted:    []string{"demo-not-a-real-token", "demo-ping-key-not-real"},
}

// hostileLogScenario shows hostile log content: instruction-like text, a
// planted secret, a control character, and an over-long line. The output
// marks, redacts, sanitizes, and truncates, and never shows the planted
// values.
var hostileLogScenario = scenario{
	name:       "hostile-log",
	title:      "a hostile log line: injection text, secrets, and truncation",
	fixtures:   stackFixtures("gallery/hostile-log"),
	calls:      []toolCall{searchCall, incidentCall, statusCall},
	listFields: galleryListFields(withItemFields("truncated")),
	planted:    []string{"demo-not-a-real-secret", "demo-not-a-real-token", "demo-ping-key-not-real"},
}

// scenarios lists every selectable scenario. The first entry is the default.
var scenarios = []scenario{
	quickstartScenario,
	fullDiskScenario,
	failedBackupScenario,
	dnsOutageScenario,
	clockSkewScenario,
	hostileLogScenario,
}

// selectScenario returns the named scenario. An empty name selects the
// quickstart default.
func selectScenario(name string) (scenario, error) {
	if name == "" {
		return scenarios[0], nil
	}
	for _, sc := range scenarios {
		if sc.name == name {
			return sc, nil
		}
	}
	return scenario{}, fmt.Errorf("unknown scenario %q; run go run ./demo -scenario list", name)
}

// listScenarios writes the name and the title of each scenario.
func listScenarios(out io.Writer) {
	names := make([]string, 0, len(scenarios))
	for _, sc := range scenarios {
		names = append(names, sc.name)
	}
	sort.Strings(names)
	width := 0
	for _, name := range names {
		if len(name) > width {
			width = len(name)
		}
	}
	for _, name := range names {
		for _, sc := range scenarios {
			if sc.name == name {
				_, _ = fmt.Fprintf(out, "%-*s  %s\n", width, sc.name, sc.title)
			}
		}
	}
}
