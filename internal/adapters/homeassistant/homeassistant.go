// Package homeassistant reads Home Assistant entity state, bounded history and
// bounded logbook events as read-only evidence.
package homeassistant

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
	"strings"
	"sync"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// Kind is the source kind that this adapter serves.
const Kind evidence.SourceKind = "home_assistant"

const (
	statePathPrefix   = "/api/states/"
	historyPathPrefix = "/api/history/period/"
	logbookPathPrefix = "/api/logbook/"
	apiStatusPath     = "/api/"

	// maxEntitiesPerHistoryRequest bounds the entities of one history request.
	// Home Assistant splits filter_entity_id on a comma, so one request can
	// carry several entities.
	maxEntitiesPerHistoryRequest = 8
	// maxUnauthorizedPerRead bounds the HTTP 401 answers of one read. Home
	// Assistant counts each answer as a failed login for the client address
	// and can ban that address, so the read stops at this small number.
	maxUnauthorizedPerRead = 2

	defaultMaxItems         = 200
	defaultHistoryRetention = 24 * time.Hour
	defaultMaxWindow        = 24 * time.Hour
	defaultLogbookLimit     = 100
	maxStateRunes           = 256
	maxAttributeRunes       = 64
	maxEntityRunes          = 128
	maxCoreStateRunes       = 32
)

// Binding is the validated per-service scope of a Home Assistant source read.
type Binding struct {
	// Entities is the allowlist of entity ids. It is never empty.
	Entities []string
	// History enables the bounded history read in incident_context.
	History bool
	// Logbook enables the bounded logbook read in incident_context.
	Logbook bool
	// HistoryRetention is the configured retention span of the history read.
	HistoryRetention time.Duration
	// MaxWindow is the maximum time span of one history or logbook read.
	MaxWindow time.Duration
	// LogbookLimit caps the logbook events of one entity read.
	LogbookLimit int
}

// Result carries the evidence items and the completeness flags of one read.
type Result struct {
	Items            []evidence.Item
	Partial          bool
	Discarded        int
	Truncated        bool
	RetentionLimited bool
	WindowClamped    bool
	UnknownCoverage  bool
}

// Client reads evidence from one Home Assistant source.
type Client struct {
	HTTP     *httpx.LockedClient
	DestName string
	Headers  map[string]string
	Redact   *redaction.Engine
	Now      func() time.Time
	MaxItems int

	keyOnce sync.Once
	key     []byte
}

type reasonError struct {
	reason  string
	message string
}

func (e *reasonError) Error() string  { return e.message }
func (e *reasonError) Reason() string { return e.reason }

type statusError struct {
	code      int
	collected time.Time
	message   string
}

func (e *statusError) Error() string { return e.message }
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

func (c *Client) limit(requested int) int {
	max := c.MaxItems
	if max <= 0 {
		max = defaultMaxItems
	}
	if requested > 0 && requested < max {
		max = requested
	}
	return max
}

func (c *Client) keyedID(parts ...string) string {
	c.keyOnce.Do(func() {
		c.key = make([]byte, 32)
		if _, err := rand.Read(c.key); err != nil {
			c.key = []byte(fmt.Sprintf("home_assistant-%d", time.Now().UnixNano()))
		}
	})
	mac := hmac.New(sha256.New, c.key)
	for _, part := range parts {
		_, _ = mac.Write([]byte(part))
		_, _ = mac.Write([]byte{0})
	}
	return "ha_" + hex.EncodeToString(mac.Sum(nil))[:24]
}

// text removes control characters, folds whitespace to single spaces, redacts
// configured rules and bounds the result.
func (c *Client) text(value string, max int) (string, int, bool) {
	value = strings.Join(strings.Fields(redaction.SanitizeControl(value)), " ")
	return redaction.ApplyAndTruncate(c.Redact, value, max)
}

func entityDomain(entity string) string {
	if index := strings.IndexByte(entity, '.'); index > 0 {
		return entity[:index]
	}
	return ""
}

func stateSeverity(state string) evidence.Severity {
	switch state {
	case "unavailable":
		return evidence.SeverityError
	case "unknown":
		return evidence.SeverityUnknown
	default:
		return evidence.SeverityInfo
	}
}

// get sends one GET request and maps the HTTP status. The collection time is
// present for every response, including error responses. Each body holds
// personal data, so it stays out of the source cache.
func (c *Client) get(ctx context.Context, name, path string) ([]byte, time.Time, error) {
	resp, body, err := c.HTTP.Get(httpx.WithoutStore(ctx), c.DestName, path, c.Headers) //nolint:bodyclose // the client closes the body
	if err != nil {
		return nil, time.Time{}, err
	}
	collected := httpx.CollectionTime(resp, c.now())
	switch resp.StatusCode {
	case http.StatusOK:
		return body, collected, nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, collected, &statusError{
			code:      resp.StatusCode,
			collected: collected,
			message:   fmt.Sprintf("home_assistant authentication failed with HTTP %d", resp.StatusCode),
		}
	default:
		return nil, collected, &statusError{
			code:      resp.StatusCode,
			collected: collected,
			message:   fmt.Sprintf("home_assistant %s route returned HTTP %d", name, resp.StatusCode),
		}
	}
}

// stateRecord is the allowlisted content of one state object.
type stateRecord struct {
	entityID       string
	state          string
	unit           string
	hasUnit        bool
	deviceClass    string
	hasDeviceClass bool
}

func isNull(raw []byte) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func decodeStateObject(raw []byte) (stateRecord, error) {
	if len(bytes.TrimSpace(raw)) == 0 || isNull(raw) {
		return stateRecord{}, errors.New("state object is empty")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return stateRecord{}, err
	}
	rawState, ok := fields["state"]
	if !ok || isNull(rawState) {
		return stateRecord{}, errors.New("state object lacks state")
	}
	var record stateRecord
	if err := json.Unmarshal(rawState, &record.state); err != nil {
		return stateRecord{}, errors.New("state is not a string")
	}
	rawEntity, ok := fields["entity_id"]
	if !ok {
		return stateRecord{}, errors.New("state object lacks entity_id")
	}
	if err := json.Unmarshal(rawEntity, &record.entityID); err != nil {
		return stateRecord{}, errors.New("entity_id is not a string")
	}
	if rawAttrs, ok := fields["attributes"]; ok && !isNull(rawAttrs) {
		var attrs map[string]json.RawMessage
		if err := json.Unmarshal(rawAttrs, &attrs); err != nil {
			return stateRecord{}, errors.New("attributes is not an object")
		}
		if rawUnit, ok := attrs["unit_of_measurement"]; ok {
			if err := json.Unmarshal(rawUnit, &record.unit); err == nil {
				record.hasUnit = true
			}
		}
		if rawClass, ok := attrs["device_class"]; ok {
			if err := json.Unmarshal(rawClass, &record.deviceClass); err == nil {
				record.hasDeviceClass = true
			}
		}
	}
	return record, nil
}

func (c *Client) stateItem(serviceID, entity string, record stateRecord, observed, retrieved time.Time) (evidence.Item, bool) {
	entityText, redactions, truncated := c.text(entity, maxEntityRunes)
	stateText, stateRedactions, stateTruncated := c.text(record.state, maxStateRunes)
	redactions += stateRedactions
	truncated = truncated || stateTruncated
	attrs := map[string]any{
		"entity":            entityText,
		"domain":            entityDomain(entityText),
		"state":             stateText,
		"source_time_known": false,
	}
	if record.hasUnit {
		unit, unitRedactions, unitTruncated := c.text(record.unit, maxAttributeRunes)
		redactions += unitRedactions
		truncated = truncated || unitTruncated
		attrs["unit_of_measurement"] = unit
	}
	if record.hasDeviceClass {
		class, classRedactions, classTruncated := c.text(record.deviceClass, maxAttributeRunes)
		redactions += classRedactions
		truncated = truncated || classTruncated
		attrs["device_class"] = class
	}
	return evidence.Item{
		ID:                evidence.NewOpaqueID("ev"),
		ServiceID:         serviceID,
		Source:            Kind,
		SourceID:          c.keyedID("state", entity),
		Kind:              evidence.KindResourceState,
		ObservedAt:        observed.UTC(),
		RetrievedAt:       retrieved.UTC(),
		Summary:           "home assistant entity state",
		Severity:          stateSeverity(record.state),
		Attributes:        attrs,
		Truncated:         truncated,
		RedactionsApplied: redactions,
		Freshness:         evidence.ComputeFreshness(observed, retrieved),
		Untrusted:         true,
	}, truncated
}

func (c *Client) missingItem(serviceID, entity string, observed, retrieved time.Time) evidence.Item {
	entityText, redactions, truncated := c.text(entity, maxEntityRunes)
	return evidence.Item{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   serviceID,
		Source:      Kind,
		SourceID:    c.keyedID("state", entity),
		Kind:        evidence.KindResourceState,
		ObservedAt:  observed.UTC(),
		RetrievedAt: retrieved.UTC(),
		Summary:     "home assistant entity state is missing",
		Severity:    evidence.SeverityUnknown,
		Attributes: map[string]any{
			"entity":            entityText,
			"domain":            entityDomain(entityText),
			"found":             false,
			"source_time_known": false,
		},
		Truncated:         truncated,
		RedactionsApplied: redactions,
		Freshness:         evidence.FreshnessMissing,
		Untrusted:         true,
	}
}

// readAuth tracks the HTTP 401 answers of one read and the result of the token
// probe.
type readAuth struct {
	unauthorized int
	probed       bool
	tokenValid   bool
}

// authOutcome says what one HTTP 401 answer means for the read.
type authOutcome int

const (
	// authDenied means that the token is valid and the entity is denied.
	authDenied authOutcome = iota
	// authRevoked means that Home Assistant refuses the token itself.
	authRevoked
	// authBoundReached means that the read reached the 401 bound.
	authBoundReached
)

// classifyAuth answers what one HTTP 401 answer means. It sends one GET /api/
// request when the state of the token is unknown. GET /api/ needs a valid token
// and no entity permission, so it separates a denied entity from a revoked
// token. The probe answers HTTP 401 for a revoked token, and that answer counts
// toward the bound.
func (c *Client) classifyAuth(ctx context.Context, auth *readAuth) (authOutcome, error) {
	auth.unauthorized++
	if auth.unauthorized > maxUnauthorizedPerRead {
		return authBoundReached, &statusError{
			code:    http.StatusUnauthorized,
			message: fmt.Sprintf("home_assistant read reached the limit of %d unauthenticated answers", maxUnauthorizedPerRead),
		}
	}
	if !auth.probed {
		auth.probed = true
		_, _, err := c.get(ctx, "api status", apiStatusPath)
		if err == nil {
			auth.tokenValid = true
			return authDenied, nil
		}
		auth.unauthorized++
		return authRevoked, err
	}
	if !auth.tokenValid {
		return authRevoked, &statusError{
			code:    http.StatusUnauthorized,
			message: "home_assistant authentication failed with HTTP 401",
		}
	}
	return authDenied, nil
}

// routeAuthFailure handles one HTTP 401 answer of a history or logbook request.
// A valid token keeps the other results, and a revoked token fails the read.
func (c *Client) routeAuthFailure(ctx context.Context, auth *readAuth, routeErr error) (bool, error) {
	var status *statusError
	if !errors.As(routeErr, &status) || status.code != http.StatusUnauthorized {
		return false, nil
	}
	outcome, authErr := c.classifyAuth(ctx, auth)
	if outcome == authDenied {
		return false, nil
	}
	return true, authErr
}

// deniedItem gives the explicit outcome of an entity that the token cannot
// read. The read proved the token valid, so the entity is refused and not
// absent.
func (c *Client) deniedEntityItem(serviceID, entity string, observed time.Time, at time.Time) evidence.Item {
	entityText, redactions, truncated := c.text(entity, maxEntityRunes)
	return evidence.Item{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   serviceID,
		Source:      Kind,
		SourceID:    c.keyedID("state", entity),
		Kind:        evidence.KindResourceState,
		ObservedAt:  observed.UTC(),
		RetrievedAt: at.UTC(),
		Summary:     "home assistant entity state is denied to the configured token",
		Severity:    evidence.SeverityUnknown,
		Attributes: map[string]any{
			"entity":            entityText,
			"domain":            entityDomain(entityText),
			"found":             false,
			"denied":            true,
			"source_time_known": false,
		},
		Truncated:         truncated,
		RedactionsApplied: redactions,
		Freshness:         evidence.FreshnessMissing,
		Untrusted:         true,
	}
}

// Snapshot reads the current state of each allowlisted entity. It sends one
// GET /api/states/{entity_id} request for each entity and never reads the
// unfiltered entity list route.
func (c *Client) Snapshot(ctx context.Context, serviceID string, binding Binding, limit int) (Result, error) {
	if len(binding.Entities) == 0 {
		return Result{}, &reasonError{reason: "invalid_binding", message: "home_assistant binding has no entities"}
	}
	var result Result
	missing := 0
	denied := 0
	auth := &readAuth{}
	var firstErr error
	for _, entity := range binding.Entities {
		body, collected, err := c.get(ctx, "entity state", statePathPrefix+url.PathEscape(entity))
		if err != nil {
			var status *statusError
			if errors.As(err, &status) && status.code == http.StatusUnauthorized {
				outcome, authErr := c.classifyAuth(ctx, auth)
				if outcome == authRevoked {
					return Result{}, authErr
				}
				if outcome == authBoundReached {
					if firstErr == nil {
						firstErr = authErr
					}
					break
				}
				result.Items = append(result.Items, c.deniedEntityItem(serviceID, entity, status.collected, c.now()))
				denied++
				// The bound is spent: no further request can answer HTTP 401.
				if auth.unauthorized >= maxUnauthorizedPerRead {
					break
				}
				continue
			}
			if errors.As(err, &status) {
				if status.code == http.StatusNotFound {
					retrieved := c.now()
					result.Items = append(result.Items, c.missingItem(serviceID, entity, status.collected, retrieved))
					missing++
					continue
				}
			}
			if firstErr == nil {
				firstErr = err
			}
			if errors.Is(err, httpx.ErrRateLimitExceeded) {
				break
			}
			continue
		}
		record, decodeErr := decodeStateObject(body)
		if decodeErr != nil || record.entityID != entity {
			result.Discarded++
			continue
		}
		retrieved := c.now()
		item, _ := c.stateItem(serviceID, entity, record, collected, retrieved)
		result.Items = append(result.Items, item)
	}
	if len(result.Items) == 0 {
		if firstErr != nil {
			return Result{}, firstErr
		}
		if missing > 0 {
			return Result{}, &reasonError{reason: "unmatched_binding", message: "home_assistant entity state route returned HTTP 404 for every configured entity"}
		}
		if result.Discarded > 0 {
			return Result{}, &reasonError{reason: "upstream_error", message: "home_assistant state record is not valid"}
		}
		return Result{}, &reasonError{reason: "upstream_error", message: "home_assistant state read returned no record"}
	}
	if missing == len(binding.Entities) && firstErr == nil {
		return Result{}, &reasonError{reason: "unmatched_binding", message: "home_assistant entity state route returned HTTP 404 for every configured entity"}
	}
	if missing > 0 || denied > 0 || firstErr != nil || result.Discarded > 0 {
		result.Partial = true
	}
	setOrder(result.Items)
	max := c.limit(limit)
	if len(result.Items) > max {
		result.Items = result.Items[:max]
		result.Truncated = true
	}
	return result, nil
}

// setOrder keeps the binding order of two items with the same time.
func setOrder(items []evidence.Item) {
	for index := range items {
		items[index].Order = index
	}
}

func explicitOffset(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05-07:00")
}

// historyPath gives one bounded history request for a group of entities. Home
// Assistant accepts a comma separated list in filter_entity_id, and the group is
// bounded by maxEntitiesPerHistoryRequest.
func (c *Client) historyPath(entities []string, start, end time.Time) string {
	query := url.Values{}
	query.Set("filter_entity_id", strings.Join(entities, ","))
	query.Set("end_time", explicitOffset(end.Add(time.Second-time.Nanosecond)))
	// Without this flag, the first row is the state at the window start with
	// the window start as its time. That row is not a change.
	query.Set("skip_initial_state", "")
	query.Set("minimal_response", "")
	query.Set("no_attributes", "")
	query.Set("significant_changes_only", "0")
	return historyPathPrefix + url.QueryEscape(explicitOffset(start)) + "?" + query.Encode()
}

func (c *Client) logbookPath(entity string, start, end time.Time) string {
	query := url.Values{}
	query.Set("entity", entity)
	query.Set("end_time", explicitOffset(end.Add(time.Second-time.Nanosecond)))
	return logbookPathPrefix + url.QueryEscape(explicitOffset(start)) + "?" + query.Encode()
}

type parsedTimestamp struct {
	at time.Time
	ok bool
}

func parseTimestamp(raw string) parsedTimestamp {
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return parsedTimestamp{}
	}
	if parsed.Year() < 1 || parsed.Year() > 9999 {
		return parsedTimestamp{}
	}
	return parsedTimestamp{at: parsed.UTC(), ok: true}
}

// historyEntityChunks splits the binding into bounded groups. One history
// request carries one group.
func historyEntityChunks(entities []string) [][]string {
	var chunks [][]string
	for len(entities) > 0 {
		size := maxEntitiesPerHistoryRequest
		if size > len(entities) {
			size = len(entities)
		}
		chunks = append(chunks, entities[:size])
		entities = entities[size:]
	}
	return chunks
}

// decodeHistory reads one Home Assistant history body for a group of entities.
// The outer array has one inner array for each entity that has rows: Home
// Assistant removes an entity without rows, an entity that the user cannot
// read, and an entity of another kind. The adapter therefore matches each inner
// array by the entity id of its first row and never by its position. Rows are
// either full state objects or reduced objects with state and last_changed. A
// row that repeats the last change is an attribute update and not a change.
func decodeHistory(body []byte, entities []string, start, end time.Time) (map[string][]stateRow, bool, int) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || isNull(trimmed) {
		return nil, false, 1
	}
	var outer []json.RawMessage
	if err := json.Unmarshal(trimmed, &outer); err != nil {
		return nil, false, 1
	}
	known := make(map[string]bool, len(entities))
	for _, entity := range entities {
		known[entity] = true
	}
	rows := make(map[string][]stateRow, len(entities))
	discarded := 0
	for _, rawInner := range outer {
		if isNull(rawInner) {
			discarded++
			continue
		}
		var inner []json.RawMessage
		if err := json.Unmarshal(rawInner, &inner); err != nil {
			discarded++
			continue
		}
		if len(inner) == 0 {
			discarded++
			continue
		}
		entity, ok := historyListEntity(inner[0])
		if !ok || !known[entity] {
			// The list belongs to no configured entity, so no item can use it.
			discarded++
			continue
		}
		for _, rawRow := range inner {
			row, ok := decodeHistoryRow(rawRow, entity)
			if !ok {
				discarded++
				continue
			}
			if !row.at.After(start) || row.at.After(end) {
				continue
			}
			entityRows := rows[entity]
			if len(entityRows) > 0 && row.at.Equal(entityRows[len(entityRows)-1].at) && row.state == entityRows[len(entityRows)-1].state {
				continue
			}
			rows[entity] = append(entityRows, row)
		}
	}
	return rows, len(outer) == 0, discarded
}

// historyListEntity reads the entity id of the first row of one inner array.
// Home Assistant sends a full state object for that row, and reduced rows with
// state and last_changed only.
func historyListEntity(raw []byte) (string, bool) {
	if len(bytes.TrimSpace(raw)) == 0 || isNull(raw) {
		return "", false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return "", false
	}
	rawEntity, ok := fields["entity_id"]
	if !ok || isNull(rawEntity) {
		return "", false
	}
	var entity string
	if err := json.Unmarshal(rawEntity, &entity); err != nil || entity == "" {
		return "", false
	}
	return entity, true
}

type stateRow struct {
	at    time.Time
	state string
}

func decodeHistoryRow(raw []byte, entity string) (stateRow, bool) {
	if len(bytes.TrimSpace(raw)) == 0 || isNull(raw) {
		return stateRow{}, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return stateRow{}, false
	}
	rawState, ok := fields["state"]
	if !ok || isNull(rawState) {
		return stateRow{}, false
	}
	var state string
	if err := json.Unmarshal(rawState, &state); err != nil {
		return stateRow{}, false
	}
	if rawEntity, ok := fields["entity_id"]; ok {
		var found string
		if err := json.Unmarshal(rawEntity, &found); err != nil || found != entity {
			return stateRow{}, false
		}
	}
	rawTime, ok := fields["last_changed"]
	if !ok {
		rawTime, ok = fields["last_updated"]
	}
	if !ok {
		return stateRow{}, false
	}
	var timeText string
	if err := json.Unmarshal(rawTime, &timeText); err != nil {
		return stateRow{}, false
	}
	parsed := parseTimestamp(timeText)
	if !parsed.ok {
		return stateRow{}, false
	}
	return stateRow{at: parsed.at, state: state}, true
}

type logbookRow struct {
	at time.Time
}

// decodeLogbook reads only the when field of each logbook entry. It never
// reads text, name, message, state, entity_id, domain or attributes of the
// upstream entry.
func decodeLogbook(body []byte) ([]logbookRow, bool, int) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || isNull(trimmed) {
		return nil, false, 1
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(trimmed, &entries); err != nil {
		return nil, false, 1
	}
	emptyResponse := len(entries) == 0
	var rows []logbookRow
	discarded := 0
	for _, raw := range entries {
		if len(bytes.TrimSpace(raw)) == 0 || isNull(raw) {
			discarded++
			continue
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			discarded++
			continue
		}
		rawWhen, ok := fields["when"]
		if !ok {
			discarded++
			continue
		}
		var when string
		if err := json.Unmarshal(rawWhen, &when); err != nil {
			discarded++
			continue
		}
		parsed := parseTimestamp(when)
		if !parsed.ok {
			discarded++
			continue
		}
		rows = append(rows, logbookRow{at: parsed.at})
	}
	return rows, emptyResponse, discarded
}

func (c *Client) eventItem(serviceID, entity, kind string, row stateRow, retrieved time.Time) evidence.Item {
	entityText, redactions, truncated := c.text(entity, maxEntityRunes)
	stateText, stateRedactions, stateTruncated := c.text(row.state, maxStateRunes)
	redactions += stateRedactions
	truncated = truncated || stateTruncated
	return evidence.Item{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   serviceID,
		Source:      Kind,
		SourceID:    c.keyedID(kind, entity, row.at.Format(time.RFC3339Nano), stateText),
		Kind:        evidence.KindEvent,
		ObservedAt:  row.at,
		RetrievedAt: retrieved.UTC(),
		Summary:     "home assistant entity state changed",
		Severity:    stateSeverity(row.state),
		Attributes: map[string]any{
			"entity":            entityText,
			"domain":            entityDomain(entityText),
			"state":             stateText,
			"source_time_known": true,
		},
		Truncated:         truncated,
		RedactionsApplied: redactions,
		Freshness:         evidence.ComputeFreshness(row.at, retrieved),
		Untrusted:         true,
	}
}

func (c *Client) logbookItem(serviceID, entity string, row logbookRow, index int, retrieved time.Time) evidence.Item {
	entityText, redactions, truncated := c.text(entity, maxEntityRunes)
	domainText, domainRedactions, domainTruncated := c.text(entityDomain(entity), maxAttributeRunes)
	redactions += domainRedactions
	truncated = truncated || domainTruncated
	return evidence.Item{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   serviceID,
		Source:      Kind,
		SourceID:    c.keyedID("logbook", entity, row.at.Format(time.RFC3339Nano), fmt.Sprintf("%d", index)),
		Kind:        evidence.KindEvent,
		ObservedAt:  row.at,
		RetrievedAt: retrieved.UTC(),
		Summary:     "home assistant logbook entry",
		Severity:    evidence.SeverityInfo,
		Attributes: map[string]any{
			"entity":            entityText,
			"domain":            domainText,
			"source_time_known": true,
		},
		Truncated:         truncated,
		RedactionsApplied: redactions,
		Freshness:         evidence.ComputeFreshness(row.at, retrieved),
		Untrusted:         true,
	}
}

// Window reads bounded history and, when enabled, bounded logbook entries for
// the allowlisted entities.
func (c *Client) Window(ctx context.Context, serviceID string, binding Binding, start, end time.Time, limit int) (Result, error) {
	if len(binding.Entities) == 0 {
		return Result{}, &reasonError{reason: "invalid_binding", message: "home_assistant binding has no entities"}
	}
	if !binding.History && !binding.Logbook {
		return Result{}, &reasonError{reason: "unsupported_history", message: "home_assistant history and logbook are not enabled"}
	}
	start, end = start.UTC(), end.UTC()
	if !start.Before(end) {
		return Result{}, &reasonError{reason: "invalid_window", message: "home_assistant window start must be before end"}
	}
	maxWindow := binding.MaxWindow
	if maxWindow <= 0 {
		maxWindow = defaultMaxWindow
	}
	retention := binding.HistoryRetention
	if retention <= 0 {
		retention = defaultHistoryRetention
	}
	logbookLimit := binding.LogbookLimit
	if logbookLimit <= 0 {
		logbookLimit = defaultLogbookLimit
	}
	var result Result
	if end.Sub(start) > maxWindow {
		start = end.Add(-maxWindow)
		result.WindowClamped = true
		result.Truncated = true
	}
	if start.Before(c.now().Add(-retention)) {
		result.RetentionLimited = true
	}
	var firstErr error
	auth := &readAuth{}
	if binding.History {
		for _, chunk := range historyEntityChunks(binding.Entities) {
			body, _, err := c.get(ctx, "history", c.historyPath(chunk, start, end))
			if err != nil {
				if fatal, authErr := c.routeAuthFailure(ctx, auth, err); fatal {
					return Result{}, authErr
				}
				result.Partial = true
				if firstErr == nil {
					firstErr = err
				}
				if errors.Is(err, httpx.ErrRateLimitExceeded) {
					break
				}
				continue
			}
			rowsByEntity, empty, discarded := decodeHistory(body, chunk, start, end)
			result.Discarded += discarded
			if empty {
				result.UnknownCoverage = true
			}
			for _, entity := range chunk {
				rows, found := rowsByEntity[entity]
				if !found {
					// An entity without an inner array is not proof that
					// nothing changed.
					result.UnknownCoverage = true
					continue
				}
				for _, row := range rows {
					result.Items = append(result.Items, c.eventItem(serviceID, entity, "history", row, c.now()))
				}
			}
		}
	}
	if binding.Logbook {
		for _, entity := range binding.Entities {
			body, _, err := c.get(ctx, "logbook", c.logbookPath(entity, start, end))
			if err != nil {
				if fatal, authErr := c.routeAuthFailure(ctx, auth, err); fatal {
					return Result{}, authErr
				}
				result.Partial = true
				if firstErr == nil {
					firstErr = err
				}
				if errors.Is(err, httpx.ErrRateLimitExceeded) {
					break
				}
				continue
			}
			rows, empty, discarded := decodeLogbook(body)
			result.Discarded += discarded
			if empty {
				result.UnknownCoverage = true
			}
			var logItems []evidence.Item
			for index, row := range rows {
				if row.at.Before(start) || row.at.After(end) {
					continue
				}
				logItems = append(logItems, c.logbookItem(serviceID, entity, row, index, c.now()))
			}
			if len(logItems) > logbookLimit {
				kept, _ := evidence.KeepNewest(logItems, logbookLimit)
				logItems = kept
				result.Truncated = true
			}
			result.Items = append(result.Items, logItems...)
		}
	}
	if len(result.Items) == 0 && firstErr != nil {
		return Result{}, firstErr
	}
	setOrder(result.Items)
	max := c.limit(limit)
	if len(result.Items) > max {
		kept, _ := evidence.KeepNewest(result.Items, max)
		result.Items = kept
		result.Truncated = true
	}
	if firstErr != nil {
		result.Partial = true
	}
	return result, nil
}
