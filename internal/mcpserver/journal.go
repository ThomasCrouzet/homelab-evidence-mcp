package mcpserver

import (
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// This file holds the optional in-memory transition journal. The journal
// records observed state changes of snapshot sources during one server
// process. It keeps no history before its start, it records no transition for
// a period the process did not observe, and it disappears on exit.

// journalStateAttrs gives the attribute keys that define the observed state
// of a snapshot item of one source kind. Volatile values, such as a running
// duration, a status text with an age, or a metric percentage, stay out, so a
// repeated poll of one state creates no transition. A kind without an entry
// keeps the severity as its state.
var journalStateAttrs = map[evidence.SourceKind][]string{
	evidence.SourceDocker: {"state", "health_readiness"},
	evidence.SourceBeszel: {"status"},
}

// journalNote states the interpretation rules of the journal section.
const journalNote = "Process-local observation journal. It is not persistent history and it does not identify a cause. Entries cover only the states this process observed since started_at. A window before started_at is unknown."

// journalObservation derives one journal observation from a collected item.
// An item that the adapter marks as a current snapshot is journaled with its
// stable state attributes. An observed absence of a snapshot object, reported
// with found=false and no snapshot marker, is journaled as its own state, so
// it closes the open entry of the object instead of leaving the last state
// stretch across the absence. The journal covers the snapshot kinds that
// journalStateAttrs names and fails closed for every other kind. The summary
// passes the redaction engine and a size bound again, like other evidence
// text.
func (a *App) journalObservation(sourceName string, kind evidence.SourceKind, item evidence.Item) (evidence.Observation, bool) {
	attrs, covered := journalStateAttrs[kind]
	if !covered {
		// The journal covers snapshot sources only.
		return evidence.Observation{}, false
	}
	state := map[string]string{}
	snapshot, _ := item.Attributes["snapshot"].(bool)
	if snapshot {
		for _, key := range attrs {
			if value, ok := item.Attributes[key].(string); ok && value != "" {
				state[key] = value
			}
		}
	} else {
		found, ok := item.Attributes["found"].(bool)
		if !ok || found {
			return evidence.Observation{}, false
		}
		state["found"] = "false"
	}
	summary, redactions, truncated := redaction.ApplyAndTruncate(a.Redact, item.Summary, 256)
	return evidence.Observation{
		ObjectKey:         journalObjectKey(sourceName, kind, item),
		ServiceID:         item.ServiceID,
		Source:            item.Source,
		SourceID:          item.SourceID,
		Kind:              item.Kind,
		Severity:          item.Severity,
		State:             state,
		Summary:           summary,
		Untrusted:         item.Untrusted,
		Truncated:         truncated,
		RedactionsApplied: item.RedactionsApplied + redactions,
		ObservedAt:        item.ObservedAt,
	}, true
}

// journalObjectKey gives the journal object key of one binding. A snapshot
// binding names exactly one object, so the key derives from the source name,
// the service, and the kind, not from the display identity of the item. A
// present item can carry the observed object name while an absence item
// carries the configured selector; both observations cover the same bound
// object, so an observed absence closes the open entry of the binding.
// SourceID stays a reported field of each entry.
func journalObjectKey(sourceName string, kind evidence.SourceKind, item evidence.Item) string {
	return sourceName + "\x00" + string(kind) + "\x00" + item.ServiceID + "\x00" + string(item.Kind)
}

// observeJournal records the items of one successful source read. A read that
// the source cache served, that shared an in-flight response, or that mixed
// cached and fresh responses records nothing: the process did not observe a
// fresh state in that read, and a cache hit must not create a duplicate
// transition. A canceled or failed read never reaches this function.
func (a *App) observeJournal(sourceName string, kind evidence.SourceKind, cacheState string, items []evidence.Item) {
	if a.Journal == nil {
		return
	}
	switch cacheState {
	case "", "miss", "disabled":
		// No request, all requests fresh, or the source cache is off.
	default:
		return
	}
	for _, item := range items {
		if obs, ok := a.journalObservation(sourceName, kind, item); ok {
			a.Journal.Observe(obs)
		}
	}
}

// JournalOut is the journal section of a service_status response.
type JournalOut struct {
	// StartedAt is the journal start time and the coverage start of the
	// entries. The journal reports no transition before this time.
	StartedAt string `json:"started_at"`
	// Entries holds the retained entries of the service, oldest first.
	Entries []evidence.JournalEntry `json:"entries,omitempty"`
	// OmittedEntries counts the entries that the response byte budget
	// removed from this response.
	OmittedEntries int `json:"omitted_entries,omitempty"`
	// EvictedEntries counts the entries of this service that the journal
	// bounds evicted since StartedAt. The journal no longer holds them, so
	// no response can deliver them. A short entry list must not look like a
	// quiet service.
	EvictedEntries uint64 `json:"evicted_entries,omitempty"`
	Note           string `json:"note"`
}

// journalView builds the journal section of one service response. It returns
// nil when the journal is disabled, and also while the section holds no entry
// and no eviction count: the fixed part of the section (started_at and the
// note) costs response budget that the byte budget cannot trim, so an empty
// section must not appear. The entries are copies, so a response trim never
// changes the journal.
func (a *App) journalView(serviceID string) *JournalOut {
	if a.Journal == nil {
		return nil
	}
	view := a.Journal.View(serviceID)
	if len(view.Entries) == 0 && view.EvictedEntries == 0 {
		return nil
	}
	return &JournalOut{
		StartedAt:      view.StartedAt.UTC().Format(time.RFC3339Nano),
		Entries:        view.Entries,
		EvictedEntries: view.EvictedEntries,
		Note:           journalNote,
	}
}

// journalStats gives the capabilities journal stats. It returns nil when the
// journal is disabled, so the field stays absent from the response.
func (a *App) journalStats() *evidence.JournalStats {
	if a.Journal == nil {
		return nil
	}
	stats := a.Journal.Stats()
	return &stats
}

// trimJournalToBudget drops the oldest journal entries of the response until
// the response fits its byte budget. The journal is supplementary context, so
// the budget trims its entries before it trims items. Each pass drops a chunk
// estimated from the measured entry size, so a large journal needs few
// measurements. The response counts every dropped entry in omitted_entries.
// When the entry list is empty and the section floor (started_at, the
// counters, and the note) still pushes the response over the budget, the
// function drops the whole section: the floor cannot be trimmed entry by
// entry, and the journal must not cost a retrieved item that the same call
// without the section delivers. The item-scoped loss flags stay clear: a
// journal trim omits no retrieved item, so it sets neither
// byte_budget_truncated nor delivery_complete.
func trimJournalToBudget(out *ServiceStatusOut) {
	journal := out.Journal
	if journal == nil {
		return
	}
	for finalizeServiceStatusSize(out) > out.ByteBudget && len(journal.Entries) > 0 {
		all := journal.Entries
		journal.Entries = nil
		without := wireSize(*out)
		journal.Entries = all
		total := wireSize(*out)
		perEntry := 1
		if len(all) > 0 && total > without {
			perEntry = (total - without) / len(all)
			if perEntry < 1 {
				perEntry = 1
			}
		}
		drop := 1
		if excess := total - out.ByteBudget; excess > 0 {
			drop = excess / perEntry
			if drop < 1 {
				drop = 1
			}
		}
		if drop > len(all) {
			drop = len(all)
		}
		journal.Entries = all[drop:]
		journal.OmittedEntries += drop
		// The chunk estimate can drop more entries than the budget needs
		// when the oldest entries are larger than the average. Give the
		// newest dropped entries back while the response still fits, so the
		// trim keeps the largest suffix that fits. Restoring every dropped
		// entry would rebuild the over-budget response, so the loop always
		// stops with at least one entry dropped.
		for drop > 0 {
			candidate := all[drop-1]
			journal.Entries = append([]evidence.JournalEntry{candidate}, journal.Entries...)
			if finalizeServiceStatusSize(out) <= out.ByteBudget {
				journal.OmittedEntries--
				drop--
				continue
			}
			journal.Entries = journal.Entries[1:]
			break
		}
	}
	// The section floor (started_at, the counters, and the note) cannot be
	// trimmed entry by entry. When it still pushes the response over the
	// budget, drop the whole section. The journal is supplementary context:
	// it gives way before any retrieved item, like the cursor fields give way
	// when they alone push the response over the budget.
	if finalizeServiceStatusSize(out) > out.ByteBudget {
		out.Journal = nil
	}
}
