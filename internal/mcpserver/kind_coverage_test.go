package mcpserver

import (
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/gotify"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/grafana"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/opensearch"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/proxmoxbackup"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/scrutiny"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/unifi"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/uptimekuma"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// Each loss that an adapter reports must reach the source outcome. A lost flag
// makes a partial read look complete.
func TestAdapterLossReachesTheSourceOutcome(t *testing.T) {
	type apply = func(*evidence.SourceOutcome)
	for name, tc := range map[string]struct {
		apply  apply
		reason string
	}{
		"unifi partial":       {func(o *evidence.SourceOutcome) { applyUnifiResult(o, unifi.Result{Partial: true}) }, "partial_fetch"},
		"unifi truncated":     {func(o *evidence.SourceOutcome) { applyUnifiResult(o, unifi.Result{Truncated: true}) }, "truncated"},
		"unifi missing":       {func(o *evidence.SourceOutcome) { applyUnifiResult(o, unifi.Result{MissingExpected: true}) }, "unmatched_binding"},
		"unifi discarded":     {func(o *evidence.SourceOutcome) { applyUnifiResult(o, unifi.Result{Discarded: 1}) }, "partial_invalid_records"},
		"opensearch clamped":  {func(o *evidence.SourceOutcome) { applyOpensearchResult(o, opensearch.Result{WindowClamped: true}) }, "truncated"},
		"opensearch upstream": {func(o *evidence.SourceOutcome) { applyOpensearchResult(o, opensearch.Result{UpstreamTruncated: true}) }, "truncated"},
		"opensearch partial":  {func(o *evidence.SourceOutcome) { applyOpensearchResult(o, opensearch.Result{Partial: true}) }, "partial_fetch"},
		"uptime retention": {func(o *evidence.SourceOutcome) {
			applyUptimeKumaResult(o, uptimekuma.Result{RetentionLimited: true})
			if !o.RetentionLimited {
				o.Reason = "the retention_limited flag is lost"
			}
		}, "retention_limited"},
		"uptime truncated":   {func(o *evidence.SourceOutcome) { applyUptimeKumaResult(o, uptimekuma.Result{Truncated: true}) }, "truncated"},
		"uptime missing":     {func(o *evidence.SourceOutcome) { applyUptimeKumaResult(o, uptimekuma.Result{MissingExpected: true}) }, "unmatched_binding"},
		"uptime partial":     {func(o *evidence.SourceOutcome) { applyUptimeKumaResult(o, uptimekuma.Result{Partial: true}) }, "partial_fetch"},
		"scrutiny partial":   {func(o *evidence.SourceOutcome) { applyScrutinyResult(o, scrutiny.Result{Partial: true}) }, "partial_fetch"},
		"scrutiny missing":   {func(o *evidence.SourceOutcome) { applyScrutinyResult(o, scrutiny.Result{MissingExpected: true}) }, "unmatched_binding"},
		"scrutiny truncated": {func(o *evidence.SourceOutcome) { applyScrutinyResult(o, scrutiny.Result{Truncated: true}) }, "truncated"},
		"grafana clamped":    {func(o *evidence.SourceOutcome) { applyGrafanaResult(o, grafana.Result{WindowClamped: true}) }, "truncated"},
		"grafana truncated":  {func(o *evidence.SourceOutcome) { applyGrafanaResult(o, grafana.Result{Truncated: true}) }, "truncated"},
		"proxmox_backup clamped": {func(o *evidence.SourceOutcome) {
			applyProxmoxBackupTaskResult(o, proxmoxbackup.Result{WindowClamped: true, RetentionLimited: true})
		}, "truncated"},
		"proxmox_backup page cut": {func(o *evidence.SourceOutcome) {
			applyProxmoxBackupTaskResult(o, proxmoxbackup.Result{Truncated: true, RetentionLimited: true})
		}, "truncated"},
		"grafana discarded": {func(o *evidence.SourceOutcome) { applyGrafanaResult(o, grafana.Result{Discarded: 1}) }, "partial_invalid_records"},
		"gotify retention":  {func(o *evidence.SourceOutcome) { applyGotifyResult(o, gotify.Result{RetentionLimited: true}) }, "retention_limited"},
		"gotify overlap":    {func(o *evidence.SourceOutcome) { applyGotifyResult(o, gotify.Result{Overlap: true}) }, "pagination_overlap"},
		"gotify cursor":     {func(o *evidence.SourceOutcome) { applyGotifyResult(o, gotify.Result{PaginationUnverified: true}) }, "pagination_unverified"},
		"gotify date stop":  {func(o *evidence.SourceOutcome) { applyGotifyResult(o, gotify.Result{WalkStoppedByDate: true}) }, "unknown_history_coverage"},
		"gotify truncated":  {func(o *evidence.SourceOutcome) { applyGotifyResult(o, gotify.Result{Truncated: true}) }, "truncated"},
	} {
		outcome := evidence.SourceOutcome{Status: "ok", Complete: true, ItemCount: 1}
		tc.apply(&outcome)
		if outcome.Complete || outcome.Reason != tc.reason || (tc.reason == "truncated") != outcome.Truncated {
			t.Errorf("%s: outcome %+v, want reason %q", name, outcome, tc.reason)
		}
	}
}
