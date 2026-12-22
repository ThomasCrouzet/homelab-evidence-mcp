// Package opensearch reads cluster health and one fixed search from OpenSearch.
// All reads use HTTP GET. No read changes state.
package opensearch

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
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// Kind is the source kind of this adapter.
const Kind evidence.SourceKind = "opensearch"

// RootPath, HealthPath, and SearchSuffix are the fixed GET routes.
const (
	RootPath     = "/"
	HealthPath   = "/_cluster/health"
	SearchSuffix = "/_search"
)

// Product names the declared upstream product of a binding.
const (
	ProductOpensearch    = "opensearch"
	ProductElasticsearch = "elasticsearch"
)

const (
	defaultSize           = 100
	defaultTimeout        = time.Second
	defaultTerminateAfter = 10000
	trackTotalHitsLimit   = "10000"
	maxAttributeRunes     = 128
	// maxSeverityElements bounds the elements of one array in the severity
	// walk. maxSeverityDepth bounds the object and array levels of the walk.
	maxSeverityElements = 16
	maxSeverityDepth    = 6
)

// commonSeverityFields are the common names of a severity field. The adapter
// reads one only when the binding allowlists the same name. The list holds the
// dotted form of the Elastic Common Schema log.level field, and the usual names
// of the OpenTelemetry, Python logging, and Serilog models.
var commonSeverityFields = []string{"log.level", "log_level", "loglevel", "severity_text", "levelname", "@level"}

var (
	structuredLevelRe = regexp.MustCompile(`(?i)(?:^|[\s,;{])\s*"?(?:level|severity|lvl)"?\s*[=:]\s*"?([a-z]+)"?`)
	negatedIssueRe    = regexp.MustCompile(`(?i)\b(?:no|not|zero|without)\s+(?:errors?|warnings?|failures?)\b`)
	errorWordRe       = regexp.MustCompile(`(?i)\b(?:error|err|failed|failure|fatal|panic|critical|exception|timeout|refused)\b`)
	warningWordRe     = regexp.MustCompile(`(?i)\b(?:warn|warning|slow|retry|degraded)\b`)
)

// Client reads one OpenSearch source.
type Client struct {
	HTTP         *httpx.LockedClient
	DestName     string
	Headers      map[string]string
	Redact       *redaction.Engine
	Now          func() time.Time
	MaxLineBytes int
	MaxItems     int

	keyOnce sync.Once
	key     []byte
}

// Binding holds the fixed search of one service binding.
type Binding struct {
	Indices        []string
	Query          string
	TimeField      string
	MessageField   string
	SeverityField  string
	Product        string
	Fields         []string
	Size           int
	Timeout        time.Duration
	TerminateAfter int
	MaxWindow      time.Duration
}

// Options holds one bounded search.
type Options struct {
	ServiceID string
	Binding   Binding
	Start     time.Time
	End       time.Time
	Limit     int
	// Text and Regex filter the returned records locally, on the redacted
	// message and before the line cut. They never reach the server.
	Text  string
	Regex string
}

// Result states what one read gave and what it left out.
type Result struct {
	Items             []evidence.Item
	Discarded         int
	Truncated         bool
	UpstreamTruncated bool
	Partial           bool
	WindowClamped     bool
	// FilterBounded reports a local filter that saw one bounded page while
	// the search holds more hits. A hit outside the page is then unknown.
	FilterBounded bool
}

// statusError is a non-200 answer of one fixed route. It never carries the body.
type statusError struct {
	code int
}

func (e *statusError) Error() string {
	if e.code == http.StatusUnauthorized || e.code == http.StatusForbidden {
		return fmt.Sprintf("opensearch authentication failed with HTTP %d", e.code)
	}
	return fmt.Sprintf("opensearch answered HTTP %d", e.code)
}

// Reason gives the outcome reason of the status error.
func (e *statusError) Reason() string {
	if e.code == http.StatusUnauthorized || e.code == http.StatusForbidden {
		return "authentication_failed"
	}
	return "upstream_error"
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

func (c *Client) redact(s string) (string, int) {
	if c.Redact == nil {
		return redaction.SanitizeControl(s), 0
	}
	return c.Redact.Apply(s)
}

// opaque returns the keyed opaque identifier of one hit. The value never shows
// the upstream index or document id.
func (c *Client) opaque(index, id, at string) string {
	c.keyOnce.Do(func() {
		c.key = make([]byte, 32)
		if _, err := rand.Read(c.key); err != nil {
			sum := sha256.Sum256([]byte("opensearch:" + c.DestName))
			c.key = sum[:]
		}
	})
	mac := hmac.New(sha256.New, c.key)
	_, _ = mac.Write([]byte(index + "\x00" + id + "\x00" + at))
	return "doc_" + hex.EncodeToString(mac.Sum(nil)[:8])
}

// get reads one fixed route with GET and never stores the response body.
func (c *Client) get(ctx context.Context, path string) ([]byte, time.Time, time.Time, error) {
	if c.HTTP == nil || c.DestName == "" {
		return nil, time.Time{}, time.Time{}, errors.New("the opensearch adapter has no destination")
	}
	headers := make(map[string]string, len(c.Headers)+1)
	for name, value := range c.Headers {
		headers[name] = value
	}
	headers["Accept"] = "application/json"
	resp, body, err := c.HTTP.Get(httpx.WithoutStore(ctx), c.DestName, path, headers) //nolint:bodyclose
	if err != nil {
		return nil, time.Time{}, time.Time{}, err
	}
	retrievedAt := c.now()
	if resp == nil {
		return nil, time.Time{}, time.Time{}, errors.New("the opensearch read got no response")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, time.Time{}, time.Time{}, &statusError{code: resp.StatusCode}
	}
	collectedAt := httpx.CollectionTime(resp, retrievedAt)
	if collectedAt.After(retrievedAt) {
		collectedAt = retrievedAt
	}
	return body, collectedAt, retrievedAt, nil
}

// elasticTagline is the positive product marker of Elasticsearch. The root
// document of the release writes this exact text (MainResponse.java:80 at
// 8.15.0 and :81 at 9.6.0). OpenSearch writes another tagline.
const elasticTagline = "You Know, for Search"

// The proven range is the release range that the three routes were read
// against: 8.15.0 through 9.6.0.
const (
	elasticMinMajor = 8
	elasticMinMinor = 15
	elasticMaxMajor = 9
	elasticMaxMinor = 6
)

// checkProduct reads the root document and refuses a server that proves it is
// not the declared product. proven is false for a release outside the range
// that the adapter was read against. The check uses one bounded GET and the
// error carries no response content.
func (c *Client) checkProduct(ctx context.Context, product string) (proven bool, err error) {
	body, _, _, err := c.get(ctx, RootPath)
	if err != nil {
		return false, err
	}
	var root struct {
		Tagline *string `json:"tagline"`
		Version *struct {
			Distribution *string `json:"distribution"`
			Number       *string `json:"number"`
		} `json:"version"`
	}
	if err := json.Unmarshal(body, &root); err != nil {
		return false, errors.New("opensearch refused the source: the root document is not JSON")
	}
	if product == ProductElasticsearch {
		if root.Version == nil || root.Version.Number == nil || root.Tagline == nil || *root.Tagline != elasticTagline {
			return false, errors.New("opensearch refused the source: the server is not Elasticsearch")
		}
		if root.Version.Distribution != nil && *root.Version.Distribution != "" && *root.Version.Distribution != ProductElasticsearch {
			return false, errors.New("opensearch refused the source: the server is not Elasticsearch")
		}
		return elasticVersionProven(*root.Version.Number), nil
	}
	if root.Version == nil || root.Version.Distribution == nil || *root.Version.Distribution != ProductOpensearch {
		return false, errors.New("opensearch refused the source: the server is not OpenSearch")
	}
	return true, nil
}

// elasticVersionProven reports whether a version number is inside the proven
// range. A version outside the range keeps its read and is reported as a
// partial read.
func elasticVersionProven(number string) bool {
	parts := strings.SplitN(strings.TrimSpace(number), ".", 3)
	if len(parts) < 2 {
		return false
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return false
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil {
		return false
	}
	if major < elasticMinMajor || major > elasticMaxMajor {
		return false
	}
	if major == elasticMinMajor && minor < elasticMinMinor {
		return false
	}
	if major == elasticMaxMajor && minor > elasticMaxMinor {
		return false
	}
	return true
}

// healthBody gives the fields that the cluster health endpoint writes. Each
// pointer separates an absent or null field from a zero value.
type healthBody struct {
	Status                    *string  `json:"status"`
	TimedOut                  *bool    `json:"timed_out"`
	NumberOfNodes             *int64   `json:"number_of_nodes"`
	NumberOfDataNodes         *int64   `json:"number_of_data_nodes"`
	DiscoveredClusterManager  *bool    `json:"discovered_cluster_manager"`
	ActivePrimaryShards       *int64   `json:"active_primary_shards"`
	ActiveShards              *int64   `json:"active_shards"`
	RelocatingShards          *int64   `json:"relocating_shards"`
	InitializingShards        *int64   `json:"initializing_shards"`
	UnassignedShards          *int64   `json:"unassigned_shards"`
	DelayedUnassignedShards   *int64   `json:"delayed_unassigned_shards"`
	NumberOfPendingTasks      *int64   `json:"number_of_pending_tasks"`
	NumberOfInFlightFetch     *int64   `json:"number_of_in_flight_fetch"`
	TaskMaxWaitingInQueue     *int64   `json:"task_max_waiting_in_queue_millis"`
	ActiveShardsPercentNumber *float64 `json:"active_shards_percent_as_number"`
}

// Snapshot reads cluster health and gives one resource_state item.
func (c *Client) Snapshot(ctx context.Context, serviceID string, product string) (Result, error) {
	var result Result
	proven, err := c.checkProduct(ctx, product)
	if err != nil {
		return result, err
	}
	if !proven {
		result.Partial = true
	}
	query := url.Values{}
	query.Set("level", "cluster")
	query.Set("timeout", strconv.FormatInt(defaultTimeout.Milliseconds(), 10)+"ms")
	body, collectedAt, retrievedAt, err := c.get(ctx, HealthPath+"?"+query.Encode())
	if err != nil {
		return result, err
	}
	var health healthBody
	if err := json.Unmarshal(body, &health); err != nil {
		return result, errors.New("opensearch health response has an unexpected shape")
	}
	if health.Status == nil {
		result.Partial = true
		return result, nil
	}
	if health.TimedOut == nil || health.NumberOfNodes == nil || health.NumberOfDataNodes == nil ||
		health.ActivePrimaryShards == nil || health.ActiveShards == nil || health.RelocatingShards == nil ||
		health.InitializingShards == nil || health.UnassignedShards == nil || health.DelayedUnassignedShards == nil {
		result.Partial = true
	}
	if health.TimedOut != nil && *health.TimedOut {
		result.Partial = true
	}
	status := strings.ToLower(strings.TrimSpace(*health.Status))
	severity := evidence.SeverityUnknown
	switch status {
	case "green":
		severity = evidence.SeverityInfo
	case "yellow":
		severity = evidence.SeverityWarning
	case "red":
		severity = evidence.SeverityError
	default:
		status = "unknown"
		result.Partial = true
	}
	attrs := map[string]any{"status": status, "source_time_known": false}
	if health.TimedOut != nil {
		attrs["timed_out"] = *health.TimedOut
	}
	addInt := func(name string, value *int64) {
		if value != nil {
			attrs[name] = *value
		}
	}
	addInt("number_of_nodes", health.NumberOfNodes)
	addInt("number_of_data_nodes", health.NumberOfDataNodes)
	addInt("active_primary_shards", health.ActivePrimaryShards)
	addInt("active_shards", health.ActiveShards)
	addInt("relocating_shards", health.RelocatingShards)
	addInt("initializing_shards", health.InitializingShards)
	addInt("unassigned_shards", health.UnassignedShards)
	addInt("delayed_unassigned_shards", health.DelayedUnassignedShards)
	addInt("number_of_pending_tasks", health.NumberOfPendingTasks)
	addInt("number_of_in_flight_fetch", health.NumberOfInFlightFetch)
	addInt("task_max_waiting_in_queue_millis", health.TaskMaxWaitingInQueue)
	if health.DiscoveredClusterManager != nil {
		attrs["discovered_cluster_manager"] = *health.DiscoveredClusterManager
	}
	percentKnown := false
	if health.ActiveShardsPercentNumber != nil && !math.IsNaN(*health.ActiveShardsPercentNumber) && !math.IsInf(*health.ActiveShardsPercentNumber, 0) {
		attrs["active_shards_percent_as_number"] = *health.ActiveShardsPercentNumber
		percentKnown = true
	}
	summary := "Cluster health is " + status + "."
	if status == "red" {
		summary += " Search requests may return incomplete results."
	}
	if health.UnassignedShards != nil {
		summary += fmt.Sprintf(" Unassigned shards: %d.", *health.UnassignedShards)
	}
	if percentKnown {
		summary += fmt.Sprintf(" Active shards: %.1f%%.", *health.ActiveShardsPercentNumber)
	}
	cleanSummary, summaryTruncated := c.cleanText(summary, 200)
	item := evidence.Item{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   serviceID,
		Source:      Kind,
		SourceID:    "health",
		Kind:        evidence.KindResourceState,
		ObservedAt:  collectedAt,
		RetrievedAt: retrievedAt,
		Summary:     cleanSummary,
		Severity:    severity,
		Attributes:  attrs,
		Truncated:   summaryTruncated,
		Freshness:   evidence.ComputeFreshness(collectedAt, retrievedAt),
		Order:       1,
		Untrusted:   true,
	}
	result.Items = []evidence.Item{item}
	return result, nil
}

type shardCounts struct {
	Total      *int64 `json:"total"`
	Successful *int64 `json:"successful"`
	Skipped    *int64 `json:"skipped"`
	Failed     *int64 `json:"failed"`
}

type totalHits struct {
	Value    *int64  `json:"value"`
	Relation *string `json:"relation"`
}

type hitBody struct {
	Index  *string                    `json:"_index"`
	ID     *string                    `json:"_id"`
	Source map[string]json.RawMessage `json:"_source"`
}

type hitsBody struct {
	Total *totalHits         `json:"total"`
	Max   *float64           `json:"max_score"`
	Hits  *[]json.RawMessage `json:"hits"`
}

type searchBody struct {
	TimedOut        *bool        `json:"timed_out"`
	TerminatedEarly *bool        `json:"terminated_early"`
	Shards          *shardCounts `json:"_shards"`
	Hits            *hitsBody    `json:"hits"`
}

// Window reads the fixed search over the configured indices and window.
func (c *Client) Window(ctx context.Context, opts Options) (Result, error) {
	var result Result
	binding := opts.Binding
	if len(binding.Indices) == 0 {
		return result, errors.New("the opensearch binding has no search")
	}
	filter, err := newRecordFilter(opts.Text, opts.Regex)
	if err != nil {
		return result, err
	}
	proven, err := c.checkProduct(ctx, binding.Product)
	if err != nil {
		return result, err
	}
	if !proven {
		result.Partial = true
	}
	// The query sends milliseconds, so the local check uses the same bounds.
	start, end := opts.Start.UTC().Truncate(time.Millisecond), opts.End.UTC().Truncate(time.Millisecond)
	maxWindow := binding.MaxWindow
	if maxWindow <= 0 {
		maxWindow = 24 * time.Hour
	}
	if end.Before(start) {
		return result, errors.New("the opensearch window ends before it starts")
	}
	if end.Sub(start) > maxWindow {
		start = end.Add(-maxWindow)
		result.WindowClamped = true
	}
	limit := binding.Size
	if limit <= 0 {
		limit = defaultSize
	}
	if c.MaxItems > 0 && c.MaxItems < limit {
		limit = c.MaxItems
	}
	keep := limit
	if opts.Limit > 0 && opts.Limit < keep {
		keep = opts.Limit
	}
	// A local filter reads the full page of the binding, and the caller limit
	// then counts the matching records.
	if !filter.active() {
		limit = keep
	}
	timeout := binding.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	terminate := binding.TerminateAfter
	if terminate <= 0 {
		terminate = defaultTerminateAfter
	}
	segments := make([]string, 0, len(binding.Indices))
	for _, index := range binding.Indices {
		if index == "*" || index == "_all" || strings.HasPrefix(index, "_") {
			return result, errors.New("the opensearch binding names an unsafe index")
		}
		segments = append(segments, url.PathEscape(index))
	}
	path := "/" + strings.Join(segments, ",") + SearchSuffix
	timeRange := fmt.Sprintf(`%s:["%s" TO "%s"]`, binding.TimeField,
		start.Format("2006-01-02T15:04:05.000Z"), end.Format("2006-01-02T15:04:05.000Z"))
	query := url.Values{}
	query.Set("q", "("+strings.TrimSpace(binding.Query)+") AND "+timeRange)
	query.Set("size", strconv.Itoa(limit+1))
	query.Set("sort", binding.TimeField+":desc")
	// OpenSearch refuses a fractional time value such as 1.5s.
	query.Set("timeout", strconv.FormatInt(timeout.Milliseconds(), 10)+"ms")
	query.Set("terminate_after", strconv.Itoa(terminate))
	query.Set("track_total_hits", trackTotalHitsLimit)
	query.Set("_source", strings.Join(binding.Fields, ","))
	body, _, retrievedAt, err := c.get(ctx, path+"?"+query.Encode())
	if err != nil {
		return result, err
	}
	var decoded searchBody
	if err := json.Unmarshal(body, &decoded); err != nil {
		return result, errors.New("opensearch search response has an unexpected shape")
	}
	if decoded.TimedOut == nil || decoded.Shards == nil || decoded.Hits == nil || decoded.Hits.Hits == nil {
		result.Partial = true
		return result, nil
	}
	if *decoded.TimedOut {
		result.Partial = true
	}
	if decoded.TerminatedEarly != nil && *decoded.TerminatedEarly {
		result.UpstreamTruncated = true
	}
	if decoded.Shards.Failed == nil || decoded.Shards.Total == nil || decoded.Shards.Successful == nil || decoded.Shards.Skipped == nil {
		result.Partial = true
	} else if *decoded.Shards.Failed > 0 || *decoded.Shards.Total == 0 {
		// An index pattern without a match searches no shard and gives no error.
		result.Partial = true
	}
	if decoded.Hits.Total == nil || decoded.Hits.Total.Value == nil || decoded.Hits.Total.Relation == nil {
		result.Partial = true
	} else {
		switch *decoded.Hits.Total.Relation {
		case "eq":
		case "gte":
			result.UpstreamTruncated = true
		default:
			return result, errors.New("opensearch search response has an unknown total relation")
		}
		if *decoded.Hits.Total.Value < 0 {
			result.Partial = true
		}
	}
	// A local filter sees only the returned page. When the search holds more
	// hits than the page, a record outside the page is unknown.
	pageHits := len(*decoded.Hits.Hits)
	pageBounded := pageHits > limit
	if decoded.Hits.Total != nil && decoded.Hits.Total.Value != nil && *decoded.Hits.Total.Value > int64(pageHits) {
		pageBounded = true
	}
	if decoded.Hits.Total != nil && decoded.Hits.Total.Relation != nil && *decoded.Hits.Total.Relation == "gte" {
		pageBounded = true
	}
	if filter.active() && pageBounded {
		result.FilterBounded = true
	}
	allowed := make(map[string]bool, len(binding.Fields))
	for _, field := range binding.Fields {
		allowed[field] = true
	}
	maxLine := c.MaxLineBytes
	if maxLine <= 0 {
		maxLine = 8192
	}
	type candidate struct {
		item  evidence.Item
		at    time.Time
		order int
	}
	var candidates []candidate
	for position, raw := range *decoded.Hits.Hits {
		if position > limit {
			break
		}
		var hit hitBody
		if err := json.Unmarshal(raw, &hit); err != nil {
			result.Discarded++
			continue
		}
		if hit.Source == nil {
			result.Discarded++
			continue
		}
		at, ok := sourceTime(sourceValue(hit.Source, binding.TimeField))
		if !ok {
			result.Discarded++
			continue
		}
		// The index compares milliseconds, and _source can hold a finer time.
		if indexed := at.Truncate(time.Millisecond); indexed.Before(start) || indexed.After(end) {
			// The server applies the same window, so this time is misread. An
			// epoch in seconds is one example.
			result.Partial = true
			continue
		}
		messageRaw := sourceValue(hit.Source, binding.MessageField)
		if messageRaw == nil {
			result.Discarded++
			continue
		}
		var message string
		if err := json.Unmarshal(messageRaw, &message); err != nil || strings.TrimSpace(message) == "" {
			result.Discarded++
			continue
		}
		line, rn := c.redact(redaction.SanitizeControl(message))
		line = redaction.NeutralizeInstructionLike(line)
		// The local filter reads the redacted message before the line cut, so
		// an argument cannot probe a value that the redaction removed.
		if !filter.matches(line) {
			continue
		}
		line, lineTruncated := redaction.TruncateBytes(line, maxLine)
		summary, summaryTruncated := c.cleanText(line, 200)
		severity, severitySource, severityField := severityFor(hit.Source, allowed, binding.MessageField, binding.SeverityField, line)
		attrs := map[string]any{
			"line":              line,
			"severity_source":   severitySource,
			"source_time_known": true,
			"source_zone_known": true,
		}
		if severityField != "" {
			attrs["severity_field"] = severityField
		}
		redactions := rn
		truncated := lineTruncated || summaryTruncated
		for _, field := range binding.Fields {
			if field == binding.MessageField {
				continue
			}
			rawValue := sourceValue(hit.Source, field)
			if rawValue == nil || string(rawValue) == "null" {
				continue
			}
			value, cut := c.attribute(rawValue)
			redactions += cut
			value, attrCut := redaction.Truncate(value, maxAttributeRunes)
			truncated = truncated || attrCut
			attrs["field_"+field] = redaction.SanitizeControl(value)
		}
		index, id := "", ""
		if hit.Index != nil {
			index = *hit.Index
		}
		if hit.ID != nil {
			id = *hit.ID
		}
		candidates = append(candidates, candidate{
			at:    at,
			order: position,
			item: evidence.Item{
				ID:                evidence.NewOpaqueID("ev"),
				ServiceID:         opts.ServiceID,
				Source:            Kind,
				SourceID:          c.opaque(index, id, at.Format(time.RFC3339Nano)),
				Kind:              evidence.KindLogLine,
				ObservedAt:        at,
				RetrievedAt:       retrievedAt,
				WindowStart:       timePtr(start),
				WindowEnd:         timePtr(end),
				Summary:           summary,
				Severity:          severity,
				Attributes:        attrs,
				Truncated:         truncated,
				RedactionsApplied: redactions,
				Freshness:         evidence.ComputeFreshness(at, retrievedAt),
				Untrusted:         true,
			},
		})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if !candidates[i].at.Equal(candidates[j].at) {
			return candidates[i].at.Before(candidates[j].at)
		}
		return candidates[i].order < candidates[j].order
	})
	if len(candidates) > keep {
		candidates = candidates[len(candidates)-keep:]
		result.Truncated = true
	}
	result.Items = make([]evidence.Item, 0, len(candidates))
	for index, entry := range candidates {
		entry.item.Order = index + 1
		result.Items = append(result.Items, entry.item)
	}
	if result.Discarded > 0 {
		result.Partial = true
	}
	return result, nil
}

// sourceValue reads one field path of a _source object. The _source filter takes
// a dotted path, and the object keeps the form that the client indexed: one
// dotted key, nested objects, or a mix. The longest literal key has priority. An
// absent path gives nil.
func sourceValue(source map[string]json.RawMessage, path string) json.RawMessage {
	if raw, ok := source[path]; ok {
		return raw
	}
	for cut := strings.LastIndexByte(path, '.'); cut > 0; cut = strings.LastIndexByte(path[:cut], '.') {
		raw, ok := source[path[:cut]]
		if !ok {
			continue
		}
		var nested map[string]json.RawMessage
		if json.Unmarshal(raw, &nested) != nil {
			continue
		}
		if value := sourceValue(nested, path[cut+1:]); value != nil {
			return value
		}
	}
	return nil
}

// attribute turns one allowlisted source value into bounded text.
func (c *Client) attribute(raw json.RawMessage) (string, int) {
	var text string
	if len(raw) > 0 && raw[0] == '"' {
		if err := json.Unmarshal(raw, &text); err != nil {
			return "", 0
		}
	} else {
		var compact bytes.Buffer
		if err := json.Compact(&compact, raw); err != nil {
			return "", 0
		}
		text = compact.String()
	}
	text = redaction.SanitizeControl(text)
	text, n := c.redact(text)
	text = redaction.NeutralizeInstructionLike(text)
	return text, n
}

// cleanText sanitizes, redacts, and cuts one text value.
func (c *Client) cleanText(s string, maxRunes int) (string, bool) {
	s = redaction.SanitizeControl(s)
	cleaned, _ := c.redact(s)
	cleaned = redaction.NeutralizeInstructionLike(cleaned)
	if utf8.RuneCountInString(cleaned) > maxRunes {
		cleaned, _ = redaction.Truncate(cleaned, maxRunes)
		return cleaned, true
	}
	return redaction.SanitizeControl(cleaned), false
}

// sourceTime reads one event time. A string needs a zone. A number is an
// epoch in milliseconds. A time outside the years 1 to 9999 is invalid.
func sourceTime(raw json.RawMessage) (time.Time, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return time.Time{}, false
	}
	if raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return time.Time{}, false
		}
		at, err := time.Parse(time.RFC3339Nano, text)
		if err != nil {
			return time.Time{}, false
		}
		if at.Year() < 1 || at.Year() > 9999 {
			return time.Time{}, false
		}
		return at.UTC(), true
	}
	millis, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	at := time.UnixMilli(millis).UTC()
	if at.Year() < 1 || at.Year() > 9999 {
		return time.Time{}, false
	}
	return at, true
}

func severityFor(source map[string]json.RawMessage, allowed map[string]bool, messageField, configured, line string) (evidence.Severity, string, string) {
	for _, name := range severityNames(configured) {
		if !allowed[name] || name == messageField {
			continue
		}
		severity, found, certain := severityAtPath(source, name)
		if !found {
			continue
		}
		// The two present names keep the present output and state no path.
		state := name
		if name == "level" || name == "severity" {
			state = ""
		}
		if !certain {
			return evidence.SeverityUnknown, "field", state
		}
		return severity, "field", state
	}
	if match := structuredLevelRe.FindStringSubmatch(line); match != nil {
		if severity, known := severityFromLevel(match[1]); known {
			return severity, "structured", ""
		}
		return evidence.SeverityUnknown, "structured", ""
	}
	stripped := negatedIssueRe.ReplaceAllString(line, " ")
	switch {
	case errorWordRe.MatchString(stripped):
		return evidence.SeverityError, "text", ""
	case warningWordRe.MatchString(stripped):
		return evidence.SeverityWarning, "text", ""
	default:
		return evidence.SeverityInfo, "text", ""
	}
}

// severityNames gives the field paths that can hold the severity, in read
// order: the configured name, the two present names, and the common names.
func severityNames(configured string) []string {
	names := make([]string, 0, len(commonSeverityFields)+2)
	if configured != "" {
		names = append(names, configured)
	}
	names = append(names, "level", "severity")
	return append(names, commonSeverityFields...)
}

// severityAtPath reads one dotted field path. found is false when the path
// holds no text. certain is false when the walk stopped at a bound, when the
// values disagree, or when one value is not a known severity.
func severityAtPath(source map[string]json.RawMessage, path string) (severity evidence.Severity, found, certain bool) {
	var values []json.RawMessage
	complete := severityMapValues(source, strings.Split(path, "."), 0, &values)
	if len(values) == 0 {
		if complete {
			return evidence.SeverityUnknown, false, true
		}
		// The walk stopped at a bound, so the path can hold a value that the
		// adapter did not read.
		return evidence.SeverityUnknown, true, false
	}
	severity = evidence.SeverityUnknown
	for index, raw := range values {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return evidence.SeverityUnknown, true, false
		}
		next, known := severityFromLevel(text)
		if !known || (index > 0 && next != severity) {
			return evidence.SeverityUnknown, true, false
		}
		severity = next
	}
	if !complete {
		return evidence.SeverityUnknown, true, false
	}
	return severity, true, true
}

// severityMapValues starts the severity walk at a _source object. The client can
// index one dotted key, nested objects, or a mix, so the longest literal key has
// priority. A cut by a bound reports false.
func severityMapValues(object map[string]json.RawMessage, segments []string, depth int, out *[]json.RawMessage) bool {
	if depth > maxSeverityDepth {
		return false
	}
	if len(segments) == 0 {
		return true
	}
	for cut := len(segments); cut > 0; cut-- {
		child, ok := object[strings.Join(segments[:cut], ".")]
		if !ok {
			continue
		}
		return severityValues(child, segments[cut:], depth+1, out)
	}
	return true
}

// severityValues walks one path value through objects and arrays. An array of
// objects gives one value for each element. The walk reads at most
// maxSeverityElements elements of one array and stops after maxSeverityDepth
// levels. A cut by a bound reports false.
func severityValues(node json.RawMessage, segments []string, depth int, out *[]json.RawMessage) bool {
	if depth > maxSeverityDepth {
		return false
	}
	node = bytes.TrimSpace(node)
	if len(node) == 0 || string(node) == "null" {
		return true
	}
	if node[0] == '[' {
		var items []json.RawMessage
		if json.Unmarshal(node, &items) != nil {
			return true
		}
		complete := true
		for index, item := range items {
			if index >= maxSeverityElements {
				return false
			}
			if !severityValues(item, segments, depth+1, out) {
				complete = false
			}
		}
		return complete
	}
	if len(segments) == 0 {
		if node[0] == '"' {
			*out = append(*out, node)
		}
		return true
	}
	if node[0] != '{' {
		return true
	}
	var nested map[string]json.RawMessage
	if json.Unmarshal(node, &nested) != nil {
		return true
	}
	return severityMapValues(nested, segments, depth, out)
}

func severityFromLevel(value string) (evidence.Severity, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "trace", "debug", "info", "notice":
		return evidence.SeverityInfo, true
	case "warn", "warning":
		return evidence.SeverityWarning, true
	case "error", "err":
		return evidence.SeverityError, true
	case "fatal", "crit", "critical", "panic":
		return evidence.SeverityCritical, true
	default:
		return evidence.SeverityUnknown, false
	}
}

func timePtr(t time.Time) *time.Time {
	t = t.UTC()
	return &t
}

// recordFilter applies the text and regex arguments to the redacted message.
// It uses the checks and the limits of the Loki selector.
type recordFilter struct {
	text  string
	regex *regexp.Regexp
}

// newRecordFilter checks the arguments and builds the filter.
func newRecordFilter(text, rx string) (recordFilter, error) {
	filter := recordFilter{}
	if text != "" {
		if hasControlText(text) {
			return filter, errors.New("search text must be single-line")
		}
		if len(text) > 200 {
			return filter, errors.New("search text too long")
		}
		filter.text = text
	}
	if rx != "" {
		if hasControlText(rx) {
			return filter, errors.New("search regex must be single-line")
		}
		if len(rx) > 200 {
			return filter, errors.New("search regex too long")
		}
		compiled, err := regexp.Compile(rx)
		if err != nil {
			return filter, errors.New("invalid search regex")
		}
		// Refuse an abnormally complex expression as a precaution.
		if strings.Count(rx, "+")+strings.Count(rx, "*") > 8 {
			return filter, errors.New("search regex too complex")
		}
		filter.regex = compiled
	}
	return filter, nil
}

// active reports whether an argument filters the records.
func (f recordFilter) active() bool {
	return f.text != "" || f.regex != nil
}

// matches reports whether the redacted message passes the filter.
func (f recordFilter) matches(line string) bool {
	if f.text != "" && !strings.Contains(line, f.text) {
		return false
	}
	if f.regex != nil && !f.regex.MatchString(line) {
		return false
	}
	return true
}

// hasControlText reports a control character in a filter argument.
func hasControlText(value string) bool {
	for _, r := range value {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}
