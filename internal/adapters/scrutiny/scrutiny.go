// Package scrutiny reads the current disk state from one Scrutiny server.
// All reads use HTTP GET. No read changes state.
package scrutiny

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
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// Kind is the source kind of the Scrutiny adapter.
const Kind evidence.SourceKind = "scrutiny"

// The only routes that the adapter calls.
const (
	HealthPath  = "/api/health"
	SummaryPath = "/api/summary"
)

const (
	// DefaultStaleAfter is the default collector-date threshold.
	DefaultStaleAfter = 24 * time.Hour

	defaultMaxItems = 200
	summaryMax      = 256
)

// Disk names one configured disk of the binding.
type Disk struct {
	// ScrutinyUUID is the stable primary key of the upstream record.
	ScrutinyUUID string
	// Label gives the operator label of the disk. It is empty when the
	// binding gives no label.
	Label string
}

// Options gives the configured disks and the stale threshold of one read.
type Options struct {
	Disks      []Disk
	StaleAfter time.Duration
}

// Result holds the items and the coverage facts of one read.
type Result struct {
	Items           []evidence.Item
	Discarded       int
	Truncated       bool
	Partial         bool
	MissingExpected bool
}

// Client reads one Scrutiny server through the locked HTTP client.
type Client struct {
	HTTP     *httpx.LockedClient
	DestName string
	Headers  map[string]string
	Redact   *redaction.Engine
	Now      func() time.Time
	MaxItems int
	keyOnce  sync.Once
	key      []byte
}

// Read reads the summary and the health route of the server.
func (c *Client) Read(ctx context.Context, serviceID string, opts Options) (Result, error) {
	if len(opts.Disks) == 0 {
		return Result{}, errors.New("scrutiny binding names no disks")
	}
	staleAfter := opts.StaleAfter
	if staleAfter <= 0 {
		staleAfter = DefaultStaleAfter
	}

	body, collected, retrieved, err := c.get(ctx, "summary", SummaryPath)
	if err != nil {
		return Result{}, err
	}
	records, err := decodeSummary(body)
	if err != nil {
		return Result{}, err
	}

	selected := make(map[string]int, len(opts.Disks))
	for index, disk := range opts.Disks {
		selected[strings.ToLower(strings.TrimSpace(disk.ScrutinyUUID))] = index
	}

	// Map order is random. Sort the keys before the bound so that the
	// discard count and the bounded output are stable.
	keys := make([]string, 0, len(records))
	for key := range records {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parsed := make(map[string]record, len(records))
	invalid := make(map[string]bool)
	for _, key := range keys {
		normalized := strings.ToLower(strings.TrimSpace(key))
		rec, parseErr := decodeRecord(records[key])
		if parseErr != nil {
			// Count every invalid record of the map. A malformed record
			// makes the read partial even when the binding does not select
			// it.
			invalid[normalized] = true
			continue
		}
		if _, ok := selected[normalized]; ok {
			parsed[normalized] = rec
		}
	}
	discarded := len(invalid)

	result := Result{Discarded: discarded, Partial: discarded > 0}
	items := make([]evidence.Item, 0, len(opts.Disks))
	for index, disk := range opts.Disks {
		normalized := strings.ToLower(strings.TrimSpace(disk.ScrutinyUUID))
		sourceID := c.diskSourceID(disk)
		label := strings.TrimSpace(disk.Label)
		display := label
		if display == "" {
			display = sourceID
		}
		if rec, ok := parsed[normalized]; ok {
			item := c.diskItem(serviceID, display, sourceID, rec, collected, retrieved, staleAfter)
			item.Order = index
			items = append(items, item)
			continue
		}
		if invalid[normalized] {
			item := c.invalidItem(serviceID, display, sourceID, collected, retrieved)
			item.Order = index
			items = append(items, item)
			continue
		}
		item := c.missingItem(serviceID, display, sourceID, collected, retrieved)
		item.Order = index
		items = append(items, item)
		result.MissingExpected = true
	}

	limit := c.MaxItems
	if limit <= 0 {
		limit = defaultMaxItems
	}
	var truncated bool
	items, truncated = boundItems(items, limit)
	result.Truncated = truncated
	for index := range items {
		items[index].Order = index
	}
	result.Items = items

	// A health failure keeps the disk items of a complete summary. The
	// HTTP body of the health route never enters the result.
	if healthErr := c.readHealth(ctx); healthErr != nil {
		result.Partial = true
	}
	return result, nil
}

// record holds the fields that the adapter reads from one summary record.
type record struct {
	Archived      bool
	DeviceStatus  uint8
	HasSmart      bool
	CollectorDate time.Time
	HasDate       bool
	Temp          int64
	PowerOnHours  int64
}

func decodeSummary(body []byte) (map[string]json.RawMessage, error) {
	raw := bytes.TrimSpace(body)
	if len(raw) == 0 {
		return nil, errors.New("scrutiny summary response is empty")
	}
	if bytes.Equal(raw, []byte("null")) {
		return nil, errors.New("scrutiny summary response is null")
	}
	var envelope struct {
		Success *bool `json:"success"`
		Data    *struct {
			Summary json.RawMessage `json:"summary"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, errors.New("scrutiny summary response is invalid")
	}
	if envelope.Success == nil || !*envelope.Success {
		return nil, errors.New("scrutiny summary reported success false")
	}
	if envelope.Data == nil {
		return nil, errors.New("scrutiny summary response has no data")
	}
	summary := bytes.TrimSpace(envelope.Data.Summary)
	if len(summary) == 0 || bytes.Equal(summary, []byte("null")) {
		return nil, errors.New("scrutiny summary response has no summary map")
	}
	var records map[string]json.RawMessage
	if err := json.Unmarshal(summary, &records); err != nil || records == nil {
		return nil, errors.New("scrutiny summary map is invalid")
	}
	return records, nil
}

func decodeRecord(raw json.RawMessage) (record, error) {
	var wrapper struct {
		Device json.RawMessage `json:"device"`
		Smart  json.RawMessage `json:"smart"`
	}
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		return record{}, err
	}
	deviceRaw := bytes.TrimSpace(wrapper.Device)
	if len(deviceRaw) == 0 || bytes.Equal(deviceRaw, []byte("null")) {
		return record{}, errors.New("record has no device")
	}
	var device struct {
		Archived     *bool  `json:"archived"`
		DeviceStatus *uint8 `json:"device_status"`
	}
	if err := json.Unmarshal(deviceRaw, &device); err != nil {
		return record{}, err
	}
	if device.Archived == nil || device.DeviceStatus == nil {
		return record{}, errors.New("record is missing a device field")
	}
	out := record{Archived: *device.Archived, DeviceStatus: *device.DeviceStatus}

	smartRaw := bytes.TrimSpace(wrapper.Smart)
	if len(smartRaw) == 0 || bytes.Equal(smartRaw, []byte("null")) {
		return out, nil
	}
	var smart struct {
		CollectorDate *time.Time `json:"collector_date"`
		Temp          *int64     `json:"temp"`
		PowerOnHours  *int64     `json:"power_on_hours"`
	}
	if err := json.Unmarshal(smartRaw, &smart); err != nil {
		return record{}, err
	}
	out.HasSmart = true
	if smart.CollectorDate != nil {
		date := smart.CollectorDate.UTC()
		// A zero time is the Go zero date (year 1), not a sample time.
		if date.Unix() > 0 {
			out.CollectorDate = date
			out.HasDate = true
		}
	}
	if smart.Temp != nil && *smart.Temp > 0 {
		out.Temp = *smart.Temp
	}
	if smart.PowerOnHours != nil && *smart.PowerOnHours > 0 {
		out.PowerOnHours = *smart.PowerOnHours
	}
	return out, nil
}

func (c *Client) diskItem(serviceID, display, sourceID string, rec record, collected, retrieved time.Time, staleAfter time.Duration) evidence.Item {
	status := rec.DeviceStatus
	failedSmart := status&1 != 0
	failedScrutiny := status&2 != 0
	passedOverride := status&8 != 0
	// Bits 1, 2, and 8 have an upstream constant. Other bits are unknown
	// and are not healthy.
	unknownBits := status&^uint8(1|2|8) != 0

	observed := collected
	timeKnown := false
	future := false
	stale := false
	if rec.HasDate {
		observed = rec.CollectorDate
		timeKnown = true
		if observed.After(retrieved) {
			future = true
		} else if retrieved.Sub(observed) > staleAfter {
			stale = true
		}
	}

	var state string
	var severity evidence.Severity
	switch {
	case rec.Archived:
		state = "archived"
		severity = evidence.SeverityInfo
	case failedSmart || failedScrutiny:
		// The server stores the failure bits. They stay valid without a sample.
		state = "failed"
		severity = evidence.SeverityError
	case unknownBits, !rec.HasSmart, !rec.HasDate:
		state = "unknown"
		severity = evidence.SeverityUnknown
	case passedOverride:
		state = "override"
		severity = evidence.SeverityWarning
	case future:
		state = "unknown"
		severity = evidence.SeverityWarning
	case stale:
		state = "stale"
		severity = evidence.SeverityWarning
	default:
		state = "healthy"
		severity = evidence.SeverityInfo
	}

	attrs := map[string]any{
		"disk":                display,
		"state":               state,
		"found":               true,
		"archived":            rec.Archived,
		"device_status":       int64(status),
		"failed_smart":        failedSmart,
		"failed_scrutiny":     failedScrutiny,
		"passed_override":     passedOverride,
		"unknown_status_bits": unknownBits,
		"smart_present":       rec.HasSmart,
		"source_time_known":   timeKnown,
	}
	if timeKnown {
		attrs["source_zone_known"] = true
		attrs["collector_date"] = rec.CollectorDate.Format(time.RFC3339Nano)
		attrs["collector_age_seconds"] = int64(retrieved.Sub(rec.CollectorDate) / time.Second)
		attrs["collector_stale"] = stale
		attrs["collector_date_future"] = future
	}
	if rec.Temp > 0 {
		attrs["temperature_c"] = rec.Temp
	}
	if rec.PowerOnHours > 0 {
		attrs["power_on_hours"] = rec.PowerOnHours
	}

	summary, cut := redaction.Truncate("scrutiny disk state="+state, summaryMax)
	return evidence.Item{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   serviceID,
		Source:      Kind,
		SourceID:    sourceID,
		Kind:        evidence.KindResourceState,
		ObservedAt:  observed,
		RetrievedAt: retrieved,
		Summary:     summary,
		Severity:    severity,
		Attributes:  attrs,
		Truncated:   cut,
		Freshness:   evidence.ComputeFreshness(observed, retrieved),
		Untrusted:   true,
	}
}

func (c *Client) invalidItem(serviceID, display, sourceID string, collected, retrieved time.Time) evidence.Item {
	summary, _ := redaction.Truncate("scrutiny disk record is invalid", summaryMax)
	return evidence.Item{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   serviceID,
		Source:      Kind,
		SourceID:    sourceID,
		Kind:        evidence.KindResourceState,
		ObservedAt:  collected,
		RetrievedAt: retrieved,
		Summary:     summary,
		Severity:    evidence.SeverityUnknown,
		Attributes: map[string]any{
			"disk":              display,
			"state":             "unknown",
			"found":             true,
			"record_valid":      false,
			"source_time_known": false,
		},
		Freshness: evidence.ComputeFreshness(collected, retrieved),
		Untrusted: true,
	}
}

func (c *Client) missingItem(serviceID, display, sourceID string, collected, retrieved time.Time) evidence.Item {
	summary, _ := redaction.Truncate("scrutiny disk absent from the summary", summaryMax)
	return evidence.Item{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   serviceID,
		Source:      Kind,
		SourceID:    sourceID,
		Kind:        evidence.KindResourceState,
		ObservedAt:  collected,
		RetrievedAt: retrieved,
		Summary:     summary,
		Severity:    evidence.SeverityUnknown,
		Attributes: map[string]any{
			"disk":              display,
			"state":             "missing",
			"found":             false,
			"source_time_known": false,
		},
		Freshness: evidence.FreshnessMissing,
		Untrusted: true,
	}
}

// severityRank orders the severities for a snapshot bound. A worse severity
// goes first, so a failing disk survives the item bound.
func severityRank(severity evidence.Severity) int {
	switch severity {
	case evidence.SeverityCritical:
		return 0
	case evidence.SeverityError:
		return 1
	case evidence.SeverityWarning:
		return 2
	case evidence.SeverityUnknown:
		return 3
	default:
		return 4
	}
}

// boundItems keeps the worst disks of a snapshot read. The kept disks return to
// the configured order, so the bound does not change the item order.
func boundItems(items []evidence.Item, limit int) ([]evidence.Item, bool) {
	if limit <= 0 || len(items) <= limit {
		return items, false
	}
	ranked := append([]evidence.Item(nil), items...)
	sort.SliceStable(ranked, func(i, j int) bool {
		return severityRank(ranked[i].Severity) < severityRank(ranked[j].Severity)
	})
	kept := ranked[:limit]
	sort.SliceStable(kept, func(i, j int) bool { return kept[i].Order < kept[j].Order })
	return kept, true
}

func (c *Client) get(ctx context.Context, route, path string) ([]byte, time.Time, time.Time, error) {
	headers := make(map[string]string, len(c.Headers)+1)
	for name, value := range c.Headers {
		headers[name] = value
	}
	headers["Accept"] = "application/json"
	resp, body, err := c.HTTP.Get(httpx.WithoutStore(ctx), c.DestName, path, headers)
	if err != nil {
		return nil, time.Time{}, time.Time{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case 200:
	case 401, 403:
		return nil, time.Time{}, time.Time{}, fmt.Errorf("scrutiny authentication failed with HTTP %d", resp.StatusCode)
	default:
		return nil, time.Time{}, time.Time{}, fmt.Errorf("scrutiny route %s answered HTTP %d", route, resp.StatusCode)
	}
	collected := httpx.CollectionTime(resp, c.now())
	retrieved := c.now().UTC()
	if retrieved.Before(collected) {
		retrieved = collected
	}
	return body, collected, retrieved, nil
}

func (c *Client) readHealth(ctx context.Context) error {
	body, _, _, err := c.get(ctx, "health", HealthPath)
	if err != nil {
		return err
	}
	var envelope struct {
		Success *bool `json:"success"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(body), &envelope); err != nil {
		return errors.New("scrutiny health response is invalid")
	}
	if envelope.Success == nil || !*envelope.Success {
		return errors.New("scrutiny health reported failure")
	}
	return nil
}

func (c *Client) diskSourceID(disk Disk) string {
	if label := strings.TrimSpace(disk.Label); label != "" {
		return label
	}
	c.keyOnce.Do(func() {
		c.key = make([]byte, 32)
		if _, err := rand.Read(c.key); err != nil {
			sum := sha256.Sum256([]byte("scrutiny:" + c.DestName))
			c.key = sum[:]
		}
	})
	mac := hmac.New(sha256.New, c.key)
	_, _ = mac.Write([]byte(strings.ToLower(strings.TrimSpace(disk.ScrutinyUUID))))
	return "disk_" + hex.EncodeToString(mac.Sum(nil)[:16])
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}
