// Package uptimekuma contains the read-only Uptime Kuma status-page adapter.
//
// The adapter reads one configured public status-page slug through two fixed
// GET routes. It reads no Socket.IO stream, no metrics route, and no write
// route. The public heartbeat route gives the status number, the time, the
// empty message field, and the ping.
package uptimekuma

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
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// Kind is the source kind of this adapter.
const Kind evidence.SourceKind = "uptime_kuma"

// StatusPagePath is the prefix of the public status-page route.
const StatusPagePath = "/api/status-page/"

// HeartbeatPath is the prefix of the public heartbeat route.
const HeartbeatPath = "/api/status-page/heartbeat/"

const (
	defaultMaxItems = 200
	summaryMax      = 256
	labelMax        = 128
	// beatTimeLayout accepts both stored formats. SQLite keeps the dayjs text
	// with milliseconds. A MariaDB DATETIME column gives no fraction. The Go
	// parser accepts a fraction that the layout does not name.
	beatTimeLayout = "2006-01-02 15:04:05"
)

// Binding names one status page slug and the monitors that one service reads.
type Binding struct {
	Slug     string
	Monitors []string
}

// Result is one read with its coverage counters.
type Result struct {
	Items []evidence.Item
	// Discarded counts monitor and heartbeat records that the adapter cannot
	// decode.
	Discarded int
	// Truncated reports that one read exceeded the item bound.
	Truncated bool
	// Partial reports an invalid record or a failed heartbeat route beside
	// usable records.
	Partial bool
	// MissingExpected reports a configured monitor that the complete status
	// page did not contain.
	MissingExpected bool
	// EmptyResult reports a matched monitor with an empty heartbeat list.
	EmptyResult bool
	// RetentionLimited reports a heartbeat list whose oldest record is later
	// than the window start.
	RetentionLimited bool
}

// Client reads one configured Uptime Kuma source.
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

type monitor struct {
	id   string
	name string
}

type beat struct {
	status  int64
	time    time.Time
	ping    float64
	hasPing bool
}

type readData struct {
	pageMonitors   []monitor
	pageDiscarded  int
	pagePartial    bool
	pageUnreadable bool
	pageCollected  time.Time
	pageRetrieved  time.Time

	matches []match

	heartbeat          map[string]json.RawMessage
	heartbeatCollected time.Time
	heartbeatRetrieved time.Time
	heartbeatFailed    bool

	discarded int
	partial   bool
}

type match struct {
	label   string
	id      string
	monitor monitor
	found   bool
	// ambiguous reports a configured name that two or more monitors have.
	ambiguous bool
}

// Snapshot reads the status page and the current heartbeat of each monitor.
func (c *Client) Snapshot(ctx context.Context, serviceID string, binding Binding, max int) (Result, error) {
	data, err := c.read(ctx, serviceID, binding)
	if err != nil {
		return Result{}, err
	}
	result := Result{
		Discarded:       data.discarded,
		Partial:         data.partial,
		MissingExpected: false,
		EmptyResult:     false,
	}
	limit := c.limit(max)
	unreadable := data.pageUnreadable
	for _, entry := range data.matches {
		if entry.ambiguous {
			result.Partial = true
			result.Items = append(result.Items, c.emptyItem(serviceID, entry, "ambiguous", data.pageCollected, data.pageRetrieved, false))
			continue
		}
		if !entry.found {
			if unreadable {
				// An unreadable monitor record can be the configured monitor.
				continue
			}
			result.MissingExpected = true
			result.Items = append(result.Items, c.missingItem(serviceID, entry.label, data.pageCollected, data.pageRetrieved))
			continue
		}
		if data.heartbeatFailed {
			result.Partial = true
			result.Items = append(result.Items, c.failedItem(serviceID, entry, data.pageCollected, data.pageRetrieved))
			continue
		}
		raw, present := data.heartbeat[entry.id]
		if !present {
			result.EmptyResult = true
			result.Items = append(result.Items, c.emptyItem(serviceID, entry, "no_heartbeat", data.heartbeatCollected, data.heartbeatRetrieved, false))
			continue
		}
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
			result.Partial = true
			result.Discarded++
			result.Items = append(result.Items, c.emptyItem(serviceID, entry, "unknown", data.heartbeatCollected, data.heartbeatRetrieved, false))
			continue
		}
		var records []json.RawMessage
		if err := json.Unmarshal(raw, &records); err != nil {
			result.Partial = true
			result.Discarded++
			result.Items = append(result.Items, c.emptyItem(serviceID, entry, "unknown", data.heartbeatCollected, data.heartbeatRetrieved, false))
			continue
		}
		if len(records) == 0 {
			result.EmptyResult = true
			result.Items = append(result.Items, c.emptyItem(serviceID, entry, "no_heartbeat", data.heartbeatCollected, data.heartbeatRetrieved, false))
			continue
		}
		beats, discarded := decodeBeats(records)
		if discarded > 0 {
			result.Partial = true
			result.Discarded += discarded
		}
		if len(beats) == 0 {
			result.Items = append(result.Items, c.emptyItem(serviceID, entry, "unknown", data.heartbeatCollected, data.heartbeatRetrieved, false))
			continue
		}
		latest := beats[len(beats)-1]
		result.Items = append(result.Items, c.beatItem(serviceID, entry.label, entry.id, latest, data.heartbeatRetrieved, false, false))
	}
	for index := range result.Items {
		result.Items[index].Order = index
	}
	var truncated bool
	result.Items, truncated = boundItems(result.Items, limit)
	result.Truncated = truncated
	for index := range result.Items {
		result.Items[index].Order = index
	}
	return result, nil
}

// severityRank orders the severities for a snapshot bound. A worse severity
// goes first, so a failing item survives the item bound.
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

// boundItems keeps the worst items of a snapshot read. The kept items return to
// the published order, so the bound does not change the item order.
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

// Window reads the heartbeats inside a time window.
func (c *Client) Window(ctx context.Context, serviceID string, binding Binding, start, end time.Time, max int) (Result, error) {
	data, err := c.read(ctx, serviceID, binding)
	if err != nil {
		return Result{}, err
	}
	result := Result{
		Discarded:       data.discarded,
		Partial:         data.partial,
		MissingExpected: false,
	}
	unreadable := data.pageUnreadable
	type candidate struct {
		item  evidence.Item
		when  time.Time
		label string
	}
	var candidates []candidate
	for _, entry := range data.matches {
		if entry.ambiguous {
			result.Partial = true
			continue
		}
		if !entry.found {
			if unreadable {
				continue
			}
			result.MissingExpected = true
			continue
		}
		if data.heartbeatFailed {
			result.Partial = true
			continue
		}
		raw, present := data.heartbeat[entry.id]
		if !present {
			result.EmptyResult = true
			continue
		}
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
			result.Partial = true
			result.Discarded++
			continue
		}
		var records []json.RawMessage
		if err := json.Unmarshal(raw, &records); err != nil {
			result.Partial = true
			result.Discarded++
			continue
		}
		if len(records) == 0 {
			result.EmptyResult = true
			continue
		}
		beats, discarded := decodeBeats(records)
		if discarded > 0 {
			result.Partial = true
			result.Discarded += discarded
		}
		if len(beats) == 0 {
			continue
		}
		// The source gives at most one hundred records and no total. When the
		// oldest record is later than the window start, older records can exist
		// outside the response.
		if beats[0].time.After(start) {
			result.RetentionLimited = true
		}
		previousState := ""
		hasPrevious := false
		for _, record := range beats {
			state, _ := statusState(record.status)
			change := hasPrevious && state != previousState
			if record.time.Before(start) || record.time.After(end) {
				// The state before the window start shows if the first
				// heartbeat of the window is a change.
				previousState, hasPrevious = state, true
				continue
			}
			item := c.beatItem(serviceID, entry.label, entry.id, record, data.heartbeatRetrieved, change, true)
			item.WindowStart = timePtr(start)
			item.WindowEnd = timePtr(end)
			candidates = append(candidates, candidate{item: item, when: record.time, label: entry.label})
			previousState = state
			hasPrevious = true
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if !candidates[i].when.Equal(candidates[j].when) {
			return candidates[i].when.Before(candidates[j].when)
		}
		return candidates[i].label < candidates[j].label
	})
	limit := c.limit(max)
	if len(candidates) > limit {
		candidates = candidates[len(candidates)-limit:]
		result.Truncated = true
	}
	result.Items = make([]evidence.Item, 0, len(candidates))
	for index, entry := range candidates {
		entry.item.Order = index
		result.Items = append(result.Items, entry.item)
	}
	return result, nil
}

// read sends the two fixed GET routes and matches every configured monitor
// against the complete status page.
func (c *Client) read(ctx context.Context, serviceID string, binding Binding) (readData, error) {
	var data readData
	slug := strings.TrimSpace(binding.Slug)
	if !validSlug(slug) {
		return data, errors.New("uptime_kuma slug must be a safe lowercase name")
	}
	monitors := normalizeMonitors(binding.Monitors)
	if len(monitors) == 0 {
		return data, errors.New("uptime_kuma binding has no monitor")
	}
	if c.HTTP == nil || c.DestName == "" {
		return data, errors.New("the uptime_kuma adapter has no destination")
	}

	pageBody, collected, retrieved, err := c.get(ctx, StatusPagePath+url.PathEscape(slug), "status page")
	if err != nil {
		return data, err
	}
	data.pageCollected, data.pageRetrieved = collected, retrieved
	pageMonitors, discarded, partial, unreadable, err := decodePage(pageBody)
	if err != nil {
		return data, err
	}
	data.pageMonitors = pageMonitors
	data.pageDiscarded = discarded
	data.pagePartial = partial
	data.pageUnreadable = unreadable
	data.discarded += discarded
	if partial {
		data.partial = true
	}
	data.matches = matchMonitors(monitors, pageMonitors, unreadable)

	heartBody, heartCollected, heartRetrieved, err := c.get(ctx, HeartbeatPath+url.PathEscape(slug), "heartbeat list")
	if err != nil {
		var coded interface{ Reason() string }
		if errors.As(err, &coded) && coded.Reason() == "authentication_failed" {
			return data, err
		}
		data.heartbeatFailed = true
		data.heartbeatCollected, data.heartbeatRetrieved = collected, retrieved
		data.partial = true
		return data, nil
	}
	data.heartbeatCollected, data.heartbeatRetrieved = heartCollected, heartRetrieved
	list, err := decodeHeartbeats(heartBody)
	if err != nil {
		return data, err
	}
	data.heartbeat = list
	return data, nil
}

func normalizeMonitors(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, raw := range values {
		value := strings.TrimSpace(raw)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func matchMonitors(configured []string, page []monitor, unreadable bool) []match {
	byID := make(map[string]monitor, len(page))
	byName := make(map[string][]monitor, len(page))
	for _, record := range page {
		byID[record.id] = record
		if record.name != "" {
			byName[record.name] = append(byName[record.name], record)
		}
	}
	seen := make(map[string]bool, len(configured))
	out := make([]match, 0, len(configured))
	for _, label := range configured {
		entry := match{label: label}
		if record, ok := byID[label]; ok {
			entry.id, entry.monitor, entry.found = record.id, record, true
		} else if records := byName[label]; len(records) == 1 {
			entry.id, entry.monitor, entry.found = records[0].id, records[0], true
		} else {
			entry.ambiguous = len(records) > 1
		}
		if entry.found {
			if seen[entry.id] {
				continue
			}
			seen[entry.id] = true
		}
		out = append(out, entry)
	}
	return out
}

// limit gives the item bound of one read.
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

// validSlug accepts a lowercase slug without path or query characters.
func validSlug(value string) bool {
	if value == "" || len(value) > 64 {
		return false
	}
	for index, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case r == '.' || r == '_' || r == '-':
			if index == 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// get reads one fixed route. Both responses hold configuration and monitor
// data, so they stay out of the source cache.
func (c *Client) get(ctx context.Context, path, label string) ([]byte, time.Time, time.Time, error) {
	headers := make(map[string]string, len(c.Headers)+1)
	for name, value := range c.Headers {
		headers[name] = value
	}
	headers["Accept"] = "application/json"
	resp, body, err := c.HTTP.Get(httpx.WithoutStore(ctx), c.DestName, path, headers)
	if err != nil {
		return nil, time.Time{}, time.Time{}, err
	}
	if resp != nil && resp.Body != nil {
		defer func() { _ = resp.Body.Close() }()
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, time.Time{}, time.Time{}, codedError{message: fmt.Sprintf("uptime_kuma authentication failed with HTTP %d", resp.StatusCode), reason: "authentication_failed"}
	default:
		return nil, time.Time{}, time.Time{}, fmt.Errorf("uptime_kuma %s returned HTTP %d", label, resp.StatusCode)
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, time.Time{}, time.Time{}, fmt.Errorf("uptime_kuma %s returned an empty body", label)
	}
	collected := httpx.CollectionTime(resp, c.now())
	retrieved := c.now().UTC()
	if retrieved.Before(collected) {
		retrieved = collected
	}
	return body, collected, retrieved, nil
}

type codedError struct {
	message string
	reason  string
}

func (e codedError) Error() string  { return e.message }
func (e codedError) Reason() string { return e.reason }

// decodePage reads the public monitor records. A missing or null group list
// is an error, not an empty page.
func decodePage(body []byte) ([]monitor, int, bool, bool, error) {
	raw := bytes.TrimSpace(body)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, 0, false, false, errors.New("uptime_kuma status page gave no object")
	}
	var envelope struct {
		PublicGroupList json.RawMessage `json:"publicGroupList"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, 0, false, false, fmt.Errorf("uptime_kuma status page decode: %w", err)
	}
	groupsRaw := bytes.TrimSpace(envelope.PublicGroupList)
	if len(groupsRaw) == 0 || bytes.Equal(groupsRaw, []byte("null")) {
		return nil, 0, false, false, errors.New("uptime_kuma status page has no publicGroupList")
	}
	var groups []json.RawMessage
	if err := json.Unmarshal(groupsRaw, &groups); err != nil {
		return nil, 0, false, false, fmt.Errorf("uptime_kuma publicGroupList decode: %w", err)
	}
	var out []monitor
	seen := map[string]bool{}
	discarded := 0
	partial := false
	unreadable := false
	for _, rawGroup := range groups {
		if bytes.Equal(bytes.TrimSpace(rawGroup), []byte("null")) {
			discarded++
			partial, unreadable = true, true
			continue
		}
		var group struct {
			MonitorList json.RawMessage `json:"monitorList"`
		}
		if err := json.Unmarshal(rawGroup, &group); err != nil {
			discarded++
			partial, unreadable = true, true
			continue
		}
		listRaw := bytes.TrimSpace(group.MonitorList)
		if len(listRaw) == 0 || bytes.Equal(listRaw, []byte("null")) {
			discarded++
			partial, unreadable = true, true
			continue
		}
		var monitorList []json.RawMessage
		if err := json.Unmarshal(listRaw, &monitorList); err != nil {
			discarded++
			partial, unreadable = true, true
			continue
		}
		for _, rawMonitor := range monitorList {
			var item struct {
				ID   json.RawMessage `json:"id"`
				Name json.RawMessage `json:"name"`
			}
			if err := json.Unmarshal(rawMonitor, &item); err != nil {
				discarded++
				partial, unreadable = true, true
				continue
			}
			id, ok := parseInteger(item.ID)
			if !ok || id <= 0 {
				discarded++
				partial, unreadable = true, true
				continue
			}
			idText := strconv.FormatInt(id, 10)
			name := ""
			if nameRaw := bytes.TrimSpace(item.Name); len(nameRaw) > 0 && !bytes.Equal(nameRaw, []byte("null")) {
				if err := json.Unmarshal(nameRaw, &name); err != nil {
					discarded++
					partial, unreadable = true, true
					continue
				}
			}
			if seen[idText] {
				// Two records with one identifier must not give two items.
				discarded++
				partial, unreadable = true, true
				continue
			}
			seen[idText] = true
			out = append(out, monitor{id: idText, name: name})
		}
	}
	return out, discarded, partial, unreadable, nil
}

// decodeHeartbeats reads the heartbeat list map. A missing or null map is an
// error, not an empty page.
func decodeHeartbeats(body []byte) (map[string]json.RawMessage, error) {
	raw := bytes.TrimSpace(body)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, errors.New("uptime_kuma heartbeat list gave no object")
	}
	var envelope struct {
		HeartbeatList json.RawMessage `json:"heartbeatList"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("uptime_kuma heartbeat list decode: %w", err)
	}
	listRaw := bytes.TrimSpace(envelope.HeartbeatList)
	if len(listRaw) == 0 || bytes.Equal(listRaw, []byte("null")) {
		return nil, errors.New("uptime_kuma heartbeat list has no heartbeatList member")
	}
	var list map[string]json.RawMessage
	if err := json.Unmarshal(listRaw, &list); err != nil {
		return nil, fmt.Errorf("uptime_kuma heartbeatList decode: %w", err)
	}
	return list, nil
}

// decodeBeats reads the public heartbeat fields. The msg field is empty on
// the public route and never enters the adapter.
func decodeBeats(records []json.RawMessage) ([]beat, int) {
	out := make([]beat, 0, len(records))
	discarded := 0
	for _, raw := range records {
		var record struct {
			Status json.RawMessage `json:"status"`
			Time   json.RawMessage `json:"time"`
			Ping   json.RawMessage `json:"ping"`
		}
		if err := json.Unmarshal(raw, &record); err != nil {
			discarded++
			continue
		}
		status, ok := parseInteger(record.Status)
		if !ok {
			discarded++
			continue
		}
		var timeText string
		if len(bytes.TrimSpace(record.Time)) == 0 || json.Unmarshal(record.Time, &timeText) != nil {
			discarded++
			continue
		}
		parsed, err := time.ParseInLocation(beatTimeLayout, timeText, time.UTC)
		if err != nil || parsed.Unix() <= 0 {
			discarded++
			continue
		}
		entry := beat{status: status, time: parsed.UTC()}
		pingRaw := bytes.TrimSpace(record.Ping)
		if len(pingRaw) > 0 && !bytes.Equal(pingRaw, []byte("null")) {
			// A ping monitor stores a decimal number. An unusable ping does not
			// remove a valid status and time.
			var ping float64
			if json.Unmarshal(pingRaw, &ping) == nil && ping >= 0 {
				entry.ping, entry.hasPing = ping, true
			}
		}
		out = append(out, entry)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].time.Before(out[j].time) })
	return out, discarded
}

func parseInteger(raw json.RawMessage) (int64, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return 0, false
	}
	if raw[0] != '-' && (raw[0] < '0' || raw[0] > '9') {
		return 0, false
	}
	value, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

// statusState maps the status numbers of src/util.js and the Heartbeat class.
func statusState(status int64) (string, evidence.Severity) {
	switch status {
	case 0:
		return "down", evidence.SeverityError
	case 1:
		return "up", evidence.SeverityInfo
	case 2:
		return "pending", evidence.SeverityWarning
	case 3:
		return "maintenance", evidence.SeverityInfo
	default:
		return "unknown", evidence.SeverityUnknown
	}
}

func (c *Client) cleanLabel(label string) (string, int, bool) {
	return redaction.ApplyAndTruncate(c.Redact, label, labelMax)
}

func (c *Client) beatItem(serviceID, label, monitorID string, record beat, retrieved time.Time, change, inWindow bool) evidence.Item {
	cleanLabel, labelRed, labelCut := c.cleanLabel(label)
	state, severity := statusState(record.status)
	attrs := map[string]any{
		"monitor":           cleanLabel,
		"found":             true,
		"state":             state,
		"source_status":     record.status,
		"source_time_known": true,
		"source_zone_known": true,
	}
	if inWindow {
		attrs["change"] = change
	}
	if record.hasPing {
		attrs["ping_ms"] = record.ping
	}
	summary := "uptime_kuma monitor=" + cleanLabel + " state=" + state
	if inWindow {
		summary += fmt.Sprintf(" change=%t", change)
	}
	summary, summaryRed, summaryCut := redaction.ApplyAndTruncate(c.Redact, summary, summaryMax)
	return evidence.Item{
		ID:                evidence.NewOpaqueID("ev"),
		ServiceID:         serviceID,
		Source:            Kind,
		SourceID:          c.monitorSourceID(monitorID),
		Kind:              evidence.KindEndpointCheck,
		ObservedAt:        record.time,
		RetrievedAt:       retrieved,
		Summary:           summary,
		Severity:          severity,
		Attributes:        attrs,
		Truncated:         labelCut || summaryCut,
		RedactionsApplied: labelRed + summaryRed,
		Freshness:         evidence.ComputeFreshness(record.time, retrieved),
		Untrusted:         true,
	}
}

// emptyItem gives the explicit outcome of a matched monitor that has no usable
// heartbeat. It never reports a missing heartbeat as down.
func (c *Client) emptyItem(serviceID string, entry match, state string, collected, retrieved time.Time, failed bool) evidence.Item {
	cleanLabel, labelRed, labelCut := c.cleanLabel(entry.label)
	identity := entry.id
	if !entry.found {
		identity = "missing:" + entry.label
	}
	attrs := map[string]any{
		"monitor": cleanLabel,
		// Only a matched monitor is found. A name that two monitors carry
		// identifies no monitor, so the item reports an absent identity.
		"found":             entry.found,
		"state":             state,
		"source_time_known": false,
	}
	if failed {
		attrs["route_failed"] = true
	}
	summary := "uptime_kuma monitor=" + cleanLabel + " has no usable heartbeat"
	if failed {
		summary = "uptime_kuma monitor=" + cleanLabel + " heartbeat route failed"
	}
	if state == "ambiguous" {
		summary = "uptime_kuma monitor=" + cleanLabel + " names more than one monitor"
	}
	summary, summaryRed, summaryCut := redaction.ApplyAndTruncate(c.Redact, summary, summaryMax)
	return evidence.Item{
		ID:                evidence.NewOpaqueID("ev"),
		ServiceID:         serviceID,
		Source:            Kind,
		SourceID:          c.monitorSourceID(identity),
		Kind:              evidence.KindEndpointCheck,
		ObservedAt:        collected,
		RetrievedAt:       retrieved,
		Summary:           summary,
		Severity:          evidence.SeverityUnknown,
		Attributes:        attrs,
		Truncated:         labelCut || summaryCut,
		RedactionsApplied: labelRed + summaryRed,
		Freshness:         evidence.FreshnessUnknown,
		Untrusted:         true,
	}
}

func (c *Client) failedItem(serviceID string, entry match, collected, retrieved time.Time) evidence.Item {
	return c.emptyItem(serviceID, entry, "unknown", collected, retrieved, true)
}

func (c *Client) missingItem(serviceID, label string, collected, retrieved time.Time) evidence.Item {
	cleanLabel, labelRed, labelCut := c.cleanLabel(label)
	summary := "uptime_kuma monitor=" + cleanLabel + " absent from the status page"
	summary, summaryRed, summaryCut := redaction.ApplyAndTruncate(c.Redact, summary, summaryMax)
	return evidence.Item{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   serviceID,
		Source:      Kind,
		SourceID:    c.monitorSourceID("missing:" + label),
		Kind:        evidence.KindEndpointCheck,
		ObservedAt:  collected,
		RetrievedAt: retrieved,
		Summary:     summary,
		Severity:    evidence.SeverityUnknown,
		Attributes: map[string]any{
			"monitor":           cleanLabel,
			"found":             false,
			"state":             "missing",
			"source_time_known": false,
		},
		Truncated:         labelCut || summaryCut,
		RedactionsApplied: labelRed + summaryRed,
		Freshness:         evidence.FreshnessMissing,
		Untrusted:         true,
	}
}

// monitorSourceID gives a keyed opaque id for one upstream monitor identifier.
func (c *Client) monitorSourceID(monitorID string) string {
	c.keyOnce.Do(func() {
		c.key = make([]byte, 32)
		if _, err := rand.Read(c.key); err != nil {
			sum := sha256.Sum256([]byte("uptime_kuma:" + c.DestName))
			c.key = sum[:]
		}
	})
	mac := hmac.New(sha256.New, c.key)
	_, _ = mac.Write([]byte(monitorID))
	return "monitor_" + hex.EncodeToString(mac.Sum(nil)[:16])
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

func timePtr(value time.Time) *time.Time {
	return &value
}
