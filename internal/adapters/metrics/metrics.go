// Package metrics reads one fixed metrics URL for a source. It parses the
// Prometheus text format 0.0.4 and OpenMetrics 1.0 with a strict parser, and
// keeps only the families and the labels that the source configuration names.
package metrics

import (
	"context"
	"errors"
	"fmt"
	"math"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

const (
	// Kind is the source kind of this adapter.
	Kind evidence.SourceKind = "metrics"
	// Path is the read path. The operator sets the host and any prefix in the
	// source base_url.
	Path = "/metrics"
	// Accept asks for the two formats that the adapter reads.
	Accept = "application/openmetrics-text; version=1.0.0, application/openmetrics-text; q=0.5, text/plain; version=0.0.4; q=0.9"
)

// Accepted format names.
const (
	FormatText004        = "text/0.0.4"
	FormatOpenMetrics100 = "openmetrics/1.0.0"
)

// Item text bounds.
const (
	maxSummaryRunes    = 200
	maxSourceIDRunes   = 256
	maxLabelValueRunes = 96
)

// Client reads one metrics endpoint.
type Client struct {
	// HTTP is the shared HTTP client. The destination stays fixed at startup.
	HTTP *httpx.LockedClient
	// DestName is the registered destination name.
	DestName string
	// Headers are the source headers, including any credential.
	Headers map[string]string
	// Redact removes configured secrets from the evidence text.
	Redact *redaction.Engine
	// Now gives the current time. A nil value uses time.Now.
	Now func() time.Time
	// MaxSamples bounds the samples of one read. Zero gives no bound.
	MaxSamples int
}

// Request selects the evidence of one read.
type Request struct {
	// ServiceID is the service that owns the source.
	ServiceID string
	// Families is the family allowlist. It is mandatory.
	Families []string
	// Labels is the label allowlist. An empty list drops every label.
	Labels []string
	// Limit bounds the samples of this read. Zero uses the client budget.
	Limit int
}

// Result states what one read gave and what it lost.
type Result struct {
	Items             []evidence.Item
	Format            string
	FamiliesSeen      int
	Selected          int
	Discarded         int
	Omitted           int
	Truncated         bool
	UpstreamTruncated bool
}

// Complete reports that the read kept every selected sample and parsed body.
func (result Result) Complete() bool {
	return result.Discarded == 0 && !result.Truncated
}

// Read fetches the endpoint once and builds the evidence items.
func (c *Client) Read(ctx context.Context, req Request) (Result, error) {
	var result Result
	if len(req.Families) == 0 {
		return result, errors.New("the metrics family allowlist is empty")
	}
	if c.HTTP == nil || c.DestName == "" {
		return result, errors.New("the metrics adapter has no destination")
	}
	headers := make(map[string]string, len(c.Headers)+1)
	for name, value := range c.Headers {
		headers[name] = value
	}
	headers["Accept"] = Accept
	// The shared client closes the response body and returns the bytes.
	resp, body, err := c.HTTP.Get(ctx, c.DestName, Path, headers) //nolint:bodyclose
	bodyTruncated := errors.Is(err, httpx.ErrBodyTooLarge)
	if err != nil && !bodyTruncated {
		return result, err
	}
	if resp == nil {
		if err == nil {
			err = errors.New("the metrics read got no response")
		}
		return result, err
	}
	result.UpstreamTruncated = httpx.UpstreamTruncated(resp)
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return result, fmt.Errorf("metrics authentication failed with HTTP %d", resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return result, fmt.Errorf("the metrics endpoint answered HTTP %d", resp.StatusCode)
	}
	format, err := contentFormat(resp.Header.Get("Content-Type"))
	if err != nil {
		return result, err
	}
	result.Format = format
	// A cache hit keeps the collection time. The read time is now.
	retrievedAt := c.now()
	collectedAt := httpx.CollectionTime(resp, retrievedAt)
	limit := req.Limit
	if c.MaxSamples > 0 && (limit <= 0 || c.MaxSamples < limit) {
		limit = c.MaxSamples
	}
	families := make(map[string]bool, len(req.Families))
	for _, family := range req.Families {
		families[family] = true
	}
	labels := make(map[string]bool, len(req.Labels))
	for _, label := range req.Labels {
		labels[label] = true
	}
	stats, err := parseBody(body, parseOptions{
		Format:        format,
		Families:      families,
		Labels:        labels,
		Limit:         limit,
		BodyTruncated: bodyTruncated,
	})
	if err != nil {
		return result, err
	}
	result.FamiliesSeen = stats.FamiliesSeen
	result.Selected = stats.Selected
	result.Discarded = stats.Discarded
	result.Omitted = stats.Omitted
	result.Truncated = stats.Truncated
	items := make([]evidence.Item, 0, len(stats.Samples))
	for _, sample := range stats.Samples {
		items = append(items, c.item(sample, req.ServiceID, collectedAt, retrievedAt))
	}
	result.Items = items
	return result, nil
}

// contentFormat reads the media type and rejects every other format.
func contentFormat(header string) (string, error) {
	if header == "" {
		return "", errors.New("the response has no content type, so it is not a metrics body")
	}
	mediaType, params, err := mime.ParseMediaType(header)
	if err != nil {
		return "", fmt.Errorf("the content type %q is not a metrics type", header)
	}
	switch mediaType {
	case "application/vnd.google.protobuf", "application/openmetrics-protobuf":
		return "", fmt.Errorf("the content type %s is protobuf, and this adapter reads only text and OpenMetrics", mediaType)
	case "text/plain":
		version := params["version"]
		if version == "" || version == "0.0.4" {
			return FormatText004, nil
		}
		return "", fmt.Errorf("the text format version %s is not supported, only 0.0.4", version)
	case "application/openmetrics-text":
		version := params["version"]
		if version == "" || version == "1.0.0" {
			return FormatOpenMetrics100, nil
		}
		return "", fmt.Errorf("the OpenMetrics version %s is not supported, only 1.0.0", version)
	}
	return "", fmt.Errorf("the content type %q is not a metrics body", mediaType)
}

// item builds one evidence item from one sample.
func (c *Client) item(sample rawSample, serviceID string, collectedAt, retrievedAt time.Time) evidence.Item {
	valueText := formatValue(sample.Value)
	cleanLabels := make(map[string]string, len(sample.Labels))
	pairs := make([]string, 0, len(sample.Labels))
	redactions := 0
	truncated := false
	for _, pair := range sample.Labels {
		value, count, cut := redaction.ApplyAndTruncate(c.Redact, pair.Value, maxLabelValueRunes)
		redactions += count
		truncated = truncated || cut
		cleanLabels[pair.Name] = value
		pairs = append(pairs, pair.Name+"=\""+value+"\"")
	}
	selector := sample.Name
	if len(pairs) > 0 {
		selector += "{" + strings.Join(pairs, ",") + "}"
	}
	summary, count, cut := redaction.ApplyAndTruncate(c.Redact, selector+" "+valueText, maxSummaryRunes)
	redactions += count
	truncated = truncated || cut
	sourceID, count, cut := redaction.ApplyAndTruncate(c.Redact, selector, maxSourceIDRunes)
	redactions += count
	truncated = truncated || cut
	observed := collectedAt
	if sample.HasTime {
		observed = sample.Time
	}
	attributes := map[string]any{
		"family":            sample.Family,
		"type":              sample.Type,
		"value_text":        valueText,
		"value_state":       valueState(sample.Value),
		"labels":            cleanLabels,
		"source_time_known": sample.HasTime,
		"source_zone_known": true,
	}
	if attributes["value_state"] == "number" {
		// JSON has no NaN and no infinity. Such a value in one item makes the
		// complete tool response unencodable, so the text carries it.
		attributes["value"] = sample.Value
	}
	if sample.DroppedLabels > 0 {
		// Two series can look equal without the dropped labels.
		attributes["labels_dropped"] = sample.DroppedLabels
	}
	return evidence.Item{
		ID:                evidence.NewOpaqueID("ev"),
		ServiceID:         serviceID,
		Source:            Kind,
		SourceID:          sourceID,
		Kind:              evidence.KindMetricSample,
		ObservedAt:        observed,
		RetrievedAt:       retrievedAt,
		Summary:           summary,
		Severity:          evidence.SeverityInfo,
		Freshness:         evidence.ComputeFreshness(observed, retrievedAt),
		Untrusted:         true,
		Order:             sample.Line,
		RedactionsApplied: redactions,
		Truncated:         truncated,
		Attributes:        attributes,
	}
}

// valueState names a value that is not a finite number.
func valueState(value float64) string {
	switch {
	case math.IsNaN(value):
		return "nan"
	case math.IsInf(value, 1):
		return "positive_infinity"
	case math.IsInf(value, -1):
		return "negative_infinity"
	}
	return "number"
}

// formatValue gives a short text of a number.
func formatValue(value float64) string {
	return strconv.FormatFloat(value, 'g', -1, 64)
}

// now gives the current time in UTC.
func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}
