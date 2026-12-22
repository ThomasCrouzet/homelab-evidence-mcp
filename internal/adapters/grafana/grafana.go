// Package grafana contains the read-only Grafana annotations adapter.
//
// The adapter reads GET /api/annotations only. A binding scopes the read by
// tags or one dashboard UID. Alert annotations report the history of a state
// change, never the current alert state.
package grafana

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// Kind is the source kind of this adapter.
const Kind evidence.SourceKind = "grafana"

// AnnotationsPath is the only route that the adapter reads.
const AnnotationsPath = "/api/annotations"

const (
	defaultMaxItems    = 200
	defaultMaxWindow   = 168 * time.Hour
	defaultLimit       = 100
	textMax            = 512
	summaryMax         = 256
	stateMax           = 128
	maxEpochMillis     = 253402300799999 // 9999-12-31T23:59:59.999Z
	stateChangeSummary = "grafana alert state change (history, not current state)"
)

// Binding names the scope of one service read.
type Binding struct {
	// Tags scopes the read to annotations with every named tag.
	Tags []string
	// DashboardUID scopes the read to one dashboard.
	DashboardUID string
	// Type sends the annotation type filter when it is not empty.
	Type string
	// IncludeText lets bounded, redacted annotation text reach the evidence.
	IncludeText bool
	// Limit caps the records of one read.
	Limit int
	// MaxWindow caps the time span of one read.
	MaxWindow time.Duration
}

// Result is one read with its coverage counters.
type Result struct {
	Items []evidence.Item
	// Discarded counts annotation records that the adapter cannot decode.
	Discarded int
	// Truncated reports a full page or a local item cut.
	Truncated bool
	// WindowClamped reports that the configured span shortened the window.
	WindowClamped bool
}

// Client reads one configured Grafana source.
type Client struct {
	HTTP     *httpx.LockedClient
	DestName string
	Headers  map[string]string
	Redact   *redaction.Engine
	Now      func() time.Time
	// MaxItems bounds the items of one read.
	MaxItems int

	keyOnce sync.Once
	key     []byte
}

// annotationRecord holds only the fields that the adapter reads. User, login,
// e-mail, avatar, data, dashboard, panel, and alert name stay out of the struct.
type annotationRecord struct {
	ID        int64    `json:"id"`
	Time      *int64   `json:"time"`
	TimeEnd   *int64   `json:"timeEnd"`
	Text      string   `json:"text"`
	Tags      []string `json:"tags"`
	NewState  string   `json:"newState"`
	PrevState string   `json:"prevState"`
	AlertUID  string   `json:"alertUID"`
	AlertID   int64    `json:"alertId"`
}

// Window reads one window of annotations.
func (c *Client) Window(ctx context.Context, serviceID string, binding Binding, start, end time.Time, limit int) (Result, error) {
	if len(binding.Tags) == 0 && strings.TrimSpace(binding.DashboardUID) == "" {
		return Result{}, errors.New("grafana binding has no scope: set tags or dashboard_uid")
	}
	if c.HTTP == nil || c.DestName == "" {
		return Result{}, errors.New("the grafana adapter has no destination")
	}
	start, end = start.UTC(), end.UTC()
	maxWindow := binding.MaxWindow
	if maxWindow <= 0 {
		maxWindow = defaultMaxWindow
	}
	result := Result{}
	if end.Sub(start) > maxWindow {
		start = end.Add(-maxWindow)
		result.WindowClamped = true
	}
	bound := c.limit(binding.Limit, limit)
	path := c.queryPath(binding, start, end, bound)
	body, retrieved, err := c.get(ctx, path)
	if err != nil {
		return Result{}, err
	}
	raw, err := decodeRecords(body)
	if err != nil {
		return Result{}, err
	}
	// A full page can have more records behind it. The bound applies to the
	// response records, not to the items that stay after the window filter.
	if len(raw) >= bound {
		result.Truncated = true
	}
	named := make(map[string]bool, len(binding.Tags))
	for _, tag := range binding.Tags {
		named[tag] = true
	}
	for _, item := range raw {
		record, itemValue, ok := c.decodeRecord(item, serviceID, binding, named, start, end, retrieved)
		if !ok {
			// Outside the window is not an invalid record.
			if errors.Is(itemValue, errOutsideWindow) {
				continue
			}
			result.Discarded++
			continue
		}
		result.Items = append(result.Items, record)
	}
	if len(result.Items) > bound {
		result.Items = result.Items[:bound]
		result.Truncated = true
	}
	for index := range result.Items {
		// Grafana answers with the newest annotation first. The order of two
		// equal times is the time order, so the last record comes first.
		result.Items[index].Order = len(result.Items) - 1 - index
	}
	return result, nil
}

var errOutsideWindow = errors.New("outside window")

// limit gives the item bound of one read.
func (c *Client) limit(bindingLimit, windowLimit int) int {
	bound := c.MaxItems
	if bound <= 0 {
		bound = defaultMaxItems
	}
	if bindingLimit > 0 && bindingLimit < bound {
		bound = bindingLimit
	}
	if windowLimit > 0 && windowLimit < bound {
		bound = windowLimit
	}
	if bound < 1 {
		bound = 1
	}
	return bound
}

// queryPath builds the fixed annotations route with its bounded query. The
// scope comes from the binding only.
func (c *Client) queryPath(binding Binding, start, end time.Time, limit int) string {
	values := url.Values{}
	values.Set("from", strconv.FormatInt(start.UnixMilli(), 10))
	values.Set("to", strconv.FormatInt(end.UnixMilli(), 10))
	values.Set("limit", strconv.Itoa(limit))
	for _, tag := range binding.Tags {
		values.Add("tags", tag)
	}
	if uid := strings.TrimSpace(binding.DashboardUID); uid != "" {
		values.Set("dashboardUID", uid)
	}
	if binding.Type != "" {
		values.Set("type", binding.Type)
	}
	return AnnotationsPath + "?" + values.Encode()
}

// get reads the annotations and gives the body and the read time. The body
// holds user data and free text, so it stays out of the source cache.
func (c *Client) get(ctx context.Context, path string) ([]byte, time.Time, error) {
	headers := make(map[string]string, len(c.Headers)+1)
	for name, value := range c.Headers {
		headers[name] = value
	}
	headers["Accept"] = "application/json"
	resp, body, err := c.HTTP.Get(httpx.WithoutStore(ctx), c.DestName, path, headers)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, time.Time{}, fmt.Errorf("grafana authentication failed with HTTP %d", resp.StatusCode)
	default:
		return nil, time.Time{}, fmt.Errorf("grafana annotations returned HTTP %d", resp.StatusCode)
	}
	return body, c.now(), nil
}

// decodeRecords gives the raw annotation records of the bare array response.
func decodeRecords(body []byte) ([]json.RawMessage, error) {
	raw := bytes.TrimSpace(body)
	if len(raw) == 0 {
		return nil, errors.New("empty response")
	}
	if bytes.Equal(raw, []byte("null")) {
		return nil, errors.New("null annotation list")
	}
	if raw[0] != '[' {
		return nil, errors.New("annotation list is not an array")
	}
	var records []json.RawMessage
	if err := json.Unmarshal(raw, &records); err != nil {
		return nil, fmt.Errorf("grafana annotation list decode: %w", err)
	}
	return records, nil
}

// decodeRecord turns one raw record into an event item. It returns ok=false
// with errOutsideWindow when the record is valid and outside the window.
func (c *Client) decodeRecord(raw json.RawMessage, serviceID string, binding Binding,
	named map[string]bool, start, end, retrieved time.Time) (evidence.Item, error, bool) {
	var record annotationRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return evidence.Item{}, err, false
	}
	if record.ID <= 0 || record.Time == nil {
		return evidence.Item{}, errors.New("record has no id or time"), false
	}
	timeMs := *record.Time
	if timeMs <= 0 || timeMs > maxEpochMillis {
		return evidence.Item{}, errors.New("record time is not a date"), false
	}
	observed := time.UnixMilli(timeMs).UTC()
	effectiveEnd := observed
	attrs := map[string]any{
		"source_time_known": true,
		"source_zone_known": true,
	}
	if record.TimeEnd != nil && *record.TimeEnd != 0 {
		endMs := *record.TimeEnd
		switch {
		case endMs <= 0 || endMs > maxEpochMillis || endMs < timeMs:
			// A value before the event time or outside the calendar is not an
			// interval. Keep the event time and state the invalid value.
			attrs["time_end_invalid"] = true
		default:
			effectiveEnd = time.UnixMilli(endMs).UTC()
			attrs["time_end"] = effectiveEnd.Format(time.RFC3339Nano)
		}
	}
	if observed.After(end) || effectiveEnd.Before(start) {
		return evidence.Item{}, errOutsideWindow, false
	}

	redactions := 0
	truncated := false
	if len(binding.Tags) > 0 {
		tags := namedTags(binding.Tags, record.Tags, named)
		if len(tags) > 0 {
			attrs["tags"] = tags
		}
	}

	alert := record.NewState != "" || record.PrevState != "" || record.AlertUID != "" || record.AlertID != 0
	severity := evidence.SeverityInfo
	summary := "grafana annotation event"
	if alert {
		attrs["annotation_type"] = "alert_state_change"
		attrs["history_only"] = true
		known := false
		if record.NewState != "" {
			text, cut, red := c.clean(record.NewState, stateMax)
			attrs["new_state"] = text
			redactions += red
			truncated = truncated || cut
			severity, known = alertSeverity(text)
		}
		if record.PrevState != "" {
			text, cut, red := c.clean(record.PrevState, stateMax)
			attrs["prev_state"] = text
			redactions += red
			truncated = truncated || cut
		}
		attrs["alert_state_known"] = known
		if !known {
			// An unknown or absent word is not healthy.
			severity = evidence.SeverityUnknown
		}
		summary = stateChangeSummary
		if newState, ok := attrs["new_state"].(string); ok && newState != "" {
			summary += " new_state=" + newState
		}
		if prevState, ok := attrs["prev_state"].(string); ok && prevState != "" {
			summary += " prev_state=" + prevState
		}
	} else {
		attrs["annotation_type"] = "annotation"
	}
	if binding.IncludeText && record.Text != "" {
		text, cut, red := c.clean(record.Text, textMax)
		attrs["text"] = text
		redactions += red
		truncated = truncated || cut
	}
	summary, cut, red := c.clean(summary, summaryMax)
	redactions += red
	truncated = truncated || cut

	return evidence.Item{
		ID:                evidence.NewOpaqueID("ev"),
		ServiceID:         serviceID,
		Source:            Kind,
		SourceID:          c.annotationSourceID(record.ID),
		Kind:              evidence.KindEvent,
		ObservedAt:        observed,
		RetrievedAt:       retrieved,
		Summary:           summary,
		Severity:          severity,
		Attributes:        attrs,
		Truncated:         truncated,
		RedactionsApplied: redactions,
		Freshness:         evidence.ComputeFreshness(observed, retrieved),
		Untrusted:         true,
	}, nil, true
}

// namedTags keeps only the binding tags that the record carries.
func namedTags(configured, record []string, named map[string]bool) []string {
	present := make(map[string]bool, len(record))
	for _, tag := range record {
		if named[tag] {
			present[tag] = true
		}
	}
	out := make([]string, 0, len(configured))
	for _, tag := range configured {
		if present[tag] {
			out = append(out, tag)
			delete(present, tag)
		}
	}
	return out
}

// alertSeverity maps the closed alert state vocabulary at Grafana v13.4.0.
// The state word is "<State>" or "<State> (<reason>)". Any other word is not
// healthy.
func alertSeverity(text string) (evidence.Severity, bool) {
	base := text
	if index := strings.IndexByte(text, ' '); index > 0 {
		base = text[:index]
	}
	switch base {
	case "Normal":
		return evidence.SeverityInfo, true
	case "Alerting", "Pending", "Recovering":
		return evidence.SeverityWarning, true
	case "Error":
		return evidence.SeverityError, true
	case "NoData":
		return evidence.SeverityUnknown, true
	default:
		return evidence.SeverityUnknown, false
	}
}

// clean sanitizes, redacts, and bounds one source text.
func (c *Client) clean(value string, max int) (string, bool, int) {
	text, redactions, truncated := redaction.ApplyAndTruncate(c.Redact, value, max)
	return text, truncated, redactions
}

// annotationSourceID gives a keyed opaque id for one annotation id.
func (c *Client) annotationSourceID(id int64) string {
	c.keyOnce.Do(func() {
		c.key = make([]byte, 32)
		if _, err := rand.Read(c.key); err != nil {
			sum := sha256.Sum256([]byte("grafana:" + c.DestName))
			c.key = sum[:]
		}
	})
	mac := hmac.New(sha256.New, c.key)
	_, _ = mac.Write([]byte(strconv.FormatInt(id, 10)))
	return "annotation_" + hex.EncodeToString(mac.Sum(nil)[:16])
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}
