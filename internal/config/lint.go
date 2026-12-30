package config

import (
	"fmt"
	"sort"
	"time"
)

// Finding is one lint warning about a valid but risky configuration choice.
// The text fields name configuration paths and identifiers only. They never
// hold a configured value, because a value can be a misplaced secret.
type Finding struct {
	Code string `json:"code"`
	Path string `json:"path"`
	Note string `json:"note"`
}

// longSourceCacheTTL is the source cache TTL above that Lint warns. The
// source response cache exists to coalesce the reads of one tool call. A
// longer TTL serves an upstream response that is already old on a cache hit.
const longSourceCacheTTL = time.Minute

// Lint reports the risky but valid choices of a validated configuration. It
// reads no file, no environment variable, and no network resource. The
// findings sort by path and code, so two runs give the same report.
func Lint(cfg *Config) []Finding {
	var findings []Finding
	add := func(code, path, note string) {
		findings = append(findings, Finding{Code: code, Path: path, Note: note})
	}

	if cfg.Limits.EvidenceCacheTTL > cfg.Limits.DefaultWindow {
		add("long_evidence_cache_ttl", "limits.evidence_cache_ttl",
			"evidence_cache_ttl is longer than default_window; a repeated call can serve evidence that predates the default window")
	}
	if cfg.Limits.SourceCacheTTL > longSourceCacheTTL {
		add("long_source_cache_ttl", "limits.source_cache_ttl",
			"source_cache_ttl is longer than 1m; a cache hit can serve an upstream response that is more than a minute old")
	}

	// boundSources holds the sources that at least one service binding
	// references. An evidence tool reads a source only through a binding, so
	// an unbound source stays unread.
	boundSources := map[string]struct{}{}
	for _, svc := range cfg.Services {
		for _, kind := range svc.Sources.KindNames() {
			if binding := svc.Sources.Binding(kind); binding != nil {
				boundSources[binding.SourceName()] = struct{}{}
			}
		}
	}

	names := make([]string, 0, len(cfg.Sources))
	for name := range cfg.Sources {
		names = append(names, name)
	}
	sort.Strings(names)
	firstDestination := map[string]string{}
	for _, name := range names {
		src := cfg.Sources[name]
		base := "sources." + name
		for index, network := range src.AllowedCIDRs {
			ones, bits := network.Mask.Size()
			if ones == 0 {
				// A /0 entry covers one address family only. Contains compares
				// the address length with the network length, so an IPv4 /0
				// rejects every IPv6 address and an IPv6 /0 rejects every IPv4
				// address. ParseCIDR gives a 32-bit mask for IPv4 and a 128-bit
				// mask for IPv6. The note names the family, never the value.
				// The index is zero-padded to two digits, because the report
				// sorts by path and a bare index would sort [10] before [2].
				// The parser accepts at most 32 entries, so two digits suffice.
				note := "the entry is the unspecified IPv6 network; it permits every IPv6 address and rejects every IPv4 address, so keep one entry per family"
				if bits == 32 {
					note = "the entry is the unspecified IPv4 network; it permits every IPv4 address and rejects every IPv6 address, so keep one entry per family"
				}
				add("broad_cidr", fmt.Sprintf("%s.allowed_cidrs[%02d]", base, index), note)
			}
		}
		if first, seen := firstDestination[src.BaseURL]; seen {
			add("duplicate_destination", base,
				"shares its base_url with source "+first)
		} else {
			firstDestination[src.BaseURL] = name
		}
		if _, bound := boundSources[name]; !bound {
			add("unbound_source", base,
				"no service binding references this source; no evidence tool can read it")
		}
		if src.Retry.Enabled() && src.Retry.TotalTimeout > cfg.Limits.PerSourceTimeout {
			add("retry_budget_exceeds_source_timeout", base+".retry.total_timeout",
				"the retry total_timeout is longer than limits.per_source_timeout; the per-source timeout ends the read before the retry budget is spent")
		}
		// The global source_cache_ttl is the default, not a cap. An explicit
		// per-source cache_ttl above the threshold sets the effective TTL of
		// this source, so it gets the same warning at its own path. An
		// inherited TTL adds no per-source finding, because the global check
		// above already reports it. A manually built Source leaves
		// CacheTTLSet false and inherits the global TTL, the same rule the
		// runtime applies.
		if src.CacheTTLSet && src.CacheTTL > longSourceCacheTTL {
			add("long_source_cache_ttl", base+".cache_ttl",
				"cache_ttl is longer than 1m; a cache hit can serve an upstream response that is more than a minute old")
		}
	}

	for _, svc := range cfg.Services {
		for _, kind := range svc.Sources.KindNames() {
			key, retention, bound, ok := statedRetention(svc.Sources.Binding(kind), cfg.Limits.MaxIncidentWindow)
			if !ok || retention >= bound {
				continue
			}
			add("retention_below_max_window", "services."+svc.ID+".sources."+kind+"."+key,
				"the stated retention is shorter than the largest window that a read can request; a windowed read can start before the retention and report retention_limited")
		}
	}

	sort.Slice(findings, func(i, j int) bool {
		if findings[i].Path != findings[j].Path {
			return findings[i].Path < findings[j].Path
		}
		return findings[i].Code < findings[j].Code
	})
	return findings
}

// statedRetention gives the configuration key, the stated retention, and the
// window bound of a binding whose windowed read reports retention_limited when
// the window start predates that retention. The bound is the largest window
// that the read can request: limits.max_incident_window for most kinds, and
// the smaller of the effective max_window and limits.max_incident_window for
// home_assistant, because that adapter clamps the read to its own max_window
// before the comparison. The gotify evidence read sets retention_limited from
// the stated retention, the same as loki; only its doctor diagnostic clears
// the verdict. ok is false for every other kind and for an unstated retention.
func statedRetention(binding Binding, maxIncidentWindow time.Duration) (key string, retention, bound time.Duration, ok bool) {
	switch ref := binding.(type) {
	case LokiRef:
		return "retention", ref.Retention, maxIncidentWindow, ref.Retention > 0
	case PrometheusRef:
		return "retention", ref.Retention, maxIncidentWindow, ref.Retention > 0
	case KubernetesRef:
		return "event_retention", ref.EventRetention, maxIncidentWindow, ref.EventRetention > 0
	case GotifyRef:
		return "retention", ref.Retention, maxIncidentWindow, ref.Retention > 0
	case HomeAssistantRef:
		maxWindow := ref.MaxWindow
		if maxWindow <= 0 {
			maxWindow = homeAssistantDefaultMaxWindow
		}
		bound := maxIncidentWindow
		if maxWindow < bound {
			bound = maxWindow
		}
		return "history_retention", ref.HistoryRetention, bound, ref.HistoryRetention > 0
	}
	return "", 0, 0, false
}
