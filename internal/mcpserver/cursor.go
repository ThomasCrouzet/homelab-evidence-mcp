package mcpserver

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// Cursor constants bound the pagination resource use.
const (
	// cursorVersion is the cursor payload format version.
	cursorVersion = 1
	// cursorTTL is the lifetime of a cursor and its page store entry.
	cursorTTL = 5 * time.Minute
	// cursorMaxEntries bounds the page store size.
	cursorMaxEntries = 64
	// cursorMaxBytes bounds the total serialized size of the page store, like
	// the default byte budget of the evidence cache. A put that would exceed
	// it evicts the oldest entries, and a larger entry is not stored.
	cursorMaxBytes = 8 << 20
	// cursorMaxLength bounds the encoded cursor before it is decoded. The
	// longest legitimate cursor binds a 64-character service id, two RFC3339
	// window strings, three hashes, and a store identifier, and stays below
	// 700 characters. The bound refuses an oversized argument before any
	// allocation.
	cursorMaxLength = 1024
)

// Cursor error reasons. They join the tool error reason vocabulary.
const (
	reasonInvalidCursor   = "invalid_cursor"
	reasonCursorExpired   = "cursor_expired"
	reasonCursorPageLimit = "cursor_page_limit"
)

// errInvalidCursor marks a malformed, forged, or mismatched cursor.
var errInvalidCursor = errors.New("invalid cursor")

// errCursorExpired marks an expired cursor or page store entry.
var errCursorExpired = errors.New("cursor expired")

// errCursorPageLimit marks a page request beyond the page bound.
var errCursorPageLimit = errors.New("cursor page limit exceeded")

// cursorPayload is the signed content of an opaque cursor. Every field that
// fixes the original query is bound by the HMAC, so a cursor cannot change a
// tool, scope, window, filter, or limit.
type cursorPayload struct {
	V           int    `json:"v"`
	Tool        string `json:"tool"`
	Scope       string `json:"scope"`
	WindowStart string `json:"ws,omitempty"`
	WindowEnd   string `json:"we,omitempty"`
	FiltersHash string `json:"fh,omitempty"`
	LimitsHash  string `json:"lh,omitempty"`
	ConfigRev   string `json:"cr"`
	StoreID     string `json:"sid"`
	Offset      int    `json:"off"`
	Page        int    `json:"pg"`
	Exp         int64  `json:"exp"`
}

// pageEntry holds the omitted items of one truncated tool call, in the
// deterministic evidence order, with the source outcomes and the tool
// metadata that every page preserves.
type pageEntry struct {
	binding cursorPayload // binding fields; Offset, Page, Exp stay zero
	items   []evidence.Item
	sources []evidence.SourceOutcome
	meta    any // tool-specific page metadata
	// size is the serialized size of the entry, set by put.
	size      int64
	expiresAt time.Time
}

// cursorStore is a process-local store of page entries with an HMAC key.
type cursorStore struct {
	mu       sync.Mutex
	key      []byte
	entries  map[string]*pageEntry
	bytes    int64
	maxBytes int64
	now      func() time.Time
}

func newCursorStore(now func() time.Time) *cursorStore {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		// A missing random source is a startup failure, not a weak key.
		panic("cursor store: " + err.Error())
	}
	if now == nil {
		now = time.Now
	}
	return &cursorStore{
		key:      key,
		entries:  make(map[string]*pageEntry),
		maxBytes: cursorMaxBytes,
		now:      now,
	}
}

// put stores a page entry and returns its store identifier. It returns "" when
// the entry is larger than the whole byte bound: the entry is not stored, like
// an oversized evidence cache item, and it evicts nothing.
func (s *cursorStore) put(entry *pageEntry) string {
	entry.size = serializedEntrySize(entry)
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry.size > s.maxBytes {
		return ""
	}
	s.expireLocked(s.now())
	for len(s.entries) > 0 && (len(s.entries) >= cursorMaxEntries || s.bytes+entry.size > s.maxBytes) {
		s.evictOldestLocked()
	}
	id := evidence.NewOpaqueID("cur")
	entry.expiresAt = s.now().Add(cursorTTL)
	s.entries[id] = entry
	s.bytes += entry.size
	return id
}

// get returns a non-expired page entry.
func (s *cursorStore) get(id string) (*pageEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.expireLocked(now)
	entry, ok := s.entries[id]
	if !ok {
		return nil, false
	}
	if now.After(entry.expiresAt) {
		s.removeLocked(id)
		return nil, false
	}
	return entry, true
}

// sign creates an opaque cursor from a payload. The payload carries the
// binding fields, the store identifier, the offset, and the page number.
func (s *cursorStore) sign(payload cursorPayload) string {
	payload.V = cursorVersion
	payload.Exp = s.now().Add(cursorTTL).Unix()
	raw, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	mac := hmac.New(sha256.New, s.key)
	mac.Write(raw)
	return base64.RawURLEncoding.EncodeToString(raw) + "." +
		base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// verify checks a cursor and returns its payload. A malformed, forged,
// wrong-version, or expired cursor fails with a stable error. A cursor above
// the length bound fails before it is scanned or decoded.
func (s *cursorStore) verify(cursor string) (cursorPayload, error) {
	var payload cursorPayload
	if len(cursor) > cursorMaxLength {
		return payload, errInvalidCursor
	}
	dot := -1
	for i := 0; i < len(cursor); i++ {
		if cursor[i] == '.' {
			dot = i
			break
		}
	}
	if dot <= 0 || dot >= len(cursor)-1 {
		return payload, errInvalidCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor[:dot])
	if err != nil {
		return payload, errInvalidCursor
	}
	sig, err := base64.RawURLEncoding.DecodeString(cursor[dot+1:])
	if err != nil {
		return payload, errInvalidCursor
	}
	mac := hmac.New(sha256.New, s.key)
	mac.Write(raw)
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return payload, errInvalidCursor
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return payload, errInvalidCursor
	}
	if payload.V != cursorVersion {
		return payload, errInvalidCursor
	}
	if s.now().Unix() >= payload.Exp {
		return payload, errCursorExpired
	}
	return payload, nil
}

// expireLocked removes expired entries. The caller holds the mutex.
func (s *cursorStore) expireLocked(now time.Time) {
	for id, entry := range s.entries {
		if now.After(entry.expiresAt) {
			s.removeLocked(id)
		}
	}
}

// evictOldestLocked removes the entry with the earliest expiry. The caller
// holds the mutex.
func (s *cursorStore) evictOldestLocked() {
	var oldestID string
	var oldestTime time.Time
	for id, entry := range s.entries {
		if oldestID == "" || entry.expiresAt.Before(oldestTime) {
			oldestID, oldestTime = id, entry.expiresAt
		}
	}
	if oldestID != "" {
		s.removeLocked(oldestID)
	}
}

// removeLocked deletes one entry and keeps the byte total. The caller holds
// the mutex.
func (s *cursorStore) removeLocked(id string) {
	if entry, ok := s.entries[id]; ok {
		s.bytes -= entry.size
		delete(s.entries, id)
	}
}

// serializedEntrySize measures the JSON encoding of a page entry, like the
// evidence cache measures its items. It is a size proxy, not exact process
// memory.
func serializedEntrySize(entry *pageEntry) int64 {
	var total int64
	for _, part := range []any{entry.items, entry.sources, entry.meta} {
		raw, err := json.Marshal(part)
		if err != nil {
			continue
		}
		total += int64(len(raw))
	}
	return total
}

// hashStrings gives a stable short hash of length-prefixed strings.
func hashStrings(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = fmt.Fprintf(h, "%d:", len(p))
		h.Write([]byte(p))
	}
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil)[:16])
}

// configRevision gives a stable hash of the limits, the source names and
// kinds, and the service identifiers. A cursor binds to this revision, so a
// change to one of these values invalidates every outstanding cursor. A
// change to a service binding or a source base_url leaves the revision equal.
// A cursor page reads no upstream source, so the equal revision retargets
// nothing.
func configRevision(cfg *config.Config) string {
	limits, _ := json.Marshal(cfg.Limits)
	parts := []string{string(limits)}
	names := make([]string, 0, len(cfg.Sources))
	for name := range cfg.Sources {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		parts = append(parts, name, cfg.Sources[name].Kind)
	}
	for _, svc := range cfg.Services {
		parts = append(parts, svc.ID)
	}
	return hashStrings(parts...)
}

// cursorPageRequest holds a validated cursor and its page store entry.
type cursorPageRequest struct {
	payload cursorPayload
	entry   *pageEntry
}

// validateCursor verifies a cursor for one tool and scope. It checks the HMAC,
// the expiry, the tool and configuration binding, the scope binding, and the
// page bound. It reads no upstream source. An empty scope argument means that
// the caller supplied no scope id: the verified payload names the scope. A
// caller scope that differs from the signed scope stays refused.
func (a *App) validateCursor(cursor, tool, scope string) (*cursorPageRequest, error) {
	payload, err := a.cursors.verify(cursor)
	if err != nil {
		return nil, err
	}
	if payload.Tool != tool {
		return nil, errInvalidCursor
	}
	if payload.ConfigRev != a.configRev {
		return nil, errInvalidCursor
	}
	if scope != "" && payload.Scope != scope {
		return nil, errInvalidCursor
	}
	if payload.Offset < 0 {
		return nil, errInvalidCursor
	}
	if payload.StoreID == "" {
		return nil, errInvalidCursor
	}
	entry, ok := a.cursors.get(payload.StoreID)
	if !ok {
		return nil, errCursorExpired
	}
	// The entry binding must match the payload binding.
	if entry.binding.Tool != payload.Tool ||
		entry.binding.Scope != payload.Scope ||
		entry.binding.ConfigRev != payload.ConfigRev ||
		entry.binding.WindowStart != payload.WindowStart ||
		entry.binding.WindowEnd != payload.WindowEnd ||
		entry.binding.FiltersHash != payload.FiltersHash ||
		entry.binding.LimitsHash != payload.LimitsHash {
		return nil, errInvalidCursor
	}
	if payload.Offset > len(entry.items) {
		return nil, errInvalidCursor
	}
	// The page bound derives from the entry. Every issued cursor follows a
	// page that consumed at least one item, so no legitimate chain passes the
	// item count. A fixed page count could strand retained items under a
	// legal configuration.
	if payload.Page < 1 {
		return nil, errInvalidCursor
	}
	if payload.Page > len(entry.items) {
		return nil, errCursorPageLimit
	}
	return &cursorPageRequest{payload: payload, entry: entry}, nil
}

// cursorErrorReason maps a cursor error to its stable tool error reason.
func cursorErrorReason(err error) string {
	switch {
	case errors.Is(err, errCursorExpired):
		return reasonCursorExpired
	case errors.Is(err, errCursorPageLimit):
		return reasonCursorPageLimit
	default:
		return reasonInvalidCursor
	}
}

// storeOmittedItems stores the omitted items of a truncated call and returns
// the first continuation cursor. It returns "" when no items were omitted or
// when the store refuses the entry because it exceeds the byte bound. The
// caller then drops the cursor fields and keeps the omission counters visible,
// like the byte budget fallback.
func (a *App) storeOmittedItems(binding cursorPayload, omitted []evidence.Item, sources []evidence.SourceOutcome, meta any) string {
	if len(omitted) == 0 {
		return ""
	}
	entry := &pageEntry{
		binding: binding,
		items:   omitted,
		sources: sources,
		meta:    meta,
	}
	storeID := a.cursors.put(entry)
	if storeID == "" {
		return ""
	}
	binding.StoreID = storeID
	binding.Offset = 0
	binding.Page = 1
	return a.cursors.sign(binding)
}

// nextPageCursor signs the cursor for the page after the current one.
func (a *App) nextPageCursor(binding cursorPayload, storeID string, offset, page int) string {
	binding.StoreID = storeID
	binding.Offset = offset
	binding.Page = page
	return a.cursors.sign(binding)
}

// omittedItems gives the items of all that are not in kept, preserving the
// order of all. Both slices must hold items with unique identifiers.
func omittedItems(all, kept []evidence.Item) []evidence.Item {
	if len(all) == len(kept) {
		return nil
	}
	keptIDs := make(map[string]bool, len(kept))
	for _, item := range kept {
		keptIDs[item.ID] = true
	}
	var omitted []evidence.Item
	for _, item := range all {
		if !keptIDs[item.ID] {
			omitted = append(omitted, item)
		}
	}
	return omitted
}

// serviceStatusPageMeta holds the service_status fields that every cursor
// page preserves.
type serviceStatusPageMeta struct {
	ServiceID      string
	DisplayName    string
	Complete       bool
	SourceComplete bool
	Reason         string
	Note           string
	// ByteBudgetTruncated keeps the byte budget flag of the original call.
	ByteBudgetTruncated bool
	// Status is the audit status of the original call.
	Status string
}

// searchLogsPageMeta holds the search_logs fields that every cursor page
// preserves.
type searchLogsPageMeta struct {
	ServiceID      string
	EffectiveStart string
	EffectiveEnd   string
	Complete       bool
	SourceComplete bool
	Note           string
	// ByteBudgetTruncated keeps the byte budget flag of the original call.
	ByteBudgetTruncated bool
	// Limit is the effective line limit of the original call. A page holds at
	// most this many lines, because the cursor binds the limit.
	Limit int
}

// failedCronsPageMeta holds the failed_crons fields that every cursor page
// preserves.
type failedCronsPageMeta struct {
	EffectiveStart string
	EffectiveEnd   string
	Complete       bool
	SourceComplete bool
	Reason         string
	Note           string
	// ByteBudgetTruncated keeps the byte budget flag of the original call.
	ByteBudgetTruncated bool
	// Status is the audit status of the original call.
	Status string
}

// incidentContextPageMeta holds the incident_context fields that every cursor
// page preserves.
type incidentContextPageMeta struct {
	ServiceID      string
	RequestedStart time.Time
	RequestedEnd   time.Time
	EffectiveStart time.Time
	EffectiveEnd   time.Time
	Complete       bool
	SourceComplete bool
	Reason         string
	Compact        bool
	MaxItems       int
	// SelectionTruncated and ByteBudgetTruncated keep the coverage flags of
	// the original call.
	SelectionTruncated  bool
	ByteBudgetTruncated bool
	// OmittedSources keeps the omitted source kinds of the original call, so
	// every page states the same value. A page must not rebuild the field
	// from its own items: a source kind whose items an earlier page delivered
	// would then look omitted.
	OmittedSources []string
	// OmittedItems keeps the omission total of the original call. The loss
	// warnings derive from it, so every page states the loss of the original
	// call: a page that delivered every remaining item must not state that
	// source outcomes are missing, and a middle page must not restate the
	// selection loss as a smaller number. The omitted_items field of a page
	// keeps the page rule, the items that remain omitted after that page.
	// The total equals the stored item count of the entry.
	OmittedItems int
	// Status is the audit status of the original call.
	Status string
}

// measureCursorBinding gives a cursor payload with a placeholder store
// identifier for byte budget measurement. The placeholder identifier is longer
// than a real one, so the measured response is conservative: the real cursor
// never makes the response larger than the measurement.
func measureCursorBinding(binding cursorPayload) cursorPayload {
	binding.StoreID = "cur_0_00000000000000000000000000000000"
	binding.Offset = 0
	binding.Page = 1
	return binding
}

// boolPtr returns a pointer to a bool value for the optional has_more field.
func boolPtr(v bool) *bool { return &v }

// serviceScope gives the scope argument of a page call. An empty service id
// means that the caller supplied no scope id, and the verified payload names
// the scope.
func serviceScope(serviceID string) string {
	if serviceID == "" {
		return ""
	}
	return "service:" + serviceID
}

// pageServiceID gives the service id of a page call for audit events and error
// messages. When the caller omitted the scope id, the verified payload names
// it.
func pageServiceID(callerID string, payload cursorPayload) string {
	if callerID != "" {
		return callerID
	}
	return strings.TrimPrefix(payload.Scope, "service:")
}
