package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/beszel"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/docker"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/gatus"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/healthchecks"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/loki"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/ntfy"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/metrics"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// adapterOf gives the client of one configured source with a checked type.
// A missing client keeps an explicit source error instead of a nil read.
func adapterOf[T any](host registry.Host, kind evidence.SourceKind, sourceName string) (*T, error) {
	client, ok := host.Adapters(kind)[sourceName].(*T)
	if !ok || client == nil {
		return nil, fmt.Errorf("%s client missing", kind)
	}
	return client, nil
}

func collectGatusStatus(ctx context.Context, host registry.Host, serviceID string, ref config.GatusRef) (evidence.SourceOutcome, []evidence.Item) {
	var status gatus.StatusResult
	outcome, items := host.RunSource(ctx, ref.Source, evidence.SourceGatus, func(ctx context.Context) ([]evidence.Item, error) {
		cli, err := adapterOf[gatus.Client](host, evidence.SourceGatus, ref.Source)
		if err != nil {
			return nil, err
		}
		status, err = cli.Status(ctx, serviceID, ref.EndpointKey)
		if err != nil {
			return nil, err
		}
		return []evidence.Item{status.Item}, nil
	})
	if outcome.Status == "ok" && len(items) == 1 {
		switch {
		case !status.Matched:
			outcome.Reason = "unmatched_binding"
			outcome.Complete = false
		case status.Records == 0:
			// The endpoint has no result records. Coverage is complete, but the
			// endpoint state is unknown and must not look healthy.
			outcome.Reason = "empty_result"
		case status.Discarded > 0:
			// The selected item stays valid evidence. Other records in the same
			// snapshot cannot be interpreted, so the source coverage is partial.
			outcome.Discarded = status.Discarded
			outcome.Complete = false
			outcome.Reason = "partial_invalid_records"
		}
	}
	markEmpty(&outcome)
	return outcome, items
}

func collectGatusWindow(ctx context.Context, host registry.Host, serviceID string, ref config.GatusRef, start, end time.Time, max int) (evidence.SourceOutcome, []evidence.Item) {
	var window gatus.WindowResult
	outcome, items := host.RunSource(ctx, ref.Source, evidence.SourceGatus, func(ctx context.Context) ([]evidence.Item, error) {
		cli, err := adapterOf[gatus.Client](host, evidence.SourceGatus, ref.Source)
		if err != nil {
			return nil, err
		}
		if max <= 0 || max > host.Limits().MaxEvidenceItems {
			max = host.Limits().MaxEvidenceItems
		}
		window, err = cli.EvidenceInWindow(ctx, serviceID, ref.EndpointKey, start, end, max)
		return window.Items, err
	})
	if outcome.Status == "ok" {
		if !window.Matched {
			outcome.Reason = "unmatched_binding"
			outcome.Complete = false
		} else {
			// Gatus keeps a bounded result count per endpoint. The adapter
			// cannot prove that a window is fully retained.
			outcome.RetentionLimited = true
			outcome.Complete = false
			switch {
			case window.Discarded > 0:
				outcome.Discarded = window.Discarded
				outcome.Reason = "partial_invalid_records"
			case window.Truncated:
				outcome.Reason = "truncated"
			default:
				outcome.Reason = "retention_limited"
			}
		}
		markTruncated(&outcome, false, window.Truncated)
	}
	markEmpty(&outcome)
	return outcome, items
}

func collectDockerStatus(ctx context.Context, host registry.Host, serviceID string, ref config.DockerRef) (evidence.SourceOutcome, []evidence.Item) {
	outcome, items := host.RunSource(ctx, ref.Source, evidence.SourceDocker, func(ctx context.Context) ([]evidence.Item, error) {
		cli, err := adapterOf[docker.Client](host, evidence.SourceDocker, ref.Source)
		if err != nil {
			return nil, err
		}
		return cli.Evidence(ctx, serviceID, ref.ContainerName)
	})
	if len(items) == 1 && isMissingItem(items[0]) {
		outcome.Reason = "unmatched_binding"
		outcome.Complete = false
	}
	markEmpty(&outcome)
	return outcome, items
}

func collectDockerWindow(ctx context.Context, host registry.Host, serviceID string, ref config.DockerRef, start, end time.Time) (evidence.SourceOutcome, []evidence.Item) {
	if windowIsHistorical(end) {
		return unsupportedHistory(ref.Source, evidence.SourceDocker), nil
	}
	outcome, items := host.RunSource(ctx, ref.Source, evidence.SourceDocker, func(ctx context.Context) ([]evidence.Item, error) {
		cli, err := adapterOf[docker.Client](host, evidence.SourceDocker, ref.Source)
		if err != nil {
			return nil, err
		}
		current, err := cli.Evidence(ctx, serviceID, ref.ContainerName)
		return filterCurrentSnapshots(current, start, end), err
	})
	markSnapshotHistory(&outcome, start, end)
	markEmpty(&outcome)
	return outcome, items
}

func collectLoki(ctx context.Context, host registry.Host, serviceID string, ref config.LokiRef, start, end time.Time, text, rx string, limit int) (evidence.SourceOutcome, []evidence.Item) {
	stats := loki.QueryStats{}
	localTruncated := false
	outcome, items := host.RunSource(ctx, ref.Source, evidence.SourceLoki, func(ctx context.Context) ([]evidence.Item, error) {
		cli, err := adapterOf[loki.Client](host, evidence.SourceLoki, ref.Source)
		if err != nil {
			return nil, err
		}
		result, cut, err := cli.Search(ctx, loki.QueryOptions{
			ServiceID: serviceID,
			Selector:  ref.Selector,
			Start:     start,
			End:       end,
			Limit:     limit,
			Text:      text,
			Regex:     rx,
			Stats:     &stats,
		})
		localTruncated = cut
		return result, err
	})
	markTruncated(&outcome, false, localTruncated)
	markDiscarded(&outcome, stats.Discarded())
	// Loki does not document its retention. A windowed read cannot prove
	// full coverage when the binding states no retention, or when the window
	// starts before the stated retention. The verdict is evaluated at the
	// collection time of the read, not at the wall clock of this call, so a
	// source cache hit keeps the verdict of the original collection. A more
	// specific loss that markTruncated or markDiscarded already named keeps
	// its reason.
	if outcome.Status == "ok" && !start.IsZero() && !end.IsZero() {
		collectedAt := outcome.CollectedAt
		if collectedAt.IsZero() {
			collectedAt = time.Now().UTC()
		}
		switch {
		case ref.Retention <= 0:
			outcome.Complete = false
			if outcome.Reason == "" {
				outcome.Reason = "unknown_history_coverage"
			}
		case start.Before(collectedAt.Add(-ref.Retention)):
			outcome.RetentionLimited = true
			outcome.Complete = false
			if outcome.Reason == "" {
				outcome.Reason = "retention_limited"
			}
		}
	}
	markEmpty(&outcome)
	return outcome, items
}

func collectHCStatus(ctx context.Context, host registry.Host, serviceID string, ref config.HealthchecksRef) (evidence.SourceOutcome, []evidence.Item) {
	filtered := false
	outcome, items := host.RunSource(ctx, ref.Source, evidence.SourceHealthchecks, func(ctx context.Context) ([]evidence.Item, error) {
		cli, err := adapterOf[healthchecks.Client](host, evidence.SourceHealthchecks, ref.Source)
		if err != nil {
			return nil, err
		}
		result, err := cli.Status(ctx, serviceID, healthchecks.FilterFromRef(&ref))
		if errors.Is(err, healthchecks.ErrStatusFilterNoMatch) {
			filtered = true
			return nil, nil
		}
		return result, err
	})
	if filtered {
		outcome.Status = "ok"
		outcome.Complete = true
		outcome.Reason = "status_filter_no_match"
		outcome.Error = ""
		outcome.ItemCount = 0
	}
	markHealthchecksIdentity(&outcome, items)
	markEmpty(&outcome)
	return outcome, items
}

// markHealthchecksIdentity reports a selected check without a unique identity.
func markHealthchecksIdentity(outcome *evidence.SourceOutcome, items []evidence.Item) {
	if outcome.Status != "ok" {
		return
	}
	for _, item := range items {
		if item.IdentityUnverified {
			outcome.Complete = false
			outcome.Reason = "identity_unverified"
			return
		}
	}
}

func collectHCWindow(ctx context.Context, host registry.Host, serviceID string, ref config.HealthchecksRef, start, end time.Time) (evidence.SourceOutcome, []evidence.Item) {
	if ref.HistoryMode == "transitions" {
		transition := healthchecks.TransitionResult{}
		outcome, items := host.RunSource(ctx, ref.Source, evidence.SourceHealthchecks, func(ctx context.Context) ([]evidence.Item, error) {
			cli, err := adapterOf[healthchecks.Client](host, evidence.SourceHealthchecks, ref.Source)
			if err != nil {
				return nil, err
			}
			f := healthchecks.FilterFromRef(&ref)
			// A status filter must not hide a check that recovered.
			f.Status = ""
			transition, err = cli.Transitions(ctx, serviceID, f, start, end)
			return transition.Items, err
		})
		applyHCTransition(&outcome, transition, items)
		return outcome, items
	}
	if windowIsHistorical(end) {
		return unsupportedHistory(ref.Source, evidence.SourceHealthchecks), nil
	}
	outcome, items := host.RunSource(ctx, ref.Source, evidence.SourceHealthchecks, func(ctx context.Context) ([]evidence.Item, error) {
		cli, err := adapterOf[healthchecks.Client](host, evidence.SourceHealthchecks, ref.Source)
		if err != nil {
			return nil, err
		}
		f := healthchecks.FilterFromRef(&ref)
		// Incident paths and cron failure paths always select current down/grace/paused
		// states. A binding status_filter of "up" must not hide failures.
		f.Status = ""
		return cli.FailedInWindow(ctx, serviceID, f, start, end)
	})
	markSnapshotHistory(&outcome, start, end)
	markHealthchecksIdentity(&outcome, items)
	markEmpty(&outcome)
	return outcome, items
}

func applyHCTransition(outcome *evidence.SourceOutcome, transition healthchecks.TransitionResult, items []evidence.Item) {
	outcome.QueriedChecks = transition.Requests
	outcome.FailedChecks = transition.Failures
	outcome.UnauthorizedChecks = transition.Unauthorized
	outcome.MissingIdentityChecks = transition.MissingIdentity
	outcome.Omitted = transition.Omitted
	outcome.Discarded = transition.Discarded
	outcome.LocalTruncated = transition.Truncated
	outcome.Truncated = transition.Truncated
	// The upstream history endpoint does not document complete retention.
	outcome.Complete = false
	if outcome.Status == "ok" {
		outcome.Reason = "unknown_history_coverage"
		switch {
		case transition.Budget > 0:
			outcome.Reason = "request_budget_exceeded"
			outcome.Error = fmt.Sprintf("%d healthcheck history request(s) skipped by the source request budget", transition.Budget)
		case transition.Unauthorized > 0:
			outcome.Reason = "authentication_failed"
			outcome.Error = fmt.Sprintf("%d healthcheck history request(s) returned 401 or 403", transition.Unauthorized)
		case transition.Exhausted > 0:
			outcome.Reason = "retry_exhausted"
			outcome.Error = fmt.Sprintf("%d healthcheck history request(s) ended the source retry policy", transition.Exhausted)
		case transition.Failures > 0:
			outcome.Reason = "partial_fetch"
			outcome.Error = fmt.Sprintf("%d healthcheck history request(s) failed", transition.Failures)
		case transition.MissingIdentity > 0:
			outcome.Reason = "missing_identity"
			outcome.Error = fmt.Sprintf("%d selected check(s) expose no unique_key for history", transition.MissingIdentity)
		case transition.Omitted > 0:
			outcome.Reason = "omitted_checks"
		case transition.Truncated:
			outcome.Reason = "truncated"
		}
	}
	markHealthchecksIdentity(outcome, items)
}

// collectHCWindowFrom uses one shared checks inventory for one binding.
func collectHCWindowFrom(ctx context.Context, host registry.Host, snapshot healthchecks.Snapshot, serviceID string, ref config.HealthchecksRef, start, end time.Time) (evidence.SourceOutcome, []evidence.Item) {
	if ref.HistoryMode == "transitions" {
		transition := healthchecks.TransitionResult{}
		outcome, items := host.RunSource(ctx, ref.Source, evidence.SourceHealthchecks, func(ctx context.Context) ([]evidence.Item, error) {
			cli, err := adapterOf[healthchecks.Client](host, evidence.SourceHealthchecks, ref.Source)
			if err != nil {
				return nil, err
			}
			f := healthchecks.FilterFromRef(&ref)
			f.Status = ""
			transition, err = cli.TransitionsFrom(ctx, snapshot, serviceID, f, start, end)
			return transition.Items, err
		})
		applyHCTransition(&outcome, transition, items)
		return outcome, items
	}
	outcome, items := host.RunSource(ctx, ref.Source, evidence.SourceHealthchecks, func(ctx context.Context) ([]evidence.Item, error) {
		cli, err := adapterOf[healthchecks.Client](host, evidence.SourceHealthchecks, ref.Source)
		if err != nil {
			return nil, err
		}
		f := healthchecks.FilterFromRef(&ref)
		f.Status = ""
		return cli.FailedInWindowFrom(snapshot, serviceID, f, start, end)
	})
	markSnapshotHistory(&outcome, start, end)
	markHealthchecksIdentity(&outcome, items)
	markEmpty(&outcome)
	return outcome, items
}

// collectRegisteredFailedCrons queries only the Healthchecks bindings declared
// in the service registry. It does not enumerate unbound checks in a source.
func collectRegisteredFailedCrons(ctx context.Context, host registry.Host, services []config.Service, start, end time.Time) ([]evidence.SourceOutcome, []evidence.Item, bool) {
	type binding struct {
		service config.Service
		ref     config.HealthchecksRef
	}
	bindings := make([]binding, 0)
	bound := map[string]bool{}
	for _, svc := range services {
		value := svc.Sources.Binding("healthchecks")
		if value == nil {
			continue
		}
		ref, ok := value.(config.HealthchecksRef)
		if !ok {
			continue
		}
		bindings = append(bindings, binding{service: svc, ref: ref})
		bound[ref.Source] = true
	}
	// Collect one checks inventory per source instance. Each fetch keeps the
	// per-source deadline and the per-source limits. The number of active
	// workers is bounded, independent of the service count.
	snapshots := map[string]healthchecks.Snapshot{}
	inventoryFailure := map[string]evidence.SourceOutcome{}
	sourceNames := make([]string, 0, len(bound))
	for name := range bound {
		sourceNames = append(sourceNames, name)
	}
	sort.Strings(sourceNames)
	if len(sourceNames) > 0 {
		jobs := make(chan string)
		var wg sync.WaitGroup
		var mu sync.Mutex
		maxWorkers := host.Limits().MaxConcurrentSources
		if maxWorkers <= 0 {
			maxWorkers = config.DefaultMaxConcurrentSources
		}
		workers := len(sourceNames)
		if workers > maxWorkers {
			workers = maxWorkers
		}
		for worker := 0; worker < workers; worker++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for name := range jobs {
					var snapshot healthchecks.Snapshot
					outcome, _ := host.RunSource(ctx, name, evidence.SourceHealthchecks, func(ctx context.Context) ([]evidence.Item, error) {
						cli, err := adapterOf[healthchecks.Client](host, evidence.SourceHealthchecks, name)
						if err != nil {
							return nil, err
						}
						var fetchErr error
						snapshot, fetchErr = cli.Fetch(ctx)
						return nil, fetchErr
					})
					mu.Lock()
					if outcome.Status == "ok" {
						snapshots[name] = snapshot
					} else {
						inventoryFailure[name] = outcome
					}
					mu.Unlock()
				}
			}()
		}
		for _, name := range sourceNames {
			jobs <- name
		}
		close(jobs)
		wg.Wait()
	}

	adapters := host.Adapters(evidence.SourceHealthchecks)
	outcomes := make([]evidence.SourceOutcome, 0, len(bindings)+len(adapters))
	items := make([]evidence.Item, 0)
	if len(bindings) > 0 {
		jobs := make(chan binding)
		var wg sync.WaitGroup
		var mu sync.Mutex
		maxWorkers := host.Limits().MaxConcurrentSources
		if maxWorkers <= 0 {
			maxWorkers = config.DefaultMaxConcurrentSources
		}
		workers := len(bindings)
		if workers > maxWorkers {
			workers = maxWorkers
		}
		for worker := 0; worker < workers; worker++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for job := range jobs {
					var outcome evidence.SourceOutcome
					var its []evidence.Item
					if failure, failed := inventoryFailure[job.ref.Source]; failed {
						// Every binding backed by the failed inventory keeps
						// the same explicit failure outcome.
						outcome = failure
					} else {
						outcome, its = collectHCWindowFrom(ctx, host, snapshots[job.ref.Source], job.service.ID, job.ref, start, end)
					}
					outcome.ServiceID = job.service.ID
					mu.Lock()
					outcomes = append(outcomes, outcome)
					items = append(items, its...)
					mu.Unlock()
				}
			}()
		}
		for _, job := range bindings {
			jobs <- job
		}
		close(jobs)
		wg.Wait()
	}
	excluded := false
	for name := range adapters {
		if bound[name] {
			continue
		}
		excluded = true
		outcomes = append(outcomes, evidence.SourceOutcome{
			SourceName: name,
			Kind:       evidence.SourceHealthchecks,
			Status:     "skipped",
			Reason:     "outside_registry_scope",
			Complete:   false,
		})
	}
	return outcomes, items, excluded
}

func collectBeszel(ctx context.Context, host registry.Host, serviceID string, ref config.BeszelRef) (evidence.SourceOutcome, []evidence.Item) {
	outcome, items := host.RunSource(ctx, ref.Source, evidence.SourceBeszel, func(ctx context.Context) ([]evidence.Item, error) {
		cli, err := adapterOf[beszel.Client](host, evidence.SourceBeszel, ref.Source)
		if err != nil {
			return nil, err
		}
		return cli.Evidence(ctx, serviceID, ref.SystemName)
	})
	if len(items) == 1 && isMissingItem(items[0]) {
		outcome.Reason = "unmatched_binding"
		outcome.Complete = false
	}
	markBeszelCollection(&outcome, items)
	markEmpty(&outcome)
	return outcome, items
}

func collectBeszelWindow(ctx context.Context, host registry.Host, serviceID string, ref config.BeszelRef, start, end time.Time) (evidence.SourceOutcome, []evidence.Item) {
	if windowIsHistorical(end) {
		return unsupportedHistory(ref.Source, evidence.SourceBeszel), nil
	}
	outcome, items := host.RunSource(ctx, ref.Source, evidence.SourceBeszel, func(ctx context.Context) ([]evidence.Item, error) {
		cli, err := adapterOf[beszel.Client](host, evidence.SourceBeszel, ref.Source)
		if err != nil {
			return nil, err
		}
		current, err := cli.Evidence(ctx, serviceID, ref.SystemName)
		return filterCurrentSnapshots(current, start, end), err
	})
	markSnapshotHistory(&outcome, start, end)
	markBeszelCollection(&outcome, items)
	markEmpty(&outcome)
	return outcome, items
}

// runCollectorSet runs each collector function with at most maxWorkers reads
// in flight. A canceled call stops the wait for a free slot, and the collector
// then reports the ended context as its outcome, so every bound source has one
// outcome. The recorder measures the wait for a free slot.
func runCollectorSet(ctx context.Context, reads []func(), maxWorkers int, recorder *metrics.Recorder) {
	if maxWorkers <= 0 {
		maxWorkers = config.DefaultMaxConcurrentSources
	}
	slots := make(chan struct{}, maxWorkers)
	var wg sync.WaitGroup
	for _, read := range reads {
		wg.Go(func() {
			waitStart := time.Now()
			select {
			case slots <- struct{}{}:
				recorder.RecordQueueWait(time.Since(waitStart))
				defer func() { <-slots }()
			case <-ctx.Done():
				// The collector reports the ended context as the outcome.
			}
			read()
		})
	}
	wg.Wait()
}

// markBeszelCollection reports page-age or pagination uncertainty.
func markBeszelCollection(outcome *evidence.SourceOutcome, items []evidence.Item) {
	if outcome.Status != "ok" {
		return
	}
	for _, item := range items {
		if overlap, _ := item.Attributes["pagination_overlap"].(bool); overlap {
			outcome.Reason = "pagination_overlap"
			outcome.Complete = false
			return
		}
	}
	for _, item := range items {
		if unverified, _ := item.Attributes["pagination_unverified"].(bool); unverified {
			outcome.Reason = "pagination_unverified"
			outcome.Complete = false
			return
		}
	}
	for _, item := range items {
		if mixed, _ := item.Attributes["mixed_page_age"].(bool); mixed {
			outcome.Reason = "mixed_page_age"
			outcome.Complete = false
			return
		}
	}
}

func collectNtfy(ctx context.Context, host registry.Host, serviceID string, ref config.NtfyRef, start, end time.Time, limit int) (evidence.SourceOutcome, []evidence.Item) {
	result := ntfy.Result{}
	outcome, items := host.RunSource(ctx, ref.Source, evidence.SourceNtfy, func(ctx context.Context) ([]evidence.Item, error) {
		cli, err := adapterOf[ntfy.Client](host, evidence.SourceNtfy, ref.Source)
		if err != nil {
			return nil, err
		}
		result, err = cli.HistoryDetail(ctx, serviceID, ref.Topic, start, end, limit)
		return result.Items, err
	})
	if outcome.Status == "ok" {
		// The replay endpoint is a short-lived cache, not an archive. A
		// successful empty replay cannot prove that no notification existed.
		outcome.RetentionLimited = true
		outcome.Complete = false
		outcome.Discarded = result.Discarded
		outcome.UnknownTimeRecords = result.UnknownTime
		markTruncated(&outcome, result.UpstreamTruncated, result.LocalTruncated)
		switch {
		case result.Discarded > 0:
			outcome.Reason = "partial_invalid_records"
		case outcome.Reason == "":
			outcome.Reason = "retention_limited"
		}
	}
	markEmpty(&outcome)
	return outcome, items
}

// collectNtfyDiagnostic checks one ntfy binding for the doctor. A diagnostic
// needs reachability, authorization, decoding, and a matching topic. The
// replay buffer cannot prove an unbounded history, so a bounded replay alone
// does not make the binding incomplete. The evidence paths keep that limit.
func collectNtfyDiagnostic(ctx context.Context, host registry.Host, serviceID string, ref config.NtfyRef, start, end time.Time, limit int) (evidence.SourceOutcome, []evidence.Item) {
	outcome, items := collectNtfy(ctx, host, serviceID, ref, start, end, limit)
	if outcome.Status != "ok" {
		return outcome, items
	}
	switch outcome.Reason {
	case "", "empty_result", "retention_limited", "truncated":
		// Only the diagnostic view drops the replay-coverage limit.
		outcome.Reason = ""
		outcome.Complete = true
		outcome.RetentionLimited = false
		outcome.Truncated = false
		outcome.UpstreamTruncated = false
		outcome.LocalTruncated = false
	}
	markEmpty(&outcome)
	return outcome, items
}

// sourceErrorOutcome reports a failed collection with the stable reason code.
func (a *App) sourceErrorOutcome(ctx, sourceCtx context.Context, sourceName string, kind evidence.SourceKind, err error, started time.Time) evidence.SourceOutcome {
	status := "error"
	reason := reasonForError(err)
	switch {
	case errors.Is(ctx.Err(), context.Canceled) || errors.Is(sourceCtx.Err(), context.Canceled):
		status = "canceled"
		reason = "canceled"
	case errors.Is(sourceCtx.Err(), context.DeadlineExceeded) ||
		errors.Is(ctx.Err(), context.DeadlineExceeded):
		status = "timeout"
		// A read that found no free slot sent no request, so the reason names
		// the local limit and not the source.
		if !errors.Is(err, httpx.ErrConcurrencyLimitExceeded) {
			reason = "timeout"
		}
	}
	return evidence.SourceOutcome{
		SourceName: sourceName,
		Kind:       kind,
		Status:     status,
		Reason:     reason,
		Error:      sanitizeErr(err, a.Redact),
		Complete:   false,
		DurationMS: time.Since(started).Milliseconds(),
	}
}

// reasonForError gives the reason code of a failed collection. An adapter
// selects a code with an error that has a Reason method.
func reasonForError(err error) string {
	var coded interface{ Reason() string }
	if errors.As(err, &coded) {
		return coded.Reason()
	}
	if errors.Is(err, healthchecks.ErrNoMatch) {
		return "unmatched_binding"
	}
	if errors.Is(err, healthchecks.ErrAmbiguousBinding) {
		return "ambiguous_binding"
	}
	if errors.Is(err, gatus.ErrEndpointAmbiguous) {
		return "ambiguous_binding"
	}
	if errors.Is(err, docker.ErrAmbiguousContainer) {
		return "ambiguous_binding"
	}
	if errors.Is(err, beszel.ErrSystemAmbiguous) {
		return "ambiguous_binding"
	}
	if errors.Is(err, httpx.ErrRateLimitExceeded) {
		return "request_budget_exceeded"
	}
	if errors.Is(err, httpx.ErrConcurrencyLimitExceeded) {
		return "source_concurrency_limited"
	}
	if errors.Is(err, httpx.ErrRetryPolicyExhausted) {
		return "retry_exhausted"
	}
	if err == nil {
		return "upstream_error"
	}
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "authentication"),
		strings.Contains(message, " 401"), strings.Contains(message, " 403"):
		return "authentication_failed"
	case strings.Contains(message, "timeout"):
		return "timeout"
	default:
		return "upstream_error"
	}
}

func isMissingItem(item evidence.Item) bool {
	if item.Freshness == evidence.FreshnessMissing {
		return true
	}
	found, ok := item.Attributes["found"].(bool)
	return ok && !found
}

func markEmpty(outcome *evidence.SourceOutcome) {
	if outcome.Status == "ok" && outcome.Reason == "" && outcome.ItemCount == 0 {
		outcome.Reason = "empty_result"
	}
}

func markTruncated(outcome *evidence.SourceOutcome, upstream, local bool) {
	outcome.UpstreamTruncated = upstream
	outcome.LocalTruncated = local
	outcome.Truncated = upstream || local
	if outcome.Truncated {
		outcome.Complete = false
		if outcome.Reason == "" {
			outcome.Reason = "truncated"
		}
	}
}

// clearDiagnosticTruncation drops the truncation that a diagnostic read of one
// record causes. Do not use it for a read that can return a part of a response
// body: that cut is a real loss, and the doctor must report it.
func clearDiagnosticTruncation(outcome *evidence.SourceOutcome, itemCount int) {
	if outcome.Status != "ok" || outcome.Reason != "truncated" || itemCount == 0 {
		return
	}
	outcome.Reason = ""
	outcome.Complete = true
	outcome.Truncated = false
	outcome.LocalTruncated = false
	outcome.UpstreamTruncated = false
}

func markDiscarded(outcome *evidence.SourceOutcome, discarded int) {
	if discarded <= 0 {
		return
	}
	outcome.Discarded = discarded
	outcome.Complete = false
	outcome.Reason = "partial_invalid_records"
}

// windowIsHistorical reports that a snapshot-only source cannot answer a
// window that ends in the past.
func windowIsHistorical(end time.Time) bool {
	return end.Before(time.Now().UTC().Add(-30 * time.Second))
}

func unsupportedHistory(sourceName string, kind evidence.SourceKind) evidence.SourceOutcome {
	return evidence.SourceOutcome{
		SourceName: sourceName,
		Kind:       kind,
		Status:     "ok",
		Reason:     "unsupported_history",
		Complete:   false,
	}
}

// markSnapshotHistory marks a windowed read that served the current snapshot
// of the source. The coverage annotation reads the mark: the read does not
// enumerate the requested window, so the source dates of its records prove no
// part of it. A window that ends in the past keeps the unsupported_history
// reason.
func markSnapshotHistory(outcome *evidence.SourceOutcome, _, end time.Time) {
	outcome.SnapshotWindow = true
	if outcome.Status != "ok" {
		return
	}
	if end.Before(time.Now().UTC().Add(-30 * time.Second)) {
		outcome.Reason = "unsupported_history"
		outcome.Complete = false
	}
}

func normalizeOutcomes(sources []evidence.SourceOutcome) {
	for index := range sources {
		if sources[index].Reason != "" {
			continue
		}
		switch sources[index].Status {
		case "absent":
			sources[index].Reason = "no_binding"
			sources[index].Complete = true
		case "skipped":
			sources[index].Reason = "not_queried_by_tool"
			sources[index].Complete = true
		}
	}
}

func anySourceTruncated(sources []evidence.SourceOutcome) bool {
	for _, source := range sources {
		if source.Truncated {
			return true
		}
	}
	return false
}

// outcomeCoverage gives the overall state of a multi-source result.
// Absent and skipped sources are outside the request coverage.
func outcomeCoverage(sources []evidence.SourceOutcome) (complete, anyOK bool, configured int) {
	complete = true
	for _, source := range sources {
		switch source.Status {
		case "absent", "skipped":
			continue
		}
		configured++
		if source.Status == "ok" {
			anyOK = true
		}
		if !source.Complete {
			complete = false
		}
	}
	return complete, anyOK, configured
}

func coverageReason(configured int) string {
	if configured == 0 {
		return "no_bound_sources"
	}
	return ""
}

func auditStatus(complete, anyOK bool, configured int) string {
	switch {
	case complete:
		return "ok"
	case configured > 0 && !anyOK:
		return "error"
	default:
		return "partial"
	}
}

func filterCurrentSnapshots(items []evidence.Item, start, end time.Time) []evidence.Item {
	out := make([]evidence.Item, 0, len(items))
	for _, item := range items {
		if item.ObservedAt.Before(start) || item.ObservedAt.After(end.Add(30*time.Second)) {
			continue
		}
		item.WindowStart = utcTimePtr(start)
		item.WindowEnd = utcTimePtr(end)
		out = append(out, item)
	}
	return out
}

func utcTimePtr(t time.Time) *time.Time {
	t = t.UTC()
	return &t
}

func (a *App) parseWindow(startS, endS, durS string, def, max time.Duration) (time.Time, time.Time, error) {
	now := time.Now().UTC()
	var start, end time.Time
	if startS != "" && durS != "" {
		return time.Time{}, time.Time{}, fmt.Errorf("set only one of start or duration")
	}
	if endS != "" {
		t, err := time.Parse(time.RFC3339, endS)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid end: want RFC3339")
		}
		end = t.UTC()
	} else {
		end = now
	}
	switch {
	case startS != "":
		t, err := time.Parse(time.RFC3339, startS)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid start: want RFC3339")
		}
		start = t.UTC()
	case durS != "":
		d, err := time.ParseDuration(durS)
		if err != nil || d <= 0 {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid duration")
		}
		if d > max {
			return time.Time{}, time.Time{}, fmt.Errorf("duration exceeds max window %s", max)
		}
		start = end.Add(-d)
	default:
		start = end.Add(-def)
	}
	if !start.Before(end) {
		return time.Time{}, time.Time{}, fmt.Errorf("start must be before end")
	}
	if end.Sub(start) > max {
		return time.Time{}, time.Time{}, fmt.Errorf("window exceeds max %s", max)
	}
	// Allow the snapshot grace and ordinary clock skew. A window that starts
	// later cannot describe an incident that has already happened.
	if start.After(now.Add(30 * time.Second)) {
		return time.Time{}, time.Time{}, fmt.Errorf("window starts in the future")
	}
	return start, end, nil
}
