// Package alertmanager contains the read-only Alertmanager v2 adapter.
//
// The adapter reads three routes of the v2 API: the status route proves that
// the instance serves API v2, the alerts route returns the alerts that the
// server considers active, and the silences route returns the silences. An
// alert that a silence or an inhibition covers is still an active alert.
package alertmanager

import (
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
	"strings"
	"sync"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// Kind is the source kind of this adapter.
const Kind evidence.SourceKind = "alertmanager"

// Routes of the covered API version.
const (
	statusPath   = "/api/v2/status"
	alertsPath   = "/api/v2/alerts"
	silencesPath = "/api/v2/silences"
)

// Bounds of one evidence item.
const (
	// alertnameLabel is the only label whose value enters the evidence. Every
	// other label value and name stays out, because a label value is free text.
	alertnameLabel = "alertname"
	labelValueMax  = 256
	summaryMax     = 512
	sourceIDMax    = 128
	// silenceIDsMax bounds the silence references that one alert shows. The
	// count stays exact.
	silenceIDsMax = 8
	// filtersMax bounds the configured filter expressions of one binding.
	filtersMax      = 8
	defaultMaxItems = 200
)

// Filters are the fixed query filters of one binding. They come from the
// configuration, never from a tool argument.
type Filters struct {
	// Alerts holds the matcher expressions that the alerts route receives.
	Alerts []string
	// Silences holds the matcher expressions that the silences route receives.
	Silences []string
}

// Result is one read with its coverage counters.
type Result struct {
	Items []evidence.Item
	// Truncated reports that the record bound dropped records.
	Truncated bool
	// Discarded counts records that the adapter cannot use.
	Discarded int
	// UnknownTime counts records without a usable source time.
	UnknownTime int
}

// Client reads one configured Alertmanager source.
type Client struct {
	HTTP     *httpx.LockedClient
	DestName string
	Headers  map[string]string
	Redact   *redaction.Engine
	Now      func() time.Time
	// MaxItems bounds the records of one read. The server sets it from the
	// effective limits.
	MaxItems int

	silenceOnce sync.Once
	silenceKey  []byte
}

// Snapshot reads the current alert and silence state.
//
// The adapter reads the status route first. An instance that does not serve
// API v2 fails the whole read, so a v1 instance cannot look like an instance
// without alerts.
func (c *Client) Snapshot(ctx context.Context, serviceID string, filters Filters, max int) (Result, error) {
	if err := c.checkStatus(ctx); err != nil {
		return Result{}, err
	}
	return c.collect(ctx, serviceID, filters, nil, max)
}

// readWindow is the time range of one incident read.
type readWindow struct {
	start time.Time
	end   time.Time
}

// overlaps reports whether the interval that starts at first and ends at last
// meets the window. A zero last is an open end, so the interval runs past the
// window.
func (w readWindow) overlaps(first, last time.Time) bool {
	if first.After(w.end) {
		return false
	}
	return last.IsZero() || !last.Before(w.start)
}

// Window reads the alerts and the silences whose active interval overlaps the
// window. It reads the status route first, so a v1 instance cannot look like an
// instance with no alert inside the window.
func (c *Client) Window(ctx context.Context, serviceID string, filters Filters, start, end time.Time, max int) (Result, error) {
	if err := c.checkStatus(ctx); err != nil {
		return Result{}, err
	}
	window := readWindow{start: start.UTC(), end: end.UTC()}
	res, err := c.collect(ctx, serviceID, filters, &window, max)
	for index := range res.Items {
		res.Items[index].WindowStart = timePtr(window.start)
		res.Items[index].WindowEnd = timePtr(window.end)
	}
	return res, err
}

// collect reads the alerts and the silences. A non-nil window selects the
// records whose interval overlaps it; a nil window keeps every record.
func (c *Client) collect(ctx context.Context, serviceID string, filters Filters, window *readWindow, max int) (Result, error) {
	var result Result
	alertBody, alertsCollected, err := c.get(ctx, "alerts", filteredPath(alertsPath, filters.Alerts))
	if err != nil {
		return Result{}, err
	}
	alertRecords, err := decodeRecords(alertBody)
	if err != nil {
		return Result{}, fmt.Errorf("alertmanager alerts decode: invalid response")
	}
	silenceBody, silencesCollected, err := c.get(ctx, "silences", filteredPath(silencesPath, filters.Silences))
	if err != nil {
		return Result{}, err
	}
	silenceRecords, err := decodeRecords(silenceBody)
	if err != nil {
		return Result{}, fmt.Errorf("alertmanager silences decode: invalid response")
	}
	// A cache hit keeps the collection time of each list. The read time is now.
	retrievedAt := c.now()
	candidates := make([]candidate, 0, len(alertRecords)+len(silenceRecords))
	index := 0
	for _, raw := range alertRecords {
		var record alertRecord
		if err := json.Unmarshal(raw, &record); err != nil {
			result.Discarded++
			continue
		}
		item, known, ok := c.alertItem(serviceID, record, alertsCollected, retrievedAt)
		if !ok {
			result.Discarded++
			continue
		}
		if !known {
			result.UnknownTime++
		}
		if window != nil {
			if !known {
				// A record without a source time cannot overlap a window.
				continue
			}
			// An endsAt at or after the collection time is the resolve timeout
			// of an alert that still fires, not an observed end, so the alert
			// interval stays open. The comparison uses the collection time of
			// this body, because that is the time that sets ends_at_passed.
			last, lastKnown := sourceTime(record.EndsAt)
			if lastKnown && !last.Before(alertsCollected) {
				last = time.Time{}
			}
			if !lastKnown {
				last = time.Time{}
			}
			if !window.overlaps(item.ObservedAt, last) {
				continue
			}
			if item.ObservedAt.Before(window.start) {
				item.Attributes["started_before_window"] = true
			}
		}
		class := alertClass(item)
		candidates = append(candidates, candidate{item: item, class: class, index: index})
		index++
	}
	for _, raw := range silenceRecords {
		var record silenceRecord
		if err := json.Unmarshal(raw, &record); err != nil {
			result.Discarded++
			continue
		}
		item, known, ok := c.silenceItem(serviceID, record, silencesCollected, retrievedAt)
		if !ok {
			result.Discarded++
			continue
		}
		if !known {
			result.UnknownTime++
		}
		if window != nil {
			if !known {
				continue
			}
			// A silence ends at its endsAt, because the server counts a
			// silence as expired at that time.
			last, _ := sourceTime(record.EndsAt)
			if !window.overlaps(item.ObservedAt, last) {
				continue
			}
			if item.ObservedAt.Before(window.start) {
				item.Attributes["started_before_window"] = true
			}
		}
		class := silenceClass(silenceState(record.Status.State))
		candidates = append(candidates, candidate{item: item, class: class, index: index})
		index++
	}
	kept, trimmed := selectItems(candidates, c.limit(max))
	result.Items = kept
	result.Truncated = trimmed
	return result, nil
}

// candidate holds one item of a read with its selection class and its position
// in the response.
type candidate struct {
	item  evidence.Item
	class int
	index int
}

// alertClass orders the alerts of one read. An alert whose endsAt has passed is
// not firing, so an alert that still fires comes first.
func alertClass(item evidence.Item) int {
	if passed, ok := item.Attributes["ends_at_passed"].(bool); ok && passed {
		return 1
	}
	return 0
}

// silenceClass orders the silences of one read. An active silence comes first,
// then a pending one, then an expired or unknown one.
func silenceClass(state string) int {
	switch state {
	case "active":
		return 2
	case "pending":
		return 3
	default:
		return 4
	}
}

// selectItems chooses the items of one read. A lower class wins, then the
// newest source time, then the response order. The kept items stay in timeline
// order, oldest first, so the selection does not change that order.
func selectItems(candidates []candidate, bound int) ([]evidence.Item, bool) {
	ordered := append([]candidate(nil), candidates...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].class != ordered[j].class {
			return ordered[i].class < ordered[j].class
		}
		if !ordered[i].item.ObservedAt.Equal(ordered[j].item.ObservedAt) {
			return ordered[i].item.ObservedAt.After(ordered[j].item.ObservedAt)
		}
		return ordered[i].index < ordered[j].index
	})
	trimmed := bound > 0 && len(ordered) > bound
	if trimmed {
		ordered = ordered[:bound]
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if !ordered[i].item.ObservedAt.Equal(ordered[j].item.ObservedAt) {
			return ordered[i].item.ObservedAt.Before(ordered[j].item.ObservedAt)
		}
		return ordered[i].index < ordered[j].index
	})
	items := make([]evidence.Item, 0, len(ordered))
	for position, entry := range ordered {
		item := entry.item
		item.Order = position
		items = append(items, item)
	}
	return items, trimmed
}

// limit gives the record bound of one read.
func (c *Client) limit(requested int) int {
	bound := c.MaxItems
	if bound <= 0 {
		bound = defaultMaxItems
	}
	if requested <= 0 || requested > bound {
		return bound
	}
	return requested
}

// get reads one route and gives the body with the collection time.
func (c *Client) get(ctx context.Context, name, path string) ([]byte, time.Time, error) {
	resp, body, err := c.HTTP.Get(ctx, c.DestName, path, c.Headers) //nolint:bodyclose // the client closes the body
	if err != nil {
		return nil, time.Time{}, err
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, time.Time{}, fmt.Errorf("alertmanager authentication failed with HTTP %d on %s", resp.StatusCode, name)
	default:
		return nil, time.Time{}, fmt.Errorf("alertmanager route %s returned HTTP %d", name, resp.StatusCode)
	}
	return body, httpx.CollectionTime(resp, c.now()), nil
}

// checkStatus proves that the instance serves API v2. The status route also
// carries the running configuration. The adapter does not decode it, and the
// body stays out of the source cache.
func (c *Client) checkStatus(ctx context.Context) error {
	body, _, err := c.get(httpx.WithoutStore(ctx), "status", statusPath)
	if err != nil {
		return err
	}
	var doc statusEnvelope
	if err := json.Unmarshal(body, &doc); err != nil {
		return errors.New("alertmanager status decode: invalid response")
	}
	if strings.TrimSpace(doc.Cluster.Status) == "" {
		// Each v2 status has a cluster state, so another service answered.
		return errors.New("alertmanager status has no cluster state")
	}
	return nil
}

// statusEnvelope holds the only status field that the adapter decodes.
type statusEnvelope struct {
	Cluster struct {
		Status string `json:"status"`
	} `json:"cluster"`
}

// alertRecord holds the alert fields that the evidence keeps. Annotations,
// receivers, the generator URL, and the raw label set stay out.
type alertRecord struct {
	Labels      map[string]string `json:"labels"`
	StartsAt    string            `json:"startsAt"`
	EndsAt      string            `json:"endsAt"`
	Fingerprint string            `json:"fingerprint"`
	Status      struct {
		State       string   `json:"state"`
		SilencedBy  []string `json:"silencedBy"`
		InhibitedBy []string `json:"inhibitedBy"`
		MutedBy     []string `json:"mutedBy"`
	} `json:"status"`
}

// matcher holds one silence matcher. The adapter keeps only the flags and the
// value, and it shows the value only for the alertname label.
type matcher struct {
	Name    string `json:"name"`
	Value   string `json:"value"`
	IsRegex bool   `json:"isRegex"`
	IsEqual *bool  `json:"isEqual"`
}

// silenceRecord holds the silence fields that the evidence keeps. The comment
// and the creator stay out.
type silenceRecord struct {
	ID       string `json:"id"`
	StartsAt string `json:"startsAt"`
	EndsAt   string `json:"endsAt"`
	Status   struct {
		State string `json:"state"`
	} `json:"status"`
	Matchers []matcher `json:"matchers"`
}

// alertItem builds the evidence of one alert. known reports that the record
// carries a usable source time.
func (c *Client) alertItem(serviceID string, record alertRecord, collectedAt, retrievedAt time.Time) (evidence.Item, bool, bool) {
	fingerprint := strings.TrimSpace(record.Fingerprint)
	if fingerprint == "" {
		// Without the fingerprint the alert has no stable identity, so two
		// records cannot be told apart.
		return evidence.Item{}, false, false
	}
	sourceID, idRedactions, idCut := redaction.ApplyAndTruncate(c.Redact, fingerprint, sourceIDMax)
	state := alertState(record.Status.State)
	observed, known := sourceTime(record.StartsAt)
	if !known {
		// The record stays evidence, and its time is the collection time.
		observed = collectedAt
	}
	endsAt, endsKnown := sourceTime(record.EndsAt)
	passed := endsKnown && endsAt.Before(collectedAt)
	label := state
	if passed {
		// The server says the alert ends before the collection. It is not firing,
		// and the adapter does not claim that it resolved.
		label = "past_ends_at"
	}
	name, nameRedactions, nameCut := c.alertname(record.Labels)
	parts := []string{"alertmanager alert " + label}
	if name != "" {
		parts = append(parts, alertnameLabel+"="+name)
	}
	summary, summaryRedactions, summaryCut := redaction.ApplyAndTruncate(c.Redact, strings.Join(parts, " "), summaryMax)
	attrs := map[string]any{
		"state":             state,
		"source_time_known": known,
	}
	if known {
		attrs["source_zone_known"] = true
	}
	if name != "" {
		attrs[alertnameLabel] = name
	}
	if endsKnown {
		attrs["ends_at"] = endsAt.Format(time.RFC3339Nano)
		attrs["ends_at_passed"] = passed
	}
	if dropped := droppedLabels(record.Labels); dropped > 0 {
		attrs["labels_dropped"] = dropped
	}
	ids, total, idCutOverflow := c.silenceRefs(record.Status.SilencedBy)
	if total > 0 {
		attrs["silenced_by"] = ids
		attrs["silenced_by_count"] = total
	}
	if inhibited := len(record.Status.InhibitedBy); inhibited > 0 {
		attrs["inhibited_by_count"] = inhibited
	}
	if muted := len(record.Status.MutedBy); muted > 0 {
		// These are names of mute time intervals and not silence identifiers.
		attrs["muted_by_count"] = muted
	}
	item := evidence.Item{
		ID:                evidence.NewOpaqueID("ev"),
		ServiceID:         serviceID,
		Source:            Kind,
		SourceID:          sourceID,
		Kind:              evidence.KindAlertState,
		ObservedAt:        observed,
		RetrievedAt:       retrievedAt,
		Summary:           summary,
		Severity:          alertSeverity(state, passed),
		Attributes:        attrs,
		Truncated:         idCut || nameCut || summaryCut || idCutOverflow,
		RedactionsApplied: idRedactions + nameRedactions + summaryRedactions,
		Freshness:         evidence.ComputeFreshness(observed, retrievedAt),
		Untrusted:         true,
	}
	if !known {
		item.Freshness = evidence.FreshnessUnknown
	}
	return item, known, true
}

// silenceItem builds the evidence of one silence. The silence id becomes a
// keyed opaque id, so an alert can point at the same silence without the
// evidence showing the upstream identifier.
func (c *Client) silenceItem(serviceID string, record silenceRecord, collectedAt, retrievedAt time.Time) (evidence.Item, bool, bool) {
	id := strings.TrimSpace(record.ID)
	if id == "" {
		return evidence.Item{}, false, false
	}
	state := silenceState(record.Status.State)
	observed, known := sourceTime(record.StartsAt)
	if !known {
		observed = collectedAt
	}
	endsAt, endsKnown := sourceTime(record.EndsAt)
	name, kind, nameRedactions, nameCut := c.silenceAlert(record.Matchers)
	parts := []string{fmt.Sprintf("alertmanager silence %s matchers=%d", state, len(record.Matchers))}
	if name != "" {
		parts = append(parts, alertnameLabel+"="+name)
	}
	if kind != "" {
		parts = append(parts, "matcher_"+alertnameLabel+"_kind="+kind)
	}
	summary, summaryRedactions, summaryCut := redaction.ApplyAndTruncate(c.Redact, strings.Join(parts, " "), summaryMax)
	attrs := map[string]any{
		"state":             state,
		"matcher_count":     len(record.Matchers),
		"source_time_known": known,
	}
	if known {
		attrs["source_zone_known"] = true
	}
	if name != "" {
		attrs[alertnameLabel] = name
	}
	if kind != "" {
		attrs["matcher_"+alertnameLabel+"_kind"] = kind
	}
	if endsKnown {
		attrs["ends_at"] = endsAt.Format(time.RFC3339Nano)
	}
	item := evidence.Item{
		ID:                evidence.NewOpaqueID("ev"),
		ServiceID:         serviceID,
		Source:            Kind,
		SourceID:          c.silenceRef(id),
		Kind:              evidence.KindAlertState,
		ObservedAt:        observed,
		RetrievedAt:       retrievedAt,
		Summary:           summary,
		Severity:          silenceSeverity(state),
		Attributes:        attrs,
		Truncated:         nameCut || summaryCut,
		RedactionsApplied: nameRedactions + summaryRedactions,
		Freshness:         evidence.ComputeFreshness(observed, retrievedAt),
		Untrusted:         true,
	}
	if !known {
		item.Freshness = evidence.FreshnessUnknown
	}
	return item, known, true
}

// alertname gives the redacted alertname of one alert and the number of labels
// that the allowlist drops.
func (c *Client) alertname(labels map[string]string) (string, int, bool) {
	raw, ok := labels[alertnameLabel]
	if !ok {
		return "", 0, false
	}
	return redaction.ApplyAndTruncate(c.Redact, strings.TrimSpace(raw), labelValueMax)
}

// droppedLabels counts the labels that the evidence does not show.
func droppedLabels(labels map[string]string) int {
	if _, ok := labels[alertnameLabel]; ok {
		return len(labels) - 1
	}
	return len(labels)
}

// silenceAlert returns the alert name that a silence matches, or the kind of
// its alert label matcher when no single equality matches one name. The v2 API
// omits isEqual for an equality matcher, and its compat layer maps the two
// flags to the four matcher types. Other matcher values stay out.
func (c *Client) silenceAlert(matchers []matcher) (string, string, int, bool) {
	count := 0
	var match matcher
	for _, matcher := range matchers {
		if strings.TrimSpace(matcher.Name) != alertnameLabel {
			continue
		}
		count++
		if count == 1 {
			match = matcher
		}
	}
	if count == 0 {
		return "", "", 0, false
	}
	if count > 1 {
		// A matcher set needs every matcher to hold, so two alertname
		// matchers do not describe one alert.
		return "", "multiple", 0, false
	}
	if kind := matcherKind(match); kind != "" {
		return "", kind, 0, false
	}
	name, redactions, cut := redaction.ApplyAndTruncate(c.Redact, strings.TrimSpace(match.Value), labelValueMax)
	return name, "", redactions, cut
}

// matcherKind states the type of an alertname matcher that does not name one
// alert. An absent isEqual flag is an equality, as in the upstream conversion.
func matcherKind(matcher matcher) string {
	equal := matcher.IsEqual == nil || *matcher.IsEqual
	switch {
	case !equal && matcher.IsRegex:
		return "negative_regex"
	case !equal:
		return "negative"
	case matcher.IsRegex:
		return "regex"
	}
	return ""
}

// silenceRefs gives the keyed ids of the silences that mute an alert. It also
// gives the upstream count and reports that the id bound cut the list.
func (c *Client) silenceRefs(silencedBy []string) ([]string, int, bool) {
	seen := make(map[string]bool, len(silencedBy))
	ids := make([]string, 0, len(silencedBy))
	for _, id := range silencedBy {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, c.silenceRef(id))
	}
	total := len(ids)
	if len(ids) > silenceIDsMax {
		return ids[:silenceIDsMax], total, true
	}
	return ids, total, false
}

// silenceRef keys one silence id. The id is stable for the process lifetime,
// so an alert and its silence point at the same value without the evidence
// showing the upstream identifier.
func (c *Client) silenceRef(id string) string {
	c.silenceOnce.Do(func() {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			key = []byte("homelab-evidence-alertmanager-silence-identity")
		}
		c.silenceKey = key
	})
	mac := hmac.New(sha256.New, c.silenceKey)
	_, _ = mac.Write([]byte(id))
	return "silence_" + hex.EncodeToString(mac.Sum(nil)[:10])
}

// alertState gives the upstream alert state, or unknown when the record holds a
// value outside the documented set.
func alertState(state string) string {
	switch strings.TrimSpace(state) {
	case "active", "suppressed", "unprocessed":
		return strings.TrimSpace(state)
	default:
		return "unknown"
	}
}

// silenceState gives the upstream silence state, or unknown when the record
// holds a value outside the documented set.
func silenceState(state string) string {
	switch strings.TrimSpace(state) {
	case "active", "pending", "expired":
		return strings.TrimSpace(state)
	default:
		return "unknown"
	}
}

// alertSeverity maps the upstream state to a presentation level. A silenced or
// inhibited alert is still an active alert, so it stays above information. A
// record whose endsAt has passed is not firing, and the adapter does not know
// more about it.
func alertSeverity(state string, passed bool) evidence.Severity {
	if passed {
		return evidence.SeverityUnknown
	}
	switch state {
	case "active":
		return evidence.SeverityError
	case "suppressed":
		return evidence.SeverityWarning
	default:
		return evidence.SeverityUnknown
	}
}

// silenceSeverity states that a silence is a configuration, not a fault.
func silenceSeverity(state string) evidence.Severity {
	if state == "unknown" {
		return evidence.SeverityUnknown
	}
	return evidence.SeverityInfo
}

// sourceTime parses one RFC3339 timestamp of the source. A zero timestamp is
// absent, and a value outside the RFC3339 year range is unusable.
func sourceTime(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	ts, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		if ts, err = time.Parse(time.RFC3339, raw); err != nil {
			return time.Time{}, false
		}
	}
	// The conversion to UTC can leave the range that JSON holds.
	ts = ts.UTC()
	if ts.Year() <= 1 || ts.Year() > 9999 {
		return time.Time{}, false
	}
	return ts, true
}

// decodeRecords reads one JSON array of records. It refuses an empty body, a
// null value, and a body that is not an array, because each of those is an
// unusable response rather than an empty result.
func decodeRecords(body []byte) ([]json.RawMessage, error) {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" || trimmed == "null" || !strings.HasPrefix(trimmed, "[") {
		return nil, errors.New("not a record array")
	}
	var records []json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &records); err != nil {
		return nil, err
	}
	return records, nil
}

// filteredPath adds the configured filters to one route. url.Values encodes
// every value, so a filter cannot add or change a query parameter.
func filteredPath(base string, filters []string) string {
	if len(filters) == 0 {
		return base
	}
	values := url.Values{}
	count := 0
	for _, filter := range filters {
		filter = strings.TrimSpace(filter)
		if filter == "" {
			continue
		}
		if count >= filtersMax {
			break
		}
		values.Add("filter", filter)
		count++
	}
	if count == 0 {
		return base
	}
	return base + "?" + values.Encode()
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

func timePtr(t time.Time) *time.Time {
	t = t.UTC()
	return &t
}
