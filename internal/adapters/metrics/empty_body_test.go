package metrics

import (
	"context"
	"strings"
	"testing"
)

// TestReadStatesTheEmptyBodyOfEachFormat detects an empty 200 body that reads
// as a healthy result with no sample. The text format ends a stream at a line
// start, so an empty text body is an empty read. The OpenMetrics format needs
// the marker, so its empty body must name that cause.
func TestReadStatesTheEmptyBodyOfEachFormat(t *testing.T) {
	t.Run("text 0.0.4 is an empty read", func(t *testing.T) {
		httpClient, engine := serve(t, "text/plain; version=0.0.4", "")
		result, err := newClient(httpClient, engine).Read(context.Background(), Request{
			Families: []string{"up"}, Labels: []string{"job"}, Limit: 10,
		})
		if err != nil {
			t.Fatalf("an empty text body gave an error: %v", err)
		}
		if len(result.Items) != 0 || result.Selected != 0 {
			t.Fatalf("items=%d selected=%d, want an empty read", len(result.Items), result.Selected)
		}
	})
	t.Run("openmetrics names the empty body", func(t *testing.T) {
		httpClient, engine := serve(t, "application/openmetrics-text; version=1.0.0", "")
		_, err := newClient(httpClient, engine).Read(context.Background(), Request{
			Families: []string{"up"}, Labels: []string{"job"}, Limit: 10,
		})
		if err == nil {
			t.Fatal("an empty OpenMetrics body gave no error")
		}
		if !strings.Contains(err.Error(), "empty") || !strings.Contains(err.Error(), "# EOF") {
			t.Fatalf("error %q does not name the empty body and the missing marker", err)
		}
	})
}
