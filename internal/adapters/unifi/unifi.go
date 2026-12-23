// Package unifi reads the current device state of one local UniFi Network
// console through the official integration API. All reads use HTTP GET. No
// read changes a device, client, or setting.
package unifi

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

// Kind is the source kind of the UniFi Network integration API adapter.
const Kind evidence.SourceKind = "unifi"

// Fixed GET routes. The source base_url sets the local console host and the
// /proxy/network/integration prefix. The adapter never calls the cloud
// connector host and never calls a write route.
const (
	InfoPath  = "/v1/info"
	SitesPath = "/v1/sites"
)

// DevicesPath gives the site device list path.
func DevicesPath(siteID string) string {
	return SitesPath + "/" + url.PathEscape(siteID) + "/devices"
}

// StatisticsPath gives the latest statistics path of one device.
func StatisticsPath(siteID, deviceID string) string {
	return DevicesPath(siteID) + "/" + url.PathEscape(deviceID) + "/statistics/latest"
}

// ClientsPath gives the site client list path. The adapter reads it with
// limit 0 and keeps the total count only.
func ClientsPath(siteID string) string {
	return SitesPath + "/" + url.PathEscape(siteID) + "/clients"
}

const (
	pageLimit          = 200
	maxPagesDefault    = 10
	maxRequestsDefault = 100
	maxTextRunes       = 64
	summaryMax         = 200
	clientCountLimit   = 0
	heartbeatIntervalK = 2
)

// Binding holds the validated selectors of one unifi binding.
type Binding struct {
	// Site is the site name or internal reference. The adapter resolves it on
	// each read and never stores the site id in configuration.
	Site string
	// Devices are configured device names or ids.
	Devices []string
	// ClientCount enables the connected client total count only.
	ClientCount bool
}

// deviceSelection is one configured device and what the list says about it.
type deviceSelection struct {
	selector  string
	missing   bool
	ambiguous bool
	record    deviceRow
}

// Result states what one read gave and what it left out.
type Result struct {
	Items     []evidence.Item
	Discarded int
	// Omitted counts matched or requested items that the local item bound cut.
	Omitted         int
	Truncated       bool
	Partial         bool
	MissingExpected bool
}

// Client reads one local UniFi Network console.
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
	// MaxItems bounds the items of one read. Zero gives the default bound.
	MaxItems int
	// MaxPages bounds the pages of one list read per route. Zero gives the
	// default bound.
	MaxPages int
	// MaxRequests bounds the HTTP GET requests of one read. Zero gives the
	// default bound.
	MaxRequests int

	keyOnce sync.Once
	key     []byte
}

// statusError is a non-200 answer of one fixed route. It never holds the
// response body or a path with an identifier.
type statusError struct {
	code int
}

func (e *statusError) Error() string {
	if e.code == http.StatusUnauthorized || e.code == http.StatusForbidden {
		return fmt.Sprintf("unifi authentication failed with HTTP %d", e.code)
	}
	return fmt.Sprintf("unifi request failed with HTTP %d", e.code)
}

// budgetError reports that the local request bound of one read is reached.
type budgetError struct{}

func (budgetError) Error() string { return "the unifi request bound of this read is exceeded" }
func (budgetError) Unwrap() error { return httpx.ErrRateLimitExceeded }

// ErrorReason maps an adapter error to the closed reason vocabulary.
func ErrorReason(err error) string {
	if err == nil {
		return ""
	}
	var budget budgetError
	if errors.As(err, &budget) {
		return "request_budget_exceeded"
	}
	var status *statusError
	if errors.As(err, &status) {
		if status.code == http.StatusUnauthorized || status.code == http.StatusForbidden {
			return "authentication_failed"
		}
		return "upstream_error"
	}
	switch {
	case errors.Is(err, httpx.ErrRateLimitExceeded):
		return "request_budget_exceeded"
	case errors.Is(err, httpx.ErrConcurrencyLimitExceeded):
		return "source_concurrency_limited"
	case errors.Is(err, httpx.ErrRetryPolicyExhausted):
		return "retry_exhausted"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	default:
		return "upstream_error"
	}
}

// stopsRead reports an error that the next route also gets. HTTP 403 is not one
// of them: the console can refuse one route and answer the others.
func stopsRead(err error) bool {
	var status *statusError
	if errors.As(err, &status) {
		return status.code == http.StatusUnauthorized
	}
	return errors.Is(err, httpx.ErrRateLimitExceeded) ||
		errors.Is(err, httpx.ErrConcurrencyLimitExceeded) ||
		errors.Is(err, httpx.ErrRetryPolicyExhausted) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded)
}

// pageMeta is the checked page envelope of a list route.
type pageMeta struct {
	count      int64
	limit      int64
	offset     int64
	totalCount int64
	consistent bool
}

// pageEnvelope mirrors the documented page members. Pointers make an absent or
// null required member an error.
type pageEnvelope struct {
	Count      *int64          `json:"count"`
	Data       json.RawMessage `json:"data"`
	Limit      *int64          `json:"limit"`
	Offset     *int64          `json:"offset"`
	TotalCount *int64          `json:"totalCount"`
}

// decodePage checks the required page members and returns the raw records.
func decodePage(body []byte) ([]json.RawMessage, pageMeta, error) {
	var envelope pageEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, pageMeta{}, errors.New("unifi page body does not decode")
	}
	if envelope.Count == nil || envelope.Limit == nil || envelope.Offset == nil || envelope.TotalCount == nil {
		return nil, pageMeta{}, errors.New("unifi page body misses a required page field")
	}
	data := bytes.TrimSpace(envelope.Data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		return nil, pageMeta{}, errors.New("unifi page body has no data array")
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(data, &rows); err != nil || data[0] != '[' {
		return nil, pageMeta{}, errors.New("unifi page data is not an array")
	}
	if *envelope.Count < 0 || *envelope.Limit < 0 || *envelope.Offset < 0 || *envelope.TotalCount < 0 {
		return nil, pageMeta{}, errors.New("unifi page metadata is negative")
	}
	meta := pageMeta{
		count:      *envelope.Count,
		limit:      *envelope.Limit,
		offset:     *envelope.Offset,
		totalCount: *envelope.TotalCount,
		consistent: *envelope.Count == int64(len(rows)) && *envelope.TotalCount >= *envelope.Offset+*envelope.Count,
	}
	return rows, meta, nil
}

// siteRow keeps only fields that the adapter resolves or validates. Name and
// internal reference never reach an evidence item.
type siteRow struct {
	ID                *string `json:"id"`
	Name              *string `json:"name"`
	InternalReference *string `json:"internalReference"`
}

// deviceRow keeps the documented required fields and the safe optional
// firmware version. MAC, address, model, name, and id stay transient.
type deviceRow struct {
	ID                *string         `json:"id"`
	Name              *string         `json:"name"`
	Model             *string         `json:"model"`
	MacAddress        *string         `json:"macAddress"`
	IPAddress         *string         `json:"ipAddress"`
	State             *string         `json:"state"`
	FirmwareVersion   *string         `json:"firmwareVersion"`
	FirmwareUpdatable *bool           `json:"firmwareUpdatable"`
	Supported         *bool           `json:"supported"`
	Features          json.RawMessage `json:"features"`
	Interfaces        json.RawMessage `json:"interfaces"`
	collected         time.Time
	retrieved         time.Time
}

// validStringArray reports a present, non-null JSON array.
func validStringArray(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false
	}
	return trimmed[0] == '['
}

// parseDevice checks the required device fields. A missing or null required
// field discards the record; it never becomes an empty text or a zero bool.
func parseDevice(raw json.RawMessage, collected, retrieved time.Time) (deviceRow, bool) {
	var row deviceRow
	if err := json.Unmarshal(raw, &row); err != nil {
		return deviceRow{}, false
	}
	if row.ID == nil || row.Name == nil || row.Model == nil || row.MacAddress == nil ||
		row.IPAddress == nil || row.State == nil || row.FirmwareUpdatable == nil ||
		row.Supported == nil || !validStringArray(row.Features) || !validStringArray(row.Interfaces) {
		return deviceRow{}, false
	}
	row.collected = collected
	row.retrieved = retrieved
	return row, true
}

// statsRow keeps the documented statistics fields that the adapter emits.
// Interfaces is required by the document; the other fields are optional.
type statsRow struct {
	CPUUtilizationPct    *float64        `json:"cpuUtilizationPct"`
	MemoryUtilizationPct *float64        `json:"memoryUtilizationPct"`
	LoadAverage1Min      *float64        `json:"loadAverage1Min"`
	LoadAverage5Min      *float64        `json:"loadAverage5Min"`
	LoadAverage15Min     *float64        `json:"loadAverage15Min"`
	UptimeSec            *int64          `json:"uptimeSec"`
	LastHeartbeatAt      *string         `json:"lastHeartbeatAt"`
	NextHeartbeatAt      *string         `json:"nextHeartbeatAt"`
	Interfaces           json.RawMessage `json:"interfaces"`
}

// parseStats checks the required statistics field and decodes optional facts.
func parseStats(body []byte) (statsRow, bool) {
	var row statsRow
	if err := json.Unmarshal(body, &row); err != nil {
		return statsRow{}, false
	}
	trimmed := bytes.TrimSpace(row.Interfaces)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || trimmed[0] != '{' {
		return statsRow{}, false
	}
	return row, true
}

// get reads one fixed path with GET. It counts the request against the local
// read bound and marks the response as not stored, because each body holds
// network identifiers.
func (c *Client) get(ctx context.Context, path string, budget *int, maxRequests int) ([]byte, time.Time, time.Time, error) {
	if c.HTTP == nil || c.DestName == "" {
		return nil, time.Time{}, time.Time{}, errors.New("the unifi adapter has no destination")
	}
	if *budget >= maxRequests {
		return nil, time.Time{}, time.Time{}, budgetError{}
	}
	*budget++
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
		return nil, time.Time{}, time.Time{}, errors.New("the unifi read got no response")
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

// Snapshot resolves one site, reads the named devices, reads the latest
// statistics of each named device, and optionally reads the connected client
// total count. Missing data stays missing and a failed statistics read keeps
// the device item and makes the read partial.
func (c *Client) Snapshot(ctx context.Context, serviceID string, binding Binding, max int) (Result, error) {
	var result Result
	if c.HTTP == nil || c.DestName == "" {
		return result, errors.New("the unifi adapter has no destination")
	}
	limit := c.limit(max)
	pages := c.MaxPages
	if pages <= 0 {
		pages = maxPagesDefault
	}
	requestBound := c.MaxRequests
	if requestBound <= 0 {
		requestBound = maxRequestsDefault
	}
	budget := 0
	stopped := false

	// Application version: a failed read makes the collection partial. The
	// version is recorded with each device item.
	applicationVersion := ""
	infoBody, _, _, err := c.get(ctx, InfoPath, &budget, requestBound)
	if err != nil {
		if stopsRead(err) {
			return result, err
		}
		result.Partial = true
	} else {
		var info struct {
			ApplicationVersion *string `json:"applicationVersion"`
		}
		if err := json.Unmarshal(infoBody, &info); err != nil || info.ApplicationVersion == nil {
			result.Partial = true
		} else {
			applicationVersion = *info.ApplicationVersion
		}
	}

	// Resolve the site on each read. The site id never stays in configuration.
	// The internal reference is unique. Two sites can have one name.
	siteID := ""
	siteFound := false
	sitesByName := map[string]bool{}
	sitesComplete := true
	offset := int64(0)
	for page := 0; ; page++ {
		if page >= pages {
			result.Truncated = true
			sitesComplete = false
			break
		}
		query := url.Values{}
		query.Set("limit", strconv.Itoa(pageLimit))
		query.Set("offset", strconv.FormatInt(offset, 10))
		body, _, _, err := c.get(ctx, SitesPath+"?"+query.Encode(), &budget, requestBound)
		if err != nil {
			if page == 0 {
				return result, err
			}
			if stopsRead(err) {
				return result, err
			}
			result.Partial = true
			sitesComplete = false
			break
		}
		rows, meta, err := decodePage(body)
		if err != nil {
			if page == 0 {
				return result, err
			}
			result.Partial = true
			sitesComplete = false
			break
		}
		if !meta.consistent {
			result.Partial = true
			sitesComplete = false
		}
		for _, raw := range rows {
			var row siteRow
			if err := json.Unmarshal(raw, &row); err != nil || row.ID == nil || row.Name == nil || row.InternalReference == nil {
				result.Discarded++
				result.Partial = true
				sitesComplete = false
				continue
			}
			if *row.InternalReference == binding.Site {
				siteFound = true
				siteID = *row.ID
			} else if *row.Name == binding.Site {
				sitesByName[*row.ID] = true
			}
		}
		next := meta.offset + int64(len(rows))
		if meta.totalCount <= next {
			break
		}
		if len(rows) == 0 || next <= offset {
			result.Partial = true
			sitesComplete = false
			break
		}
		offset = next
	}
	if !siteFound && len(sitesByName) > 1 {
		result.Partial = true
		result.Items = append(result.Items, c.ambiguousItem(serviceID, "site", binding.Site, c.now()))
		return result, nil
	}
	// A name match on an incomplete site list does not prove the site: a lost
	// record can hold the same name. The devices that the site holds stay
	// evidence, but a device that it does not hold is not proved missing.
	siteProved := siteFound || sitesComplete
	if !siteFound {
		for id := range sitesByName {
			siteFound, siteID = true, id
		}
	}
	if !siteFound {
		if sitesComplete && !result.Partial {
			result.Items = append(result.Items, c.missingItem(serviceID, "site", binding.Site, c.now()))
			result.MissingExpected = true
		}
		return result, nil
	}

	// Read every device page before matching, so a configured device that sits
	// on a later page is found. A lost later page never turns into a missing
	// item, because the list is incomplete.
	var records []deviceRow
	devicesComplete := siteProved
	devicesUnreadable := false
	offset = 0
	for page := 0; ; page++ {
		if page >= pages {
			result.Truncated = true
			devicesComplete = false
			break
		}
		query := url.Values{}
		query.Set("limit", strconv.Itoa(pageLimit))
		query.Set("offset", strconv.FormatInt(offset, 10))
		body, collectedAt, retrievedAt, err := c.get(ctx, DevicesPath(siteID)+"?"+query.Encode(), &budget, requestBound)
		if err != nil {
			if page == 0 {
				return result, err
			}
			if stopsRead(err) {
				return result, err
			}
			result.Partial = true
			devicesComplete = false
			break
		}
		rows, meta, err := decodePage(body)
		if err != nil {
			if page == 0 {
				return result, err
			}
			result.Partial = true
			devicesComplete = false
			break
		}
		if !meta.consistent {
			result.Partial = true
			devicesComplete = false
		}
		for _, raw := range rows {
			record, ok := parseDevice(raw, collectedAt, retrievedAt)
			if !ok {
				result.Discarded++
				result.Partial = true
				devicesUnreadable = true
				continue
			}
			records = append(records, record)
		}
		next := meta.offset + int64(len(rows))
		if meta.totalCount <= next {
			break
		}
		if len(rows) == 0 || next <= offset {
			result.Partial = true
			devicesComplete = false
			break
		}
		offset = next
	}

	// Match every configured device against all records before the item bound.
	var selections []deviceSelection
	used := map[string]bool{}
	for _, selector := range binding.Devices {
		matched := -1
		matches := 0
		for index, record := range records {
			if selector == *record.ID {
				matched, matches = index, 1
				break
			}
			if selector == *record.Name {
				if matched >= 0 && *record.ID == *records[matched].ID {
					// The list changed during the walk and repeats a device.
					result.Partial = true
					continue
				}
				matches++
				if matched < 0 {
					matched = index
				}
			}
		}
		if matches > 1 {
			result.Partial = true
			selections = append(selections, deviceSelection{selector: selector, ambiguous: true})
			continue
		}
		if matched >= 0 {
			id := *records[matched].ID
			if used[id] {
				result.Discarded++
				result.Partial = true
				continue
			}
			used[id] = true
			selections = append(selections, deviceSelection{selector: selector, record: records[matched]})
			continue
		}
		if matches == 0 && devicesComplete && !devicesUnreadable {
			selections = append(selections, deviceSelection{selector: selector, missing: true})
		}
	}
	if len(selections) > limit {
		kept, omitted := evidence.KeepWorstRows(selections, limit, deviceSelectionSeverity)
		selections = kept
		result.Omitted = omitted
		result.Truncated = true
	}

	// Enrich each named device with statistics/latest only. A failed statistics
	// read keeps the device item and makes the read partial.
	for _, chosen := range selections {
		if chosen.missing {
			result.Items = append(result.Items, c.missingItem(serviceID, "device", chosen.selector, c.now()))
			result.MissingExpected = true
			continue
		}
		if chosen.ambiguous {
			result.Items = append(result.Items, c.ambiguousItem(serviceID, "device", chosen.selector, c.now()))
			continue
		}
		record := chosen.record
		collectedAt := record.collected
		retrievedAt := record.retrieved
		item := c.deviceItem(serviceID, chosen.selector, record, applicationVersion, collectedAt, retrievedAt)
		if stopped {
			item = c.statsUnknown(serviceID, chosen.selector, record, applicationVersion, item, collectedAt, retrievedAt)
			result.Items = append(result.Items, item)
			continue
		}
		statsBody, _, statsRetrieved, err := c.get(ctx, StatisticsPath(siteID, *record.ID), &budget, requestBound)
		if err != nil {
			if stopsRead(err) {
				stopped = true
			}
			result.Partial = true
			retrievedAt = c.now()
			item = c.statsUnknown(serviceID, chosen.selector, record, applicationVersion, item, collectedAt, retrievedAt)
			item.RetrievedAt = retrievedAt
			result.Items = append(result.Items, item)
			continue
		}
		stats, ok := parseStats(statsBody)
		if !ok {
			result.Partial = true
			retrievedAt = statsRetrieved
			item = c.statsUnknown(serviceID, chosen.selector, record, applicationVersion, item, collectedAt, retrievedAt)
			item.RetrievedAt = retrievedAt
			result.Items = append(result.Items, item)
			continue
		}
		item = c.statsItem(serviceID, chosen.selector, record, applicationVersion, stats, statsRetrieved, item)
		result.Items = append(result.Items, item)
	}

	if stopped {
		return result, nil
	}

	// Connected client total count is opt-in. The smallest documented limit is
	// 0, so no client record is requested or retained.
	if binding.ClientCount {
		if len(result.Items) >= limit {
			result.Omitted++
			result.Truncated = true
			return result, nil
		}
		query := url.Values{}
		query.Set("limit", strconv.Itoa(clientCountLimit))
		query.Set("offset", "0")
		body, collectedAt, retrievedAt, err := c.get(ctx, ClientsPath(siteID)+"?"+query.Encode(), &budget, requestBound)
		if err != nil {
			result.Partial = true
			return result, nil
		}
		rows, meta, err := decodePage(body)
		if err != nil {
			result.Partial = true
			return result, nil
		}
		if !meta.consistent || meta.count != 0 || len(rows) != 0 || meta.limit != clientCountLimit {
			result.Partial = true
			return result, nil
		}
		result.Items = append(result.Items, c.clientCountItem(serviceID, binding.Site, meta.totalCount, collectedAt, retrievedAt))
	}
	return result, nil
}

// limit gives the positive item bound of the read.
func (c *Client) limit(requested int) int {
	if c.MaxItems > 0 && (requested <= 0 || c.MaxItems < requested) {
		return c.MaxItems
	}
	if requested > 0 {
		return requested
	}
	return 200
}

// statsUnknown rebuilds the device item with unknown heartbeat facts after a
// failed statistics read. The device state stays a fact of the device list.
func (c *Client) statsUnknown(serviceID, selector string, record deviceRow, applicationVersion string, base evidence.Item, collected, retrieved time.Time) evidence.Item {
	attrs := base.Attributes
	attrs["heartbeat_status"] = "unknown"
	attrs["heartbeat_age_unknown"] = true
	state, _ := attrs["state"].(string)
	if state == "online" {
		base.Severity = evidence.SeverityUnknown
	}
	base.ObservedAt = collected
	base.Attributes = attrs
	base.Freshness = evidence.ComputeFreshness(collected, retrieved)
	base.Summary = "unifi device state=" + state + " heartbeat=unknown"
	return base
}

// deviceItem builds the base device item from the device list record. The
// identity fields of the upstream record never reach the item.
func (c *Client) deviceItem(serviceID, selector string, record deviceRow, applicationVersion string, collected, retrieved time.Time) evidence.Item {
	state := mapState(*record.State)
	severity := stateSeverity(state)
	attrs := map[string]any{
		"found":              true,
		"state":              state,
		"firmware_updatable": *record.FirmwareUpdatable,
		"supported":          *record.Supported,
		"source_time_known":  false,
		"heartbeat_status":   "unknown",
	}
	truncated := false
	redactions := 0
	if record.FirmwareVersion != nil && strings.TrimSpace(*record.FirmwareVersion) != "" {
		value, count, cut := redaction.ApplyAndTruncate(c.Redact, *record.FirmwareVersion, maxTextRunes)
		if value != "" {
			attrs["firmware_version"] = value
		}
		redactions += count
		truncated = truncated || cut
	}
	if strings.TrimSpace(applicationVersion) != "" {
		value, count, cut := redaction.ApplyAndTruncate(c.Redact, applicationVersion, maxTextRunes)
		if value != "" {
			attrs["application_version"] = value
		}
		redactions += count
		truncated = truncated || cut
	}
	summary, cut := redaction.Truncate("unifi device state="+state+" heartbeat=unknown", summaryMax)
	truncated = truncated || cut
	return evidence.Item{
		ID:                evidence.NewOpaqueID("ev"),
		ServiceID:         serviceID,
		Source:            Kind,
		SourceID:          c.sourceID("device", selector),
		Kind:              evidence.KindResourceState,
		ObservedAt:        collected,
		RetrievedAt:       retrieved,
		Summary:           summary,
		Severity:          severity,
		Attributes:        attrs,
		Truncated:         truncated,
		RedactionsApplied: redactions,
		Freshness:         evidence.ComputeFreshness(collected, retrieved),
		Untrusted:         true,
	}
}

// statsItem applies the latest statistics facts to a device item. ONLINE with a
// missing or stale heartbeat is contradictory data and gets unknown severity.
// The device state is current, so observed_at stays the collection time of the
// device list. The heartbeat time is an attribute.
func (c *Client) statsItem(serviceID, selector string, record deviceRow, applicationVersion string, stats statsRow, retrieved time.Time, base evidence.Item) evidence.Item {
	attrs := base.Attributes
	state, _ := attrs["state"].(string)
	attrs["heartbeat_status"] = "unknown"
	var last, next time.Time
	lastOK := false
	if stats.LastHeartbeatAt != nil {
		if parsed, ok := parseTime(*stats.LastHeartbeatAt); ok {
			last = parsed
			lastOK = true
		}
	}
	nextOK := false
	if stats.NextHeartbeatAt != nil {
		if parsed, ok := parseTime(*stats.NextHeartbeatAt); ok {
			next = parsed
			nextOK = true
		}
	}
	if lastOK {
		attrs["last_heartbeat"] = last.Format(time.RFC3339Nano)
		age := retrieved.Sub(last)
		if age >= 0 {
			attrs["heartbeat_age_seconds"] = int64(age / time.Second)
		} else {
			attrs["heartbeat_time_future"] = true
		}
		status := "unknown"
		if nextOK && next.After(last) && age >= 0 {
			interval := next.Sub(last)
			if age > heartbeatIntervalK*interval {
				status = "stale"
				attrs["heartbeat_stale"] = true
			} else {
				status = "fresh"
			}
		}
		attrs["heartbeat_status"] = status
		attrs["heartbeat_age_unknown"] = false
	}
	if stats.CPUUtilizationPct != nil {
		attrs["cpu_utilization_pct"] = *stats.CPUUtilizationPct
	}
	if stats.MemoryUtilizationPct != nil {
		attrs["memory_utilization_pct"] = *stats.MemoryUtilizationPct
	}
	if stats.LoadAverage1Min != nil {
		attrs["load_average_1m"] = *stats.LoadAverage1Min
	}
	if stats.LoadAverage5Min != nil {
		attrs["load_average_5m"] = *stats.LoadAverage5Min
	}
	if stats.LoadAverage15Min != nil {
		attrs["load_average_15m"] = *stats.LoadAverage15Min
	}
	if stats.UptimeSec != nil {
		attrs["uptime_sec"] = *stats.UptimeSec
	}

	status, _ := attrs["heartbeat_status"].(string)
	severity := stateSeverity(state)
	if state == "online" && status != "fresh" {
		severity = evidence.SeverityUnknown
	}
	base.Attributes = attrs
	base.Severity = severity
	base.RetrievedAt = retrieved
	base.Freshness = evidence.ComputeFreshness(base.ObservedAt, retrieved)
	base.Summary = "unifi device state=" + state + " heartbeat=" + status
	return base
}

// mapState maps each documented state to a closed word. Unknown text is
// unknown.
func mapState(raw string) string {
	switch strings.TrimSpace(raw) {
	case "ONLINE":
		return "online"
	case "OFFLINE":
		return "offline"
	case "PENDING_ADOPTION":
		return "pending_adoption"
	case "UPDATING":
		return "updating"
	case "GETTING_READY":
		return "getting_ready"
	case "ADOPTING":
		return "adopting"
	case "DELETING":
		return "deleting"
	case "CONNECTION_INTERRUPTED":
		return "connection_interrupted"
	case "ISOLATED":
		return "isolated"
	case "U5G_INCORRECT_TOPOLOGY":
		return "u5g_incorrect_topology"
	default:
		return "unknown"
	}
}

// stateSeverity maps a closed device state word to a fact severity.
func stateSeverity(state string) evidence.Severity {
	switch state {
	case "online":
		return evidence.SeverityInfo
	case "offline", "connection_interrupted", "isolated":
		return evidence.SeverityError
	case "pending_adoption", "updating", "getting_ready", "adopting", "deleting", "u5g_incorrect_topology":
		return evidence.SeverityWarning
	default:
		return evidence.SeverityUnknown
	}
}

// missingItem is the explicit item of a configured object that a complete list
// does not contain.
func (c *Client) missingItem(serviceID, object, selector string, at time.Time) evidence.Item {
	summary := "unifi device absent from the device list"
	if object == "site" {
		summary = "unifi site absent from the site list"
	}
	summary, _ = redaction.Truncate(summary, summaryMax)
	return evidence.Item{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   serviceID,
		Source:      Kind,
		SourceID:    c.sourceID(object, selector),
		Kind:        evidence.KindResourceState,
		ObservedAt:  at.UTC(),
		RetrievedAt: at.UTC(),
		Summary:     summary,
		Severity:    evidence.SeverityUnknown,
		Attributes: map[string]any{
			"state":             "missing",
			"found":             false,
			"source_time_known": false,
		},
		Freshness: evidence.FreshnessMissing,
		Untrusted: true,
	}
}

// ambiguousItem reports a configured name that two or more objects have. It
// reports no state, because the name does not identify one object.
func (c *Client) ambiguousItem(serviceID, object, selector string, at time.Time) evidence.Item {
	item := c.missingItem(serviceID, object, selector, at)
	item.Summary = "unifi " + object + " name matches more than one " + object
	item.Attributes["state"] = "ambiguous"
	item.Attributes["found"] = true
	item.Freshness = evidence.FreshnessUnknown
	return item
}

// clientCountItem is the aggregate client total count. It holds no client
// record and no client field.
func (c *Client) clientCountItem(serviceID, site string, count int64, collected, retrieved time.Time) evidence.Item {
	summary, _ := redaction.Truncate("unifi connected client count="+strconv.FormatInt(count, 10), summaryMax)
	return evidence.Item{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   serviceID,
		Source:      Kind,
		SourceID:    c.sourceID("site", site),
		Kind:        evidence.KindResourceState,
		ObservedAt:  collected.UTC(),
		RetrievedAt: retrieved.UTC(),
		Summary:     summary,
		Severity:    evidence.SeverityInfo,
		Attributes: map[string]any{
			"state":             "count",
			"found":             true,
			"client_count":      count,
			"source_time_known": false,
		},
		Freshness: evidence.ComputeFreshness(collected, retrieved),
		Untrusted: true,
	}
}

// parseTime reads one RFC3339 timestamp of the integration API. A zero time is
// not a date.
func parseTime(value string) (time.Time, bool) {
	parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(value))
	if err != nil || parsed.Unix() <= 0 {
		return time.Time{}, false
	}
	return parsed.UTC(), true
}

// sourceID gives a keyed opaque id for one configured selector. The raw
// selector never reaches a source_id.
func (c *Client) sourceID(object, selector string) string {
	c.keyOnce.Do(func() {
		c.key = make([]byte, 32)
		if _, err := rand.Read(c.key); err != nil {
			sum := sha256.Sum256([]byte("unifi:" + c.DestName))
			c.key = sum[:]
		}
	})
	mac := hmac.New(sha256.New, c.key)
	_, _ = mac.Write([]byte(selector))
	prefix := "device_"
	if object == "site" {
		prefix = "site_"
	}
	return prefix + hex.EncodeToString(mac.Sum(nil)[:16])
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

// deviceSelectionSeverity gives the severity that the item of one selected
// device will carry. A device that the list does not prove and a shared name
// are unknown, because the adapter has no state for them.
func deviceSelectionSeverity(chosen deviceSelection) evidence.Severity {
	switch {
	case chosen.missing, chosen.ambiguous:
		return evidence.SeverityUnknown
	case chosen.record.State == nil:
		return evidence.SeverityUnknown
	default:
		return stateSeverity(mapState(*chosen.record.State))
	}
}
