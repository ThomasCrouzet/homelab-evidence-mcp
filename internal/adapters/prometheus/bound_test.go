package prometheus

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// TestSnapshotItemCapKeepsAlertState detects a cap that keeps the newest
// samples and drops a firing alert and a rule in error. An alert that fires for
// days has an old start time, so the item bound must not decide by age alone.
func TestSnapshotItemCapKeepsAlertState(t *testing.T) {
	activeAt := testNow.Add(-72 * time.Hour)
	body := vectorBody(
		sampleRecord(`{"__name__":"up","job":"a"}`, "1", testNow.Add(-30*time.Second)),
		sampleRecord(`{"__name__":"up","job":"b"}`, "1", testNow.Add(-20*time.Second)),
		sampleRecord(`{"__name__":"up","job":"c"}`, "1", testNow.Add(-10*time.Second)),
	)
	rules := `{"status":"success","data":{"groups":[{"rules":[
		{"name":"ApiDown","type":"alerting","health":"ok"},
		{"name":"ApiSlow","type":"alerting","health":"err"}
	]}]}}`
	alerts := fmt.Sprintf(`{"status":"success","data":{"alerts":[
		{"labels":{"alertname":"ApiDown"},"state":"firing","activeAt":%q,"value":"0"}
	]}}`, activeAt.Format(time.RFC3339))
	ref := testRef()
	ref.SeriesLimit = 3
	res, err := snapshotClient(t, body, rules, alerts).Snapshot(context.Background(), testServiceID, ref)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated {
		t.Fatal("the item bound cut no item, so the case did not apply")
	}
	if len(res.Items) != 3 {
		t.Fatalf("items %d, want the bound of 3", len(res.Items))
	}
	firing, ruleErr, samples := false, false, 0
	for _, item := range res.Items {
		switch {
		case item.Kind == evidence.KindMetricSample:
			samples++
			if !item.ObservedAt.Equal(testNow.Add(-10 * time.Second)) {
				t.Fatalf("a sample of %s survived the cut, want the newest sample", item.ObservedAt)
			}
		case item.Attributes["state"] == "firing":
			firing = true
		case item.Attributes["object"] == "rule" && item.Attributes["state"] == "err":
			ruleErr = true
		}
	}
	if !firing {
		t.Fatalf("the bound dropped the firing alert: %+v", res.Items)
	}
	if !ruleErr {
		t.Fatalf("the bound dropped the rule in error: %+v", res.Items)
	}
	if samples != 1 {
		t.Fatalf("samples %d, want the newest one only", samples)
	}
	if res.Items[0].Attributes["state"] != "firing" {
		t.Fatalf("first item state %v, want the oldest item after the time order", res.Items[0].Attributes["state"])
	}
}
