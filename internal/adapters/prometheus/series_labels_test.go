package prometheus

import (
	"context"
	"testing"
)

// TestSamplesStateTheDroppedLabelCount detects two series that read the same
// because the labels outside the bound are not counted. The operator cannot
// tell which series each item holds.
func TestSamplesStateTheDroppedLabelCount(t *testing.T) {
	body := vectorBody(
		sampleRecord(`{"__name__":"up","job":"api","pod":"api-0"}`, "1", testNow),
		sampleRecord(`{"__name__":"up","job":"api","pod":"api-1"}`, "0", testNow),
	)
	ref := testRef()
	ref.Labels = []string{"job"}
	res, err := snapshotClient(t, body, emptyRules(), emptyAlerts()).Snapshot(context.Background(), testServiceID, ref)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("items = %d, want 2", len(res.Items))
	}
	for _, item := range res.Items {
		if got := item.Attributes["labels_dropped"]; got != 1 {
			t.Fatalf("labels_dropped = %v, want the one dropped label: %v", got, item.Attributes)
		}
	}
}

// TestSnapshotKeepsAResultWithoutAMetricName detects a family filter that drops
// the value of an operator expression such as sum(up). The expression is the
// operator's own request, and the result carries no family.
func TestSnapshotKeepsAResultWithoutAMetricName(t *testing.T) {
	body := vectorBody(sampleRecord(`{"job":"api"}`, "3", testNow))
	res, err := snapshotClient(t, body, emptyRules(), emptyAlerts()).Snapshot(context.Background(), testServiceID, testRef())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %d, want the one value of the expression", len(res.Items))
	}
	if _, stated := res.Items[0].Attributes["metric"]; stated {
		t.Fatalf("the item states a metric name for a result without one: %v", res.Items[0].Attributes["metric"])
	}
}
