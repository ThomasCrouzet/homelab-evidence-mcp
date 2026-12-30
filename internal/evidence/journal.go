package evidence

import (
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// MaxJournalEntries is the hard entry cap of one journal. The
	// configuration validates its journal_max_entries bound against it.
	MaxJournalEntries = 1000
	// DefaultJournalMaxBytes is the default serialized-entry budget of a
	// journal that the configuration enables without a byte value.
	DefaultJournalMaxBytes int64 = 1 << 20
)

// JournalEntry records one observed state period of one snapshot object. The
// times are observation times: the journal records no state for a period that
// the process did not observe.
type JournalEntry struct {
	ServiceID string     `json:"service_id,omitempty"`
	Source    SourceKind `json:"source"`
	SourceID  string     `json:"source_id"`
	Kind      Kind       `json:"kind"`
	Severity  Severity   `json:"severity"`
	// State holds the stable state attributes of the observation. Volatile
	// values, such as a running duration or a metric percentage, stay out.
	State           map[string]string `json:"state,omitempty"`
	Summary         string            `json:"summary"`
	FirstObservedAt time.Time         `json:"first_observed_at"`
	LastObservedAt  time.Time         `json:"last_observed_at"`
	// Untrusted marks an entry derived from upstream-controlled data.
	Untrusted bool `json:"untrusted"`
	// Truncated marks that the journal pass cut the summary at its size
	// bound. It covers only that cut, not an adapter cut of another item
	// field, so its scope is narrower than Item.Truncated.
	Truncated bool `json:"truncated,omitempty"`
	// RedactionsApplied counts the redactions applied to the evidence this
	// entry derives from, plus the redactions of the journal pass on the
	// summary. It reports the same marker as Item.RedactionsApplied.
	RedactionsApplied int `json:"redactions_applied,omitempty"`
}

// Observation is one fresh observation of a snapshot object state. The caller
// derives it from a collected evidence item and keys it on the binding that
// the observation covers.
type Observation struct {
	// ObjectKey identifies the object that the observation covers. The
	// caller derives it from the binding, not from the display identity of
	// the item, so a present item and an observed absence of one binding
	// share one key while their SourceID values can differ. An observation
	// without an object key records nothing.
	ObjectKey         string
	ServiceID         string
	Source            SourceKind
	SourceID          string
	Kind              Kind
	Severity          Severity
	State             map[string]string
	Summary           string
	Untrusted         bool
	Truncated         bool
	RedactionsApplied int
	ObservedAt        time.Time
}

// JournalStats gives non-sensitive journal counters. Bytes measures the JSON
// encoding of the retained entries, not exact process memory.
type JournalStats struct {
	StartedAt  time.Time `json:"started_at"`
	Entries    int       `json:"entries"`
	Bytes      int64     `json:"bytes"`
	MaxEntries int       `json:"max_entries"`
	MaxBytes   int64     `json:"max_bytes"`
	Evictions  uint64    `json:"evictions"`
}

// journalEntry is a stored entry with its accounting fields.
type journalEntry struct {
	entry     JournalEntry
	objectKey string
	stateKey  string
	size      int64
	open      bool
}

// Journal records observed state transitions of snapshot sources in process
// memory. It starts empty at its construction time, keeps no history before
// that time, and disappears when the process exits. A nil *Journal is a
// disabled journal: every method is a safe no-op.
type Journal struct {
	mu               sync.Mutex
	startedAt        time.Time
	maxEntries       int
	maxBytes         int64
	bytes            int64
	entries          []*journalEntry // insertion order, oldest first
	evictions        uint64
	evictedByService map[string]uint64
}

// NewJournal makes a journal. An entry limit below 1 disables the journal and
// returns nil. The byte budget defaults to DefaultJournalMaxBytes and both
// bounds clamp to their hard caps. The now clock sets the journal start time,
// which is the coverage start of every entry.
func NewJournal(maxEntries int, maxBytes int64, now func() time.Time) *Journal {
	if maxEntries <= 0 {
		return nil
	}
	if maxEntries > MaxJournalEntries {
		maxEntries = MaxJournalEntries
	}
	if maxBytes <= 0 {
		maxBytes = DefaultJournalMaxBytes
	}
	if maxBytes > MaxCacheBytes {
		maxBytes = MaxCacheBytes
	}
	if now == nil {
		now = time.Now
	}
	return &Journal{
		startedAt:        now().UTC(),
		maxEntries:       maxEntries,
		maxBytes:         maxBytes,
		evictedByService: map[string]uint64{},
	}
}

// StartedAt gives the journal start time. It is the coverage start of the
// journal: no entry claims a state before it.
func (j *Journal) StartedAt() time.Time {
	if j == nil {
		return time.Time{}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.startedAt
}

// Stats gives counters for the retained journal state.
func (j *Journal) Stats() JournalStats {
	if j == nil {
		return JournalStats{}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return JournalStats{
		StartedAt:  j.startedAt,
		Entries:    len(j.entries),
		Bytes:      j.bytes,
		MaxEntries: j.maxEntries,
		MaxBytes:   j.maxBytes,
		Evictions:  j.evictions,
	}
}

// EvictedEntries gives the number of entries of one service that the bounds
// evicted since the journal start. The journal no longer holds them, so no
// response can deliver them. An empty serviceID gives the total of every
// service, like Stats.Evictions.
func (j *Journal) EvictedEntries(serviceID string) uint64 {
	if j == nil {
		return 0
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if serviceID == "" {
		return j.evictions
	}
	return j.evictedByService[serviceID]
}

// objectIdentity gives the stable key of one observed object. The caller
// derives the key from the binding that the observation covers, so the
// display identity of the item (SourceID) stays a reported field only.
func objectIdentity(obs Observation) string {
	return obs.ObjectKey
}

// stateIdentity gives the stable key of one observed state. The attribute
// keys sort, so two maps with the same content give the same key.
func stateIdentity(obs Observation) string {
	var b strings.Builder
	b.WriteString(string(obs.Severity))
	keys := make([]string, 0, len(obs.State))
	for key := range obs.State {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		b.WriteString("\x00")
		b.WriteString(key)
		b.WriteString("=")
		b.WriteString(obs.State[key])
	}
	return b.String()
}

// Observe records one fresh observation. A repeated state extends the open
// entry of the object. A changed state closes the open entry at its last real
// observation and opens a new entry. The bounds evict the oldest entries
// first. An observation without an object key, without an observation time,
// or with an observation time before the journal start records nothing: the
// journal claims no coverage before its start.
func (j *Journal) Observe(obs Observation) {
	if j == nil || obs.ObjectKey == "" || obs.ObservedAt.IsZero() {
		return
	}
	obs.ObservedAt = obs.ObservedAt.UTC()
	objectKey := objectIdentity(obs)
	stateKey := stateIdentity(obs)
	state := make(map[string]string, len(obs.State))
	for key, value := range obs.State {
		state[key] = value
	}

	j.mu.Lock()
	defer j.mu.Unlock()

	if obs.ObservedAt.Before(j.startedAt) {
		// The journal claims no coverage before its start, so an
		// observation that reports an earlier time records nothing.
		return
	}

	var open *journalEntry
	for _, entry := range j.entries {
		if entry.open && entry.objectKey == objectKey {
			open = entry
			break
		}
	}
	if open != nil && open.stateKey == stateKey {
		// A repeated state extends the open entry, never backwards.
		if obs.ObservedAt.After(open.entry.LastObservedAt) {
			open.entry.LastObservedAt = obs.ObservedAt
			j.bytes -= open.size
			open.size = serializedJournalEntrySize(open.entry)
			j.bytes += open.size
		}
		j.enforceBoundsLocked()
		return
	}
	// A changed state, or an object without an open entry: close the old
	// entry at its last real observation and open a new one.
	if open != nil {
		open.open = false
	}
	entry := &journalEntry{
		entry: JournalEntry{
			ServiceID:         obs.ServiceID,
			Source:            obs.Source,
			SourceID:          obs.SourceID,
			Kind:              obs.Kind,
			Severity:          obs.Severity,
			State:             state,
			Summary:           obs.Summary,
			FirstObservedAt:   obs.ObservedAt,
			LastObservedAt:    obs.ObservedAt,
			Untrusted:         obs.Untrusted,
			Truncated:         obs.Truncated,
			RedactionsApplied: obs.RedactionsApplied,
		},
		objectKey: objectKey,
		stateKey:  stateKey,
		open:      true,
	}
	entry.size = serializedJournalEntrySize(entry.entry)
	j.entries = append(j.entries, entry)
	j.bytes += entry.size
	j.enforceBoundsLocked()
}

// enforceBoundsLocked evicts the oldest entries until both bounds hold. The
// oldest entry is the one with the earliest first observation, so the
// eviction order matches the order that Entries presents, even when
// concurrent collectors insert observations out of time order. Each eviction
// counts toward its service, so a response can report the entries that the
// bounds removed from that service.
func (j *Journal) enforceBoundsLocked() {
	if j.evictedByService == nil {
		j.evictedByService = map[string]uint64{}
	}
	for len(j.entries) > 0 && (len(j.entries) > j.maxEntries || j.bytes > j.maxBytes) {
		oldest := 0
		for index := 1; index < len(j.entries); index++ {
			if j.entries[index].entry.FirstObservedAt.Before(j.entries[oldest].entry.FirstObservedAt) {
				oldest = index
			}
		}
		evicted := j.entries[oldest]
		j.entries = append(j.entries[:oldest], j.entries[oldest+1:]...)
		j.bytes -= evicted.size
		j.evictions++
		j.evictedByService[evicted.entry.ServiceID]++
	}
}

// JournalView gives one consistent read of the journal state of a service.
// The start time, the retained entries, and the eviction count come from one
// locked snapshot, so a concurrent observation cannot tear them apart.
type JournalView struct {
	StartedAt      time.Time
	Entries        []JournalEntry
	EvictedEntries uint64
}

// View gives one consistent snapshot of the journal state of one service. An
// empty serviceID gives every entry and the total eviction count, like
// Entries and EvictedEntries. The caller receives deep copies.
func (j *Journal) View(serviceID string) JournalView {
	if j == nil {
		return JournalView{}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	view := JournalView{
		StartedAt:      j.startedAt,
		EvictedEntries: j.evictedByService[serviceID],
	}
	if serviceID == "" {
		view.EvictedEntries = j.evictions
	}
	view.Entries = make([]JournalEntry, 0, len(j.entries))
	for _, entry := range j.entries {
		if serviceID != "" && entry.entry.ServiceID != serviceID {
			continue
		}
		copied := entry.entry
		if entry.entry.State != nil {
			state := make(map[string]string, len(entry.entry.State))
			for key, value := range entry.entry.State {
				state[key] = value
			}
			copied.State = state
		}
		view.Entries = append(view.Entries, copied)
	}
	sort.SliceStable(view.Entries, func(a, b int) bool {
		return view.Entries[a].FirstObservedAt.Before(view.Entries[b].FirstObservedAt)
	})
	return view
}

// Entries gives the retained entries of one service, oldest first. An empty
// serviceID gives every entry. The caller receives deep copies.
func (j *Journal) Entries(serviceID string) []JournalEntry {
	return j.View(serviceID).Entries
}

func serializedJournalEntrySize(entry JournalEntry) int64 {
	raw, err := json.Marshal(entry)
	if err != nil {
		return 0
	}
	return int64(len(raw))
}
