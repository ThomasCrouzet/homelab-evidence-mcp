// Package prometheus reads named PromQL queries, rules, and current alerts
// from a Prometheus HTTP API.
package prometheus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// Kind is the source kind of this adapter.
const Kind evidence.SourceKind = "prometheus"

const (
	valueTextLimit = 160
	labelTextLimit = 256
	ruleNameLimit  = 128
)

// Result holds the items of one read and the facts about its coverage.
type Result struct {
	Items []evidence.Item
	// Discarded counts records that the adapter could not use.
	Discarded int
	// Truncated reports a record, sample, or label cut by a bound.
	Truncated bool
	// Partial reports an upstream warning or info that limits the result.
	Partial bool
	// RetentionLimited reports a window that starts before the configured
	// retention.
	RetentionLimited bool
	// MissingRules counts the configured rules that the server does not have.
	MissingRules int
}

// Client reads one Prometheus server.
type Client struct {
	HTTP     *httpx.LockedClient
	DestName string
	Headers  map[string]string
	Redact   *redaction.Engine
	Now      func() time.Time
}

// Snapshot reads every configured instant query. It reads the state and the
// active alerts of the configured rules only, because the server cannot tell
// which of its rules belong to the service.
func (c *Client) Snapshot(ctx context.Context, serviceID string, ref config.PrometheusRef) (Result, error) {
	var out Result
	allowedMetrics := setOf(ref.Metrics)
	for _, query := range ref.Queries {
		env, err := c.getEnvelope(ctx, instantPath(query.Expression, ref.SeriesLimit))
		if err != nil {
			return Result{}, err
		}
		out.Partial = out.Partial || env.partial
		items, discarded, truncated, err := c.instantItems(serviceID, query, ref.SeriesLimit, env.data, allowedMetrics, ref.Labels, env.retrievedAt)
		if err != nil {
			return Result{}, err
		}
		out.Items = append(out.Items, items...)
		out.Discarded += discarded
		out.Truncated = out.Truncated || truncated
	}

	if len(ref.Rules) > 0 {
		ruleItems, missing, partial, err := c.ruleItems(ctx, serviceID, ref.Rules)
		if err != nil {
			return Result{}, err
		}
		out.Items = append(out.Items, ruleItems...)
		out.MissingRules = missing
		out.Partial = out.Partial || partial

		alertItems, discarded, truncated, partial, err := c.alertItems(ctx, serviceID, ref)
		if err != nil {
			return Result{}, err
		}
		out.Items = append(out.Items, alertItems...)
		out.Discarded += discarded
		out.Truncated = out.Truncated || truncated
		out.Partial = out.Partial || partial
	}
	orderItems(out.Items)
	if kept, cut := capItems(out.Items, ref.SeriesLimit); cut {
		out.Items = kept
		// The selection keeps one class before the other, so it decides the
		// order. Restore the time order of the kept items.
		orderItems(out.Items)
		out.Truncated = true
	}
	return out, nil
}

// Window reads every configured range query.
func (c *Client) Window(ctx context.Context, serviceID string, ref config.PrometheusRef, start, end time.Time, limit int) (Result, error) {
	var out Result
	// The server answers a window before its retention with an empty matrix and
	// no error. The age of the window start decides, not the window length.
	if ref.Retention > 0 && c.now().Sub(start) > ref.Retention {
		out.RetentionLimited = true
	}
	if limit <= 0 {
		limit = ref.SeriesLimit * ref.SampleLimit
	}
	allowedMetrics := setOf(ref.Metrics)
	for _, query := range ref.Queries {
		env, err := c.getEnvelope(ctx, rangePath(query.Expression, start, end, ref.Step, ref.SeriesLimit))
		if err != nil {
			return Result{}, err
		}
		out.Partial = out.Partial || env.partial
		items, discarded, truncated, err := c.rangeItems(serviceID, query, ref, env.data, allowedMetrics, start, end, env.retrievedAt)
		if err != nil {
			return Result{}, err
		}
		out.Items = append(out.Items, items...)
		out.Discarded += discarded
		out.Truncated = out.Truncated || truncated
	}
	orderItems(out.Items)
	if len(out.Items) > limit {
		out.Items = out.Items[len(out.Items)-limit:]
		out.Truncated = true
	}
	return out, nil
}

// itemPriority orders the items of one snapshot for the item bound. A firing
// alert and a rule in error come first, because an alert that fires for days
// has an old start time. Then a pending alert comes, then another state item,
// and then a sample.
func itemPriority(item evidence.Item) int {
	if item.Kind != evidence.KindAlertState {
		return 3
	}
	state, _ := item.Attributes["state"].(string)
	switch {
	case state == "firing":
		return 0
	case item.Attributes["object"] == "rule" && state == "err":
		return 0
	case state == "pending":
		return 1
	}
	return 2
}

// capItems keeps the items of the first priority classes when a bound cuts a
// snapshot. The items must be in time order, so the walk meets the newest item
// of a class first. The kept items need a new time sort, because they come back
// in the class order.
func capItems(items []evidence.Item, limit int) ([]evidence.Item, bool) {
	if limit <= 0 || len(items) <= limit {
		return items, false
	}
	kept := make([]evidence.Item, 0, limit)
	for priority := 0; priority <= 3 && len(kept) < limit; priority++ {
		for index := len(items) - 1; index >= 0 && len(kept) < limit; index-- {
			if itemPriority(items[index]) != priority {
				continue
			}
			kept = append(kept, items[index])
		}
	}
	return kept, true
}

func (c *Client) now() time.Time {
	if c != nil && c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

// get gives the body and its collection time. A cache hit keeps the time of the
// upstream read.
func (c *Client) get(ctx context.Context, path string) ([]byte, time.Time, error) {
	if c == nil || c.HTTP == nil {
		return nil, time.Time{}, errors.New("prometheus: http client missing")
	}
	resp, body, err := c.HTTP.Get(ctx, c.DestName, path, c.Headers) //nolint:bodyclose
	if err != nil {
		return nil, time.Time{}, err
	}
	if resp.StatusCode != http.StatusOK {
		// Do not repeat the upstream error text. It can echo a secret.
		return nil, time.Time{}, fmt.Errorf("prometheus: upstream status %d", resp.StatusCode)
	}
	return body, httpx.CollectionTime(resp, c.now()), nil
}

func instantPath(expression string, seriesLimit int) string {
	values := url.Values{}
	values.Set("query", expression)
	values.Set("limit", strconv.Itoa(seriesLimit))
	return "/api/v1/query?" + values.Encode()
}

func rangePath(expression string, start, end time.Time, step time.Duration, seriesLimit int) string {
	values := url.Values{}
	values.Set("query", expression)
	values.Set("start", strconv.FormatInt(start.Unix(), 10))
	values.Set("end", strconv.FormatInt(end.Unix(), 10))
	values.Set("step", strconv.FormatFloat(step.Seconds(), 'f', -1, 64))
	values.Set("limit", strconv.Itoa(seriesLimit))
	return "/api/v1/query_range?" + values.Encode()
}

// rulesPath selects the configured rules upstream. Alerts have their own route,
// so the response does not repeat them.
func rulesPath(names []string) string {
	return "/api/v1/rules?" + url.Values{"exclude_alerts": {"true"}, "rule_name[]": names}.Encode()
}

// envelope is the response of every Prometheus API route.
type envelope struct {
	data    json.RawMessage
	partial bool
	// collectedAt is the time of the upstream read. A cache hit keeps it.
	collectedAt time.Time
	// retrievedAt is the time of the current read.
	retrievedAt time.Time
}

func (c *Client) getEnvelope(ctx context.Context, path string) (envelope, error) {
	raw, collectedAt, err := c.get(ctx, path)
	if err != nil {
		return envelope{}, err
	}
	var wire struct {
		Status   string          `json:"status"`
		Data     json.RawMessage `json:"data"`
		Warnings []string        `json:"warnings"`
		Infos    []string        `json:"infos"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return envelope{}, fmt.Errorf("prometheus: decode response: %w", err)
	}
	if wire.Status != "success" {
		// The upstream message can echo a secret. Report the failure without it.
		return envelope{}, errors.New("prometheus: the source reported an error")
	}
	return envelope{data: wire.Data, collectedAt: collectedAt, retrievedAt: c.now(),
		partial: len(wire.Warnings) > 0 || len(wire.Infos) > 0}, nil
}

type instantData struct {
	ResultType string          `json:"resultType"`
	Result     json.RawMessage `json:"result"`
}

type vectorRecord struct {
	Metric map[string]string `json:"metric"`
	Value  json.RawMessage   `json:"value"`
}

type matrixRecord struct {
	Metric map[string]string `json:"metric"`
	Values []json.RawMessage `json:"values"`
	// Histograms holds native histogram samples, which the adapter does not read.
	Histograms []json.RawMessage `json:"histograms"`
}

type samplePair struct {
	at    time.Time
	value string
}

func decodePair(raw json.RawMessage) (samplePair, error) {
	var pair []json.RawMessage
	if err := json.Unmarshal(raw, &pair); err != nil {
		return samplePair{}, errors.New("sample pair")
	}
	if len(pair) != 2 {
		return samplePair{}, errors.New("sample pair")
	}
	var number json.Number
	if err := json.Unmarshal(pair[0], &number); err != nil {
		return samplePair{}, err
	}
	var value string
	if err := json.Unmarshal(pair[1], &value); err != nil {
		return samplePair{}, err
	}
	at, err := parseSampleTime(number)
	if err != nil {
		return samplePair{}, err
	}
	return samplePair{at: at, value: value}, nil
}

func decodeInstant(raw json.RawMessage) (instantData, error) {
	var data instantData
	if err := json.Unmarshal(raw, &data); err != nil {
		return data, fmt.Errorf("prometheus: decode result: %w", err)
	}
	if missingValue(data.Result) {
		return data, errors.New("prometheus: the response has no result")
	}
	return data, nil
}

func (c *Client) instantItems(serviceID string, query config.PrometheusQuery, seriesLimit int, raw json.RawMessage, allowedMetrics map[string]bool, allowedLabels []string, now time.Time) ([]evidence.Item, int, bool, error) {
	data, err := decodeInstant(raw)
	if err != nil {
		return nil, 0, false, err
	}
	switch data.ResultType {
	case "vector":
		return c.vectorItems(serviceID, query, seriesLimit, data.Result, allowedMetrics, allowedLabels, now)
	case "matrix":
		return c.matrixItems(serviceID, query, seriesLimit, seriesLimit, data, allowedMetrics, allowedLabels, now)
	case "scalar", "string":
		return c.singleItems(serviceID, query, data.ResultType, data.Result, now)
	default:
		return nil, 0, false, errors.New("prometheus: unsupported result type")
	}
}

func (c *Client) vectorItems(serviceID string, query config.PrometheusQuery, seriesLimit int, raw json.RawMessage, allowedMetrics map[string]bool, allowedLabels []string, now time.Time) ([]evidence.Item, int, bool, error) {
	var records []json.RawMessage
	if err := json.Unmarshal(raw, &records); err != nil {
		return nil, 0, false, fmt.Errorf("prometheus: decode vector: %w", err)
	}
	items := make([]evidence.Item, 0, len(records))
	discarded, truncated := 0, false
	for _, entry := range records {
		if len(items) >= seriesLimit {
			truncated = true
			break
		}
		var record vectorRecord
		if err := json.Unmarshal(entry, &record); err != nil {
			discarded++
			continue
		}
		metric, allowed := metricName(record.Metric, allowedMetrics)
		if !allowed {
			discarded++
			continue
		}
		pair, err := decodePair(record.Value)
		if err != nil {
			discarded++
			continue
		}
		item, cut := c.sampleItem(serviceID, query, "vector", metric, record.Metric, pair.value, pair.at,
			allowedLabels, now, nil, nil)
		if item.ID == "" {
			discarded++
			continue
		}
		truncated = truncated || cut
		items = append(items, item)
	}
	return items, discarded, truncated, nil
}

func (c *Client) matrixItems(serviceID string, query config.PrometheusQuery, seriesLimit, sampleLimit int, data instantData, allowedMetrics map[string]bool, allowedLabels []string, now time.Time) ([]evidence.Item, int, bool, error) {
	if data.ResultType != "matrix" {
		return nil, 0, false, errors.New("prometheus: a range read did not return a matrix")
	}
	var records []json.RawMessage
	if err := json.Unmarshal(data.Result, &records); err != nil {
		return nil, 0, false, fmt.Errorf("prometheus: decode matrix: %w", err)
	}
	items := make([]evidence.Item, 0, len(records))
	discarded, truncated := 0, false
	series := 0
	for _, entry := range records {
		if seriesLimit > 0 && series >= seriesLimit {
			truncated = true
			break
		}
		var record matrixRecord
		if err := json.Unmarshal(entry, &record); err != nil {
			discarded++
			continue
		}
		metric, allowed := metricName(record.Metric, allowedMetrics)
		if !allowed {
			discarded++
			continue
		}
		discarded += len(record.Histograms)
		if len(record.Values) == 0 {
			if len(record.Histograms) == 0 {
				discarded++
			}
			continue
		}
		series++
		values := record.Values
		if sampleLimit > 0 && len(values) > sampleLimit {
			values = values[len(values)-sampleLimit:]
			truncated = true
		}
		for _, rawPair := range values {
			pair, err := decodePair(rawPair)
			if err != nil {
				discarded++
				continue
			}
			item, cut := c.sampleItem(serviceID, query, "matrix", metric, record.Metric, pair.value, pair.at,
				allowedLabels, now, nil, nil)
			if item.ID == "" {
				discarded++
				continue
			}
			truncated = truncated || cut
			items = append(items, item)
		}
	}
	return items, discarded, truncated, nil
}

func (c *Client) rangeItems(serviceID string, query config.PrometheusQuery, ref config.PrometheusRef, raw json.RawMessage, allowedMetrics map[string]bool, start, end, now time.Time) ([]evidence.Item, int, bool, error) {
	data, err := decodeInstant(raw)
	if err != nil {
		return nil, 0, false, err
	}
	items, discarded, truncated, err := c.matrixItems(serviceID, query, ref.SeriesLimit, ref.SampleLimit, data, allowedMetrics, ref.Labels, now)
	if err != nil {
		return nil, 0, false, err
	}
	for index := range items {
		items[index].WindowStart = &start
		items[index].WindowEnd = &end
	}
	return items, discarded, truncated, nil
}

func (c *Client) singleItems(serviceID string, query config.PrometheusQuery, resultType string, raw json.RawMessage, now time.Time) ([]evidence.Item, int, bool, error) {
	pair, err := decodePair(raw)
	if err != nil {
		return nil, 0, false, fmt.Errorf("prometheus: decode %s result: %w", resultType, err)
	}
	item, cut := c.sampleItem(serviceID, query, resultType, "", nil, pair.value, pair.at, nil, now, nil, nil)
	if item.ID == "" {
		return nil, 1, cut, nil
	}
	return []evidence.Item{item}, 0, cut, nil
}

// sampleItem builds one metric_sample item. Prometheus stamps a query result
// with the evaluation time. The scraped sample below it can be older by the
// lookback delta, so the item states the time basis and no freshness.
func (c *Client) sampleItem(serviceID string, query config.PrometheusQuery, resultType, metric string, metricSet map[string]string, value string, observed time.Time, allowedLabels []string, now time.Time, windowStart, windowEnd *time.Time) (evidence.Item, bool) {
	state, number, ok := classifyValue(value)
	if resultType == "string" {
		// A string result is text, not a number. It is not zero.
		state, number, ok = "string", 0, true
	}
	if !ok {
		return evidence.Item{}, false
	}
	text, redactions, cut := redaction.ApplyAndTruncate(c.Redact, redaction.SanitizeControl(value), valueTextLimit)
	attributes := map[string]any{
		"result_type":       resultType,
		"value":             text,
		"value_state":       state,
		"time_basis":        "evaluation",
		"source_time_known": true,
		"source_zone_known": true,
	}
	if metric != "" {
		attributes["metric"] = metric
	}
	if dropped := droppedLabelCount(metricSet, allowedLabels); dropped > 0 {
		// Two series can look equal without the labels outside the bound.
		attributes["labels_dropped"] = dropped
	}
	if query.WarningBelow != nil {
		attributes["warning_below"] = *query.WarningBelow
	}
	if labels := c.labelValues(metricSet, allowedLabels); len(labels) > 0 {
		out := make(map[string]string, len(labels))
		for name, entry := range labels {
			out[name] = entry.value
			redactions += entry.redactions
			cut = cut || entry.truncated
		}
		attributes["labels"] = out
	}
	summary := "metric sample"
	if metric != "" {
		summary += " " + metric
	}
	if state == "string" {
		summary = "string sample"
	} else {
		summary += " = " + text
		if state == "nan" {
			summary += " (not a number; a stale marker also reads NaN)"
		}
	}
	item := evidence.Item{
		ID:                evidence.NewOpaqueID("ev"),
		ServiceID:         serviceID,
		Source:            Kind,
		SourceID:          query.Name,
		Kind:              evidence.KindMetricSample,
		ObservedAt:        observed,
		RetrievedAt:       now,
		WindowStart:       windowStart,
		WindowEnd:         windowEnd,
		Summary:           summary,
		Severity:          sampleSeverity(state, number, query.WarningBelow),
		Freshness:         evidence.FreshnessUnknown,
		Attributes:        attributes,
		Truncated:         cut,
		RedactionsApplied: redactions,
		Untrusted:         true,
	}
	return item, cut
}

type labelValue struct {
	value      string
	redactions int
	truncated  bool
}

func (c *Client) labelValues(metric map[string]string, allowed []string) map[string]labelValue {
	if len(metric) == 0 || len(allowed) == 0 {
		return nil
	}
	out := make(map[string]labelValue, len(allowed))
	for _, name := range allowed {
		value, ok := metric[name]
		if !ok {
			continue
		}
		text, redactions, truncated := redaction.ApplyAndTruncate(c.Redact, redaction.SanitizeControl(value), labelTextLimit)
		out[name] = labelValue{value: text, redactions: redactions, truncated: truncated}
	}
	return out
}

// droppedLabelCount counts the labels that the bound drops. The metric name is
// not a label of the series text, so it is not counted.
func droppedLabelCount(metricSet map[string]string, allowed []string) int {
	if len(metricSet) == 0 {
		return 0
	}
	kept := make(map[string]bool, len(allowed))
	for _, name := range allowed {
		kept[name] = true
	}
	dropped := 0
	for name := range metricSet {
		if name == "__name__" || kept[name] {
			continue
		}
		dropped++
	}
	return dropped
}

func metricName(metric map[string]string, allowed map[string]bool) (string, bool) {
	name := metric["__name__"]
	if name == "" {
		return "", true
	}
	if !allowed[name] {
		return "", false
	}
	return name, true
}

func classifyValue(value string) (string, float64, bool) {
	switch value {
	case "NaN":
		return "nan", math.NaN(), true
	case "+Inf", "Inf":
		return "positive_infinity", math.Inf(1), true
	case "-Inf":
		return "negative_infinity", math.Inf(-1), true
	}
	number, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return "", 0, false
	}
	switch {
	case math.IsNaN(number):
		return "nan", number, true
	case math.IsInf(number, 1):
		return "positive_infinity", number, true
	case math.IsInf(number, -1):
		return "negative_infinity", number, true
	}
	return "number", number, true
}

func sampleSeverity(state string, number float64, threshold *float64) evidence.Severity {
	switch state {
	case "nan":
		// A NaN is not a number and not zero. It can also be a stale marker.
		return evidence.SeverityUnknown
	case "positive_infinity":
		return evidence.SeverityInfo
	case "negative_infinity":
		if threshold != nil {
			return evidence.SeverityWarning
		}
		return evidence.SeverityUnknown
	case "string":
		return evidence.SeverityInfo
	}
	if threshold != nil && number < *threshold {
		return evidence.SeverityWarning
	}
	return evidence.SeverityInfo
}

type ruleGroup struct {
	Rules []struct {
		Name   string `json:"name"`
		Type   string `json:"type"`
		Health string `json:"health"`
	} `json:"rules"`
}

// ruleItems reports a configured rule whose evaluation state is not ok, and the
// number of configured rules that the server does not have. A rule state is
// computed at read time, so it carries the collection time and no source time.
func (c *Client) ruleItems(ctx context.Context, serviceID string, names []string) ([]evidence.Item, int, bool, error) {
	env, err := c.getEnvelope(ctx, rulesPath(names))
	if err != nil {
		return nil, 0, false, err
	}
	var data struct {
		Groups *[]ruleGroup `json:"groups"`
	}
	if err := json.Unmarshal(env.data, &data); err != nil {
		return nil, 0, false, fmt.Errorf("prometheus: decode rules: %w", err)
	}
	if data.Groups == nil {
		return nil, 0, false, errors.New("prometheus: the response has no rule groups")
	}
	missing := setOf(names)
	var items []evidence.Item
	for _, group := range *data.Groups {
		for _, rule := range group.Rules {
			if !slices.Contains(names, rule.Name) {
				continue
			}
			delete(missing, rule.Name)
			if rule.Health == "ok" {
				continue
			}
			health := normalizeRuleHealth(rule.Health)
			name, redactions, cut := redaction.ApplyAndTruncate(c.Redact, rule.Name, ruleNameLimit)
			attributes := map[string]any{
				"object":            "rule",
				"state":             health,
				"type":              ruleType(rule.Type),
				"source_time_known": false,
			}
			if name != "" {
				attributes["name"] = name
			}
			items = append(items, evidence.Item{
				ID:                evidence.NewOpaqueID("ev"),
				ServiceID:         serviceID,
				Source:            Kind,
				SourceID:          "rules",
				Kind:              evidence.KindAlertState,
				ObservedAt:        env.collectedAt,
				RetrievedAt:       env.retrievedAt,
				Summary:           "rule evaluation state " + health,
				Severity:          ruleSeverity(health),
				Freshness:         evidence.FreshnessUnknown,
				Attributes:        attributes,
				Truncated:         cut,
				RedactionsApplied: redactions,
				Untrusted:         true,
			})
		}
	}
	return items, len(missing), env.partial, nil
}

func normalizeRuleHealth(value string) string {
	switch value {
	case "ok", "err", "unknown":
		return value
	}
	return "unknown"
}

func ruleType(value string) string {
	switch value {
	case "alerting", "recording":
		return value
	}
	return "unknown"
}

func ruleSeverity(health string) evidence.Severity {
	if health == "err" {
		return evidence.SeverityWarning
	}
	return evidence.SeverityUnknown
}

// alertRecord holds the alert fields that the evidence keeps. An annotation is
// free text of the rule author, so the adapter does not decode it.
type alertRecord struct {
	Labels   map[string]string `json:"labels"`
	State    string            `json:"state"`
	ActiveAt string            `json:"activeAt"`
	Value    string            `json:"value"`
}

// alertItems reads the current alerts of the configured rules. Each alert keeps
// its activeAt as the event time and its upstream state as the severity source.
func (c *Client) alertItems(ctx context.Context, serviceID string, ref config.PrometheusRef) ([]evidence.Item, int, bool, bool, error) {
	env, err := c.getEnvelope(ctx, "/api/v1/alerts")
	if err != nil {
		return nil, 0, false, false, err
	}
	now := env.retrievedAt
	var data struct {
		Alerts *[]json.RawMessage `json:"alerts"`
	}
	if err := json.Unmarshal(env.data, &data); err != nil {
		return nil, 0, false, false, fmt.Errorf("prometheus: decode alerts: %w", err)
	}
	if data.Alerts == nil {
		return nil, 0, false, false, errors.New("prometheus: the response has no alert list")
	}
	var items []evidence.Item
	discarded, truncated := 0, false
	for _, entry := range *data.Alerts {
		var record alertRecord
		if err := json.Unmarshal(entry, &record); err != nil {
			discarded++
			continue
		}
		// Prometheus gives an alert the name of its rule.
		rule := record.Labels["alertname"]
		if !slices.Contains(ref.Rules, rule) {
			continue
		}
		activeAt, err := time.Parse(time.RFC3339Nano, record.ActiveAt)
		activeAt = activeAt.UTC()
		if err != nil || activeAt.IsZero() || !encodableTime(activeAt) {
			discarded++
			continue
		}
		state := normalizeAlertState(record.State)
		name, redactions, cut := redaction.ApplyAndTruncate(c.Redact, rule, ruleNameLimit)
		attributes := map[string]any{
			"name":              name,
			"state":             state,
			"source_time_known": true,
			"source_zone_known": true,
		}
		if labels := c.labelValues(record.Labels, ref.Labels); len(labels) > 0 {
			out := make(map[string]string, len(labels))
			for name, value := range labels {
				out[name] = value.value
				redactions += value.redactions
				cut = cut || value.truncated
			}
			attributes["labels"] = out
		}
		if record.Value != "" {
			if valueState, _, ok := classifyValue(record.Value); ok {
				text, applied, textCut := redaction.ApplyAndTruncate(c.Redact, redaction.SanitizeControl(record.Value), valueTextLimit)
				attributes["value"] = text
				attributes["value_state"] = valueState
				redactions += applied
				cut = cut || textCut
			}
		}
		truncated = truncated || cut
		items = append(items, evidence.Item{
			ID:                evidence.NewOpaqueID("ev"),
			ServiceID:         serviceID,
			Source:            Kind,
			SourceID:          "alerts",
			Kind:              evidence.KindAlertState,
			ObservedAt:        activeAt,
			RetrievedAt:       now,
			Summary:           "alert state " + state,
			Severity:          alertSeverity(state),
			Freshness:         evidence.ComputeFreshness(activeAt, now),
			Attributes:        attributes,
			Truncated:         cut,
			RedactionsApplied: redactions,
			Untrusted:         true,
		})
	}
	return items, discarded, truncated, env.partial, nil
}

func normalizeAlertState(value string) string {
	switch value {
	case "firing", "pending", "inactive":
		return value
	}
	return "unknown"
}

func alertSeverity(state string) evidence.Severity {
	switch state {
	case "firing":
		return evidence.SeverityError
	case "pending":
		return evidence.SeverityWarning
	case "inactive":
		return evidence.SeverityInfo
	}
	return evidence.SeverityUnknown
}

func orderItems(items []evidence.Item) {
	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].ObservedAt.Equal(items[j].ObservedAt) {
			return items[i].ObservedAt.Before(items[j].ObservedAt)
		}
		if items[i].SourceID != items[j].SourceID {
			return items[i].SourceID < items[j].SourceID
		}
		return items[i].Summary < items[j].Summary
	})
	for index := range items {
		items[index].Order = index
	}
}

func setOf(values []string) map[string]bool {
	out := make(map[string]bool, len(values))
	for _, value := range values {
		out[value] = true
	}
	return out
}

func parseSampleTime(number json.Number) (time.Time, error) {
	raw := number.String()
	negative := false
	if strings.HasPrefix(raw, "-") {
		negative = true
		raw = raw[1:]
	}
	whole, fraction := raw, ""
	if index := strings.IndexByte(raw, '.'); index >= 0 {
		whole, fraction = raw[:index], raw[index+1:]
	}
	if whole == "" || strings.ContainsAny(whole, "eE") {
		return time.Time{}, errors.New("timestamp")
	}
	seconds, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return time.Time{}, err
	}
	if len(fraction) > 9 {
		fraction = fraction[:9]
	}
	for len(fraction) < 9 {
		fraction += "0"
	}
	nanos := int64(0)
	if fraction != "" {
		nanos, err = strconv.ParseInt(fraction, 10, 64)
		if err != nil {
			return time.Time{}, err
		}
	}
	if negative {
		seconds, nanos = -seconds, -nanos
	}
	at := time.Unix(seconds, nanos).UTC()
	if !encodableTime(at) {
		return time.Time{}, errors.New("timestamp")
	}
	return at, nil
}

// encodableTime reports a time that JSON can hold. One other time makes the
// complete tool response unencodable.
func encodableTime(at time.Time) bool {
	return at.Year() >= 1 && at.Year() <= 9999
}

// missingValue reports an absent or a null JSON value.
func missingValue(raw json.RawMessage) bool {
	return len(raw) == 0 || string(raw) == "null"
}
