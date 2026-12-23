package alertmanager

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// TestSilenceMatcherKeepsTheMatcherType checks the silence text against the
// matcher flags of the v2 API. A regex matcher, a negative matcher, and two
// alertname matchers do not name one alert, so the evidence states the matcher
// type and no alert name.
func TestSilenceMatcherKeepsTheMatcherType(t *testing.T) {
	silence := func(id, start, matchers string) string {
		return fmt.Sprintf(`{"id":%q,"status":{"state":"active"},"startsAt":%q,`+
			`"endsAt":"2026-12-22T14:00:00Z","matchers":%s}`, id, start, matchers)
	}
	body := "[" + strings.Join([]string{
		silence("s-regex", "2026-12-22T10:00:00Z",
			`[{"name":"alertname","value":"Db.*","isRegex":true,"isEqual":true}]`),
		silence("s-negative", "2026-12-22T10:01:00Z",
			`[{"name":"alertname","value":"DbDown","isRegex":false,"isEqual":false}]`),
		silence("s-negative-regex", "2026-12-22T10:02:00Z",
			`[{"name":"alertname","value":"Db.*","isRegex":true,"isEqual":false}]`),
		silence("s-two", "2026-12-22T10:03:00Z",
			`[{"name":"alertname","value":"DbDown","isRegex":false,"isEqual":true},`+
				`{"name":"alertname","value":"DiskFull","isRegex":false,"isEqual":true}]`),
		silence("s-empty", "2026-12-22T10:04:00Z", `[]`),
	}, ",") + "]"
	cli := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/status":
			_, _ = w.Write([]byte(statusBody))
		case "/api/v2/alerts":
			_, _ = w.Write([]byte("[]"))
		case "/api/v2/silences":
			_, _ = w.Write([]byte(body))
		default:
			http.NotFound(w, r)
		}
	})
	res, err := cli.Snapshot(context.Background(), "svc", Filters{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		start string
		kind  string
	}{
		{"2026-12-22T10:00:00Z", "regex"},
		{"2026-12-22T10:01:00Z", "negative"},
		{"2026-12-22T10:02:00Z", "negative_regex"},
		{"2026-12-22T10:03:00Z", "multiple"},
		{"2026-12-22T10:04:00Z", ""},
	}
	for _, testCase := range cases {
		start, err := time.Parse(time.RFC3339, testCase.start)
		if err != nil {
			t.Fatal(err)
		}
		item, ok := silenceAt(res.Items, start)
		if !ok {
			t.Fatalf("no silence item with the start %s", testCase.start)
		}
		if _, stated := item.Attributes["alertname"]; stated {
			t.Fatalf("silence %s states an alert name: %v", testCase.start, item.Attributes["alertname"])
		}
		got, _ := item.Attributes["matcher_alertname_kind"].(string)
		if got != testCase.kind {
			t.Fatalf("silence %s kind = %q, want %q", testCase.start, got, testCase.kind)
		}
		if strings.Contains(item.Summary, " alertname=") {
			t.Fatalf("silence %s summary names an alert: %q", testCase.start, item.Summary)
		}
		if testCase.kind != "" && !strings.Contains(item.Summary, "matcher_alertname_kind="+testCase.kind) {
			t.Fatalf("silence %s summary %q does not state the matcher type", testCase.start, item.Summary)
		}
	}
}

// silenceAt gives the silence item whose start is the given time.
func silenceAt(items []evidence.Item, start time.Time) (evidence.Item, bool) {
	for _, item := range items {
		if item.Kind == evidence.KindAlertState && item.ObservedAt.Equal(start) {
			if _, ok := item.Attributes["matcher_count"]; ok {
				return item, true
			}
		}
	}
	return evidence.Item{}, false
}
