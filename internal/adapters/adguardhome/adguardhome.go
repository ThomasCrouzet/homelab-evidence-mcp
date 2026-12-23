// Package adguardhome contains the read-only AdGuard Home adapter.
//
// The adapter reads DNS status and statistics through fixed GET routes. An
// operator can enable a bounded query-log read in the service binding. The
// query log is household browsing history, so the adapter hashes domains and
// clients and drops answers, upstreams, rules, whois, and names.
package adguardhome

import (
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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// Kind is the source kind of this adapter.
const Kind evidence.SourceKind = "adguard_home"

const (
	statusPath   = "/control/status"
	statsPath    = "/control/stats"
	queryLogPath = "/control/querylog"

	defaultMaxItems = 200
	summaryMax      = 256
	maxPages        = 2
	maxEpochMillis  = 253402300799000
)

// Options holds the query-log settings of one binding.
type Options struct {
	QueryLog       bool
	QueryLogLimit  int
	QueryLogWindow time.Duration
	QueryLogReason string
}

// Result is one read with its coverage counters.
type Result struct {
	Items []evidence.Item
	// Partial reports that one route failed or lacks a state field while other
	// data answered.
	Partial bool
	// Discarded counts query-log records without a usable time.
	Discarded int
	// Truncated reports that a bound dropped records, or that the query-log
	// paging cannot prove that it read every record of the window.
	Truncated bool
	// RetentionLimited reports that the query-log read cannot prove full
	// coverage of the requested window.
	RetentionLimited bool
	// WindowClamped reports that the configured span shortened the window.
	WindowClamped bool
	// Empty reports an empty statistics bucket set.
	Empty bool
}

// Client reads one configured AdGuard Home source.
type Client struct {
	HTTP     *httpx.LockedClient
	DestName string
	Headers  map[string]string
	Redact   *redaction.Engine
	Now      func() time.Time
	// MaxItems bounds the records of one read.
	MaxItems int

	keyOnce sync.Once
	key     []byte
}

type reasonError struct {
	reason  string
	message string
}

func (e reasonError) Error() string  { return e.message }
func (e reasonError) Reason() string { return e.reason }

// statusBody holds the status fields that the adapter reads. Other fields,
// such as language, dns_addresses, and ports, stay out.
type statusBody struct {
	ProtectionEnabled          *bool  `json:"protection_enabled"`
	ProtectionDisabledDuration *int64 `json:"protection_disabled_duration"`
	// StartTime is a number of milliseconds with a decimal part.
	StartTime     *float64 `json:"start_time"`
	Running       *bool    `json:"running"`
	DHCPAvailable *bool    `json:"dhcp_available"`
}

// statsBody holds the statistics counters that the adapter reads. The top_*
// keys are domains, clients, and upstream URLs, so the adapter counts their
// entries and never reads the keys.
type statsBody struct {
	TimeUnits               string               `json:"time_units"`
	NumDNSQueries           *int64               `json:"num_dns_queries"`
	NumBlockedFiltering     *int64               `json:"num_blocked_filtering"`
	NumReplacedSafebrowsing *int64               `json:"num_replaced_safebrowsing"`
	NumReplacedSafesearch   *int64               `json:"num_replaced_safesearch"`
	NumReplacedParental     *int64               `json:"num_replaced_parental"`
	AvgProcessingTime       *float64             `json:"avg_processing_time"`
	TopQueriedDomains       []map[string]float64 `json:"top_queried_domains"`
	TopClients              []map[string]float64 `json:"top_clients"`
	TopBlockedDomains       []map[string]float64 `json:"top_blocked_domains"`
	TopUpstreamsResponses   []map[string]float64 `json:"top_upstreams_responses"`
	TopUpstreamsAvgTime     []map[string]float64 `json:"top_upstreams_avg_time"`
	DNSQueries              []int64              `json:"dns_queries"`
	BlockedFiltering        []int64              `json:"blocked_filtering"`
	ReplacedSafebrowsing    []int64              `json:"replaced_safebrowsing"`
	ReplacedParental        []int64              `json:"replaced_parental"`
}

// queryLogBody is one query-log page.
type queryLogBody struct {
	Oldest string          `json:"oldest"`
	Data   []queryLogEntry `json:"data"`
}

// queryLogEntry holds the allowlisted query-log fields. Answers, upstreams,
// ECS, rules, whois, client and service names stay out.
type queryLogEntry struct {
	Time     string `json:"time"`
	Question struct {
		Name string `json:"name"`
	} `json:"question"`
	Cached       *bool  `json:"cached"`
	Status       string `json:"status"`
	ElapsedMs    string `json:"elapsedMs"`
	Client       string `json:"client"`
	ClientID     string `json:"client_id"`
	ClientProto  string `json:"client_proto"`
	Reason       string `json:"reason"`
	AnswerDNSSEC *bool  `json:"answer_dnssec"`
}

var filteringReasons = map[string]bool{
	"NotFilteredNotFound":    true,
	"NotFilteredWhiteList":   true,
	"NotFilteredError":       true,
	"FilteredBlackList":      true,
	"FilteredSafeBrowsing":   true,
	"FilteredParental":       true,
	"FilteredInvalid":        true,
	"FilteredSafeSearch":     true,
	"FilteredBlockedService": true,
	"Rewrite":                true,
	"RewriteEtcHosts":        true,
	"RewriteRule":            true,
}

var dnsStatuses = map[string]bool{
	"NOERROR": true, "FORMERR": true, "SERVFAIL": true, "NXDOMAIN": true,
	"NOTIMP": true, "REFUSED": true, "YXDOMAIN": true, "YXRRSET": true,
	"NXRRSET": true, "NOTAUTH": true, "NOTZONE": true,
}

var clientProtocols = map[string]bool{
	"": true, "dot": true, "doh": true, "doq": true, "dnscrypt": true,
}

// Snapshot reads DNS status and statistics into one resource_state item.
// Both routes have no event time, so observed_at is the collection time.
func (c *Client) Snapshot(ctx context.Context, serviceID string, opts Options) (Result, error) {
	statusBodyValue, statusObs, statusErr := c.readStatus(ctx)
	if statusErr != nil && reasonOf(statusErr) == "authentication_failed" {
		return Result{}, statusErr
	}
	statsBodyValue, statsObs, statsErr, empty := c.readStats(ctx)
	if statsErr != nil && reasonOf(statsErr) == "authentication_failed" {
		return Result{}, statsErr
	}
	result := Result{}
	if statusErr != nil && statsErr != nil {
		return Result{}, statusErr
	}
	haveStatus := statusErr == nil
	haveStats := statsErr == nil
	if !haveStatus || !haveStats || statusBodyValue.Running == nil || statusBodyValue.ProtectionEnabled == nil {
		result.Partial = true
	}
	if haveStats && empty {
		result.Empty = true
	}
	observed := statusObs
	if !haveStatus || (haveStats && statsObs.Before(observed)) {
		observed = statsObs
	}
	runningKnown := haveStatus && statusBodyValue.Running != nil
	running := runningKnown && *statusBodyValue.Running
	protection := "unknown"
	remaining := int64(0)
	if haveStatus && statusBodyValue.ProtectionEnabled != nil {
		switch {
		case *statusBodyValue.ProtectionEnabled:
			protection = "enabled"
		case statusBodyValue.ProtectionDisabledDuration != nil && *statusBodyValue.ProtectionDisabledDuration > 0:
			protection = "paused"
			remaining = *statusBodyValue.ProtectionDisabledDuration
		default:
			protection = "disabled"
		}
	}
	severity := evidence.SeverityInfo
	switch {
	case !haveStatus || !runningKnown || statusBodyValue.ProtectionEnabled == nil:
		severity = evidence.SeverityUnknown
	case !running:
		severity = evidence.SeverityError
	case protection == "paused", protection == "disabled":
		severity = evidence.SeverityWarning
	case result.Empty:
		severity = evidence.SeverityUnknown
	}
	runningWord := "unknown"
	if runningKnown {
		if running {
			runningWord = "running"
		} else {
			runningWord = "not running"
		}
	}
	summary := "adguard_home dns server " + runningWord + ", protection " + protection
	if !haveStats {
		summary += ", statistics unavailable"
	} else if empty {
		summary += ", statistics empty"
	}
	summary, redactions, cut := redaction.ApplyAndTruncate(c.Redact, summary, summaryMax)
	attrs := map[string]any{
		"source_time_known":  false,
		"status_present":     haveStatus,
		"running_known":      runningKnown,
		"protection":         protection,
		"statistics_present": haveStats,
	}
	// An attribute that the status route carries is absent when that route
	// failed, because a false value would state a fact that the read lacks.
	if runningKnown {
		attrs["running"] = running
	}
	if haveStatus && statusBodyValue.ProtectionEnabled != nil {
		attrs["protection_enabled"] = *statusBodyValue.ProtectionEnabled
	}
	if haveStats {
		attrs["statistics_empty"] = empty
	}
	if remaining > 0 {
		attrs["protection_paused_remaining_ms"] = remaining
	}
	if haveStatus && statusBodyValue.DHCPAvailable != nil {
		attrs["dhcp_available"] = *statusBodyValue.DHCPAvailable
	}
	if haveStatus && statusBodyValue.StartTime != nil && *statusBodyValue.StartTime > 0 && *statusBodyValue.StartTime <= maxEpochMillis {
		started := time.UnixMilli(int64(*statusBodyValue.StartTime)).UTC()
		attrs["web_started_at"] = started.Format(time.RFC3339Nano)
	}
	if haveStats {
		attrs["statistics_time_units"] = unitsOf(statsBodyValue.TimeUnits)
		attrs["statistics_bucket_count"] = len(statsBodyValue.DNSQueries)
		attrs["top_queried_domains_count"] = len(statsBodyValue.TopQueriedDomains)
		attrs["top_clients_count"] = len(statsBodyValue.TopClients)
		attrs["top_blocked_domains_count"] = len(statsBodyValue.TopBlockedDomains)
		attrs["top_upstreams_responses_count"] = len(statsBodyValue.TopUpstreamsResponses)
		attrs["top_upstreams_avg_time_count"] = len(statsBodyValue.TopUpstreamsAvgTime)
		putInt := func(name string, value *int64) {
			if value != nil {
				attrs[name] = *value
			}
		}
		putInt("num_dns_queries", statsBodyValue.NumDNSQueries)
		putInt("num_blocked_filtering", statsBodyValue.NumBlockedFiltering)
		putInt("num_replaced_safebrowsing", statsBodyValue.NumReplacedSafebrowsing)
		putInt("num_replaced_safesearch", statsBodyValue.NumReplacedSafesearch)
		putInt("num_replaced_parental", statsBodyValue.NumReplacedParental)
		if statsBodyValue.AvgProcessingTime != nil {
			attrs["avg_processing_time_seconds"] = *statsBodyValue.AvgProcessingTime
		}
	}
	retrieved := c.now()
	if retrieved.Before(observed) {
		retrieved = observed
	}
	item := evidence.Item{
		ID:                evidence.NewOpaqueID("ev"),
		ServiceID:         serviceID,
		Source:            Kind,
		SourceID:          "dns_status",
		Kind:              evidence.KindResourceState,
		ObservedAt:        observed,
		RetrievedAt:       retrieved,
		Summary:           summary,
		Severity:          severity,
		Attributes:        attrs,
		Truncated:         cut,
		RedactionsApplied: redactions,
		Untrusted:         true,
	}
	item.Freshness = evidence.ComputeFreshness(item.ObservedAt, item.RetrievedAt)
	result.Items = []evidence.Item{item}
	return result, nil
}

func (c *Client) readStatus(ctx context.Context) (statusBody, time.Time, error) {
	body, observed, err := c.get(ctx, "status", statusPath)
	if err != nil {
		return statusBody{}, time.Time{}, err
	}
	var status statusBody
	if err := json.Unmarshal(body, &status); err != nil {
		return statusBody{}, time.Time{}, fmt.Errorf("adguard_home status decode: %w", err)
	}
	return status, observed, nil
}

func (c *Client) readStats(ctx context.Context) (statsBody, time.Time, error, bool) {
	body, observed, err := c.get(ctx, "statistics", statsPath)
	if err != nil {
		return statsBody{}, time.Time{}, err, false
	}
	var stats statsBody
	if err := json.Unmarshal(body, &stats); err != nil {
		return statsBody{}, time.Time{}, fmt.Errorf("adguard_home statistics decode: %w", err), false
	}
	return stats, observed, nil, len(stats.DNSQueries) == 0
}

// Window reads the query-log entries that fall inside the window. The query
// log is opt-in. The adapter reads at most two pages and marks every read
// retention_limited.
func (c *Client) Window(ctx context.Context, serviceID string, start, end time.Time, max int, opts Options) (Result, error) {
	if !opts.QueryLog {
		return Result{}, errors.New("adguard_home query log is not enabled")
	}
	start, end = start.UTC(), end.UTC()
	if !end.After(start) {
		return Result{}, fmt.Errorf("adguard_home query log window is empty")
	}
	if start.Year() < 1970 || end.Year() > 9999 {
		return Result{}, fmt.Errorf("adguard_home query log window is outside the supported year range")
	}
	result := Result{RetentionLimited: true}
	if opts.QueryLogWindow > 0 && end.Sub(start) > opts.QueryLogWindow {
		start = end.Add(-opts.QueryLogWindow)
		result.WindowClamped = true
	}
	totalBound := c.limit(max)
	perPage := opts.QueryLogLimit
	if perPage <= 0 || perPage > totalBound {
		perPage = totalBound
	}
	if perPage > 500 {
		perPage = 500
	}
	if perPage < 1 {
		perPage = 1
	}
	olderThan := end.UTC().Format(time.RFC3339Nano)
	items := make([]evidence.Item, 0, perPage)
	// boundaryShared reports a full page whose oldest time repeats, because the
	// next page cannot return a record of that time.
	boundaryShared := false
	var lastAt, previousAt time.Time
	var lastKnown, previousKnown bool
	for page := 0; page < maxPages; page++ {
		params := url.Values{}
		params.Set("limit", strconv.Itoa(perPage))
		if olderThan != "" {
			params.Set("older_than", olderThan)
		}
		if opts.QueryLogReason != "" {
			params.Set("reason", opts.QueryLogReason)
		}
		path := queryLogPath + "?" + params.Encode()
		body, _, err := c.get(ctx, "query log", path)
		if err != nil {
			if page == 0 {
				return Result{}, err
			}
			result.Partial = true
			break
		}
		var resp queryLogBody
		err = json.Unmarshal(body, &resp)
		if err == nil && resp.Data == nil {
			err = errors.New("the response has no record list")
		}
		if err != nil {
			if page == 0 {
				return Result{}, fmt.Errorf("adguard_home query log decode: %w", err)
			}
			result.Partial = true
			break
		}
		for _, entry := range resp.Data {
			at, err := time.Parse(time.RFC3339Nano, entry.Time)
			if err != nil {
				result.Discarded++
				previousKnown = false
				continue
			}
			at = at.UTC()
			previousAt, previousKnown = lastAt, lastKnown
			lastAt, lastKnown = at, true
			if at.Before(start) || at.After(end) {
				// The record is valid. It does not belong to the window.
				continue
			}
			if len(items) >= totalBound {
				result.Truncated = true
				break
			}
			items = append(items, c.queryItem(serviceID, entry, at, len(items)))
		}
		// A short page is not the end of the log. Upstream stops a page at
		// maxFileScanEntries and skips records that the reason filter drops, so
		// only an empty page or a page that reaches the window start ends the
		// read (internal/querylog/search.go, readEntries).
		if result.Truncated || len(resp.Data) == 0 {
			break
		}
		oldest, err := time.Parse(time.RFC3339Nano, resp.Oldest)
		if err != nil {
			result.Partial = true
			break
		}
		// Upstream drops every record at exactly older_than from the next page
		// (internal/querylog/search.go, match). A full page whose oldest time
		// repeats cannot prove that no record of that time was left out.
		if len(resp.Data) == perPage && previousKnown && lastKnown && lastAt.Equal(previousAt) {
			boundaryShared = true
		}
		if oldest.Before(start) {
			break
		}
		if len(items) >= totalBound || page == maxPages-1 {
			result.Truncated = true
			break
		}
		olderThan = resp.Oldest
	}
	result.Truncated = result.Truncated || boundaryShared
	after := c.now()
	for index := range items {
		items[index].RetrievedAt = after
		if after.Before(items[index].ObservedAt) {
			items[index].RetrievedAt = items[index].ObservedAt
		}
		items[index].Freshness = evidence.ComputeFreshness(items[index].ObservedAt, items[index].RetrievedAt)
	}
	result.Items = items
	return result, nil
}

func (c *Client) queryItem(serviceID string, entry queryLogEntry, at time.Time, index int) evidence.Item {
	status := "unknown"
	if entry.Status != "" {
		if dnsStatuses[entry.Status] {
			status = entry.Status
		} else {
			status = "OTHER"
		}
	}
	reason := "unknown"
	if entry.Reason != "" {
		if filteringReasons[entry.Reason] {
			reason = entry.Reason
		} else {
			reason = "other"
		}
	}
	severity := evidence.SeverityUnknown
	if entry.Reason != "" {
		switch {
		case strings.HasPrefix(entry.Reason, "Filtered"):
			severity = evidence.SeverityInfo
		case entry.Reason == "NotFilteredError":
			severity = evidence.SeverityWarning
		case filteringReasons[entry.Reason]:
			severity = evidence.SeverityInfo
		}
	}
	attrs := map[string]any{
		"source_time_known": true,
		"source_zone_known": true,
		"status":            status,
		"reason":            reason,
	}
	if entry.Cached != nil {
		attrs["cached"] = *entry.Cached
	}
	if entry.AnswerDNSSEC != nil {
		attrs["answer_dnssec"] = *entry.AnswerDNSSEC
	}
	if clientProtocols[entry.ClientProto] && entry.ClientProto != "" {
		attrs["client_proto"] = entry.ClientProto
	}
	if entry.ElapsedMs != "" {
		if elapsed, err := strconv.ParseFloat(entry.ElapsedMs, 64); err == nil && elapsed >= 0 && !math.IsInf(elapsed, 0) {
			attrs["elapsed_ms"] = elapsed
		} else {
			attrs["elapsed_ms_unknown"] = true
		}
	}
	if entry.Question.Name != "" {
		attrs["domain_key"] = c.keyed("domain_", entry.Question.Name)
		attrs["domain_present"] = true
	}
	clientMaterial := entry.Client
	if clientMaterial == "" {
		clientMaterial = entry.ClientID
	}
	if clientMaterial != "" {
		attrs["client_key"] = c.keyed("client_", clientMaterial)
		attrs["client_present"] = true
	}
	summary := "adguard_home query status=" + status + " reason=" + reason
	summary, redactions, cut := redaction.ApplyAndTruncate(c.Redact, summary, summaryMax)
	material := entry.Time + "|" + entry.Question.Name + "|" + entry.Client + "|" + entry.ClientID + "|" + entry.Status + "|" + entry.Reason
	item := evidence.Item{
		ID:                evidence.NewOpaqueID("ev"),
		ServiceID:         serviceID,
		Source:            Kind,
		SourceID:          c.keyed("query_", material),
		Kind:              evidence.KindLogLine,
		ObservedAt:        at,
		Summary:           summary,
		Severity:          severity,
		Attributes:        attrs,
		Truncated:         cut,
		RedactionsApplied: redactions,
		Untrusted:         true,
		Order:             index,
	}
	return item
}

// get reads one fixed route without storing the response in the source cache.
// The response bodies hold personal data.
func (c *Client) get(ctx context.Context, name, path string) ([]byte, time.Time, error) {
	resp, body, err := c.HTTP.Get(httpx.WithoutStore(ctx), c.DestName, path, c.Headers) //nolint:bodyclose // the client closes the body
	if err != nil {
		return nil, time.Time{}, err
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, time.Time{}, reasonError{
			reason:  "authentication_failed",
			message: fmt.Sprintf("adguard_home authentication failed with HTTP %d on %s", resp.StatusCode, name),
		}
	default:
		return nil, time.Time{}, fmt.Errorf("adguard_home route %s returned HTTP %d", name, resp.StatusCode)
	}
	return body, httpx.CollectionTime(resp, c.now()), nil
}

func (c *Client) limit(requested int) int {
	bound := c.MaxItems
	if bound <= 0 {
		bound = defaultMaxItems
	}
	if requested > 0 && requested < bound {
		bound = requested
	}
	if bound < 1 {
		bound = 1
	}
	return bound
}

func (c *Client) keyed(prefix, value string) string {
	c.keyOnce.Do(func() {
		c.key = make([]byte, 32)
		_, _ = rand.Read(c.key)
	})
	mac := hmac.New(sha256.New, c.key)
	mac.Write([]byte(value))
	return prefix + hex.EncodeToString(mac.Sum(nil)[:16])
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

func reasonOf(err error) string {
	if err == nil {
		return ""
	}
	var coded interface{ Reason() string }
	if errors.As(err, &coded) {
		return coded.Reason()
	}
	return ""
}

func unitsOf(raw string) string {
	switch raw {
	case "hours", "days":
		return raw
	default:
		return "unknown"
	}
}
