// Package healthchecks contains the read-only Management API v3 client.
package healthchecks

import (
	"cmp"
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
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// Client uses a read-only key in the header from the configuration.
type Client struct {
	HTTP     *httpx.LockedClient
	DestName string
	Headers  map[string]string // holds authentication. Do not log the values.
	Redact   *redaction.Engine
	Now      func() time.Time

	identityOnce sync.Once
	identityKey  []byte
}

// check holds only the Healthchecks fields used.
const (
	maxTransitionChecks = 32
	maxFlipsPerCheck    = 200
	maxHistoryWorkers   = 4
)

var transitionKeyRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)

type flip struct {
	Timestamp string `json:"timestamp"`
	Up        *int   `json:"up"`
}

type flipsResponse struct {
	Flips *[]flip `json:"flips"`
}

// TransitionResult gives dated state changes and coverage counters.
type TransitionResult struct {
	Items           []evidence.Item
	Truncated       bool
	Omitted         int
	MissingIdentity int
	Discarded       int
	Requests        int
	Failures        int
	// Unauthorized counts per-check history requests that failed with 401 or 403.
	Unauthorized int
	// Budget counts requests skipped by the shared per-source request limit.
	Budget int
	// Exhausted counts history requests that ended the source retry policy.
	Exhausted int
}

type check struct {
	Name      string `json:"name"`
	Slug      string `json:"slug"`
	Tags      string `json:"tags"`
	Grace     int    `json:"grace"`
	Status    string `json:"status"`
	LastPing  string `json:"last_ping"`
	NextPing  string `json:"next_ping"`
	UUID      string `json:"uuid"`       // present only with a read-write key
	UniqueKey string `json:"unique_key"` // present with a read-only key
	// The client omits ping_url, update_url, pause_url, and badge_url.
}

type listResponse struct {
	Checks *[]check `json:"checks"`
}

// Filter selects checks for a service.
type Filter struct {
	Name      string
	Tags      []string
	UUID      string
	UniqueKey string
	Status    string // optional status filter
}

// ErrNoMatch reports a configured binding that selected no check.
// The error does not include the identity value.
var ErrNoMatch = errors.New("healthchecks binding matched no check")

// ErrAmbiguousBinding reports a name or identity binding that selected more
// than one check. The error does not include an identity value.
var ErrAmbiguousBinding = errors.New("healthchecks binding matched more than one check")

// ErrStatusFilterNoMatch reports a valid identity whose current state does not
// match the configured status_filter.
var ErrStatusFilterNoMatch = errors.New("healthchecks status_filter matched no current state")

// FilterFromRef makes a filter from the configuration.
func FilterFromRef(ref *config.HealthchecksRef) Filter {
	if ref == nil {
		return Filter{}
	}
	return Filter{
		Name:      ref.CheckName,
		Tags:      ref.CheckTags,
		UUID:      ref.CheckUUID,
		UniqueKey: ref.CheckUniqueKey,
		Status:    ref.StatusFilter,
	}
}

func (f Filter) selects() bool {
	return f.Name != "" || f.UUID != "" || f.UniqueKey != "" || len(f.Tags) > 0 || f.Status != ""
}

// Snapshot gives one checks inventory and its collection times.
type Snapshot struct {
	checks      []check
	observedAt  time.Time
	retrievedAt time.Time
}

// Fetch reads the checks inventory once.
func (c *Client) Fetch(ctx context.Context) (Snapshot, error) {
	requestedAt := c.now()
	checks, observedAt, err := c.list(ctx, requestedAt)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{checks: checks, observedAt: observedAt, retrievedAt: c.now()}, nil
}

// Status gives the current state of the selected checks.
func (c *Client) Status(ctx context.Context, serviceID string, f Filter) ([]evidence.Item, error) {
	snapshot, err := c.Fetch(ctx)
	if err != nil {
		return nil, err
	}
	return c.StatusFrom(snapshot, serviceID, f)
}

// StatusFrom gives the current state from one collected snapshot.
func (c *Client) StatusFrom(snapshot Snapshot, serviceID string, f Filter) ([]evidence.Item, error) {
	matched, err := selectChecks(snapshot.checks, f)
	if err != nil {
		return nil, err
	}
	if f.Status != "" {
		filtered := matched[:0]
		for _, ch := range matched {
			if strings.EqualFold(strings.TrimSpace(ch.Status), f.Status) {
				filtered = append(filtered, ch)
			}
		}
		matched = filtered
		if len(matched) == 0 {
			return nil, ErrStatusFilterNoMatch
		}
	}
	out := make([]evidence.Item, 0, len(matched))
	for index, ch := range orderChecks(matched) {
		item := c.itemFrom(serviceID, ch, snapshot.observedAt, snapshot.retrievedAt)
		item.Order = index
		out = append(out, item)
	}
	return out, nil
}

// FailedInWindow gives checks with a current state of down, grace, or paused.
// The list route cannot prove a past incident or recovery.
func (c *Client) FailedInWindow(ctx context.Context, serviceID string, f Filter, start, end time.Time) ([]evidence.Item, error) {
	snapshot, err := c.Fetch(ctx)
	if err != nil {
		return nil, err
	}
	return c.FailedInWindowFrom(snapshot, serviceID, f, start, end)
}

// FailedInWindowFrom uses one collected snapshot.
func (c *Client) FailedInWindowFrom(snapshot Snapshot, serviceID string, f Filter, start, end time.Time) ([]evidence.Item, error) {
	var matched []check
	if serviceID != "" || f.selects() {
		var err error
		matched, err = selectChecks(snapshot.checks, f)
		if err != nil {
			return nil, err
		}
	} else {
		matched = snapshot.checks
	}
	// Allow collection time to be at most 30 seconds after the end time that the caller set before the request.
	// Do not use the current state as proof of a historical state.
	if snapshot.observedAt.Before(start) || snapshot.observedAt.After(end.Add(30*time.Second)) {
		return []evidence.Item{}, nil
	}
	var out []evidence.Item
	for index, ch := range orderChecks(matched) {
		st := strings.ToLower(strings.TrimSpace(ch.Status))
		interesting := st == "down" || st == "grace" || st == "paused"
		if !interesting {
			continue
		}
		item := c.itemFrom(serviceID, ch, snapshot.observedAt, snapshot.retrievedAt)
		item.Order = index
		item.WindowStart = timePtr(start)
		item.WindowEnd = timePtr(end)
		out = append(out, item)
	}
	return out, nil
}

func (c *Client) list(ctx context.Context, fallback time.Time) ([]check, time.Time, error) {
	if len(c.Headers) == 0 {
		return nil, time.Time{}, fmt.Errorf("healthchecks token not configured")
	}
	// Management API v3 gives access to the list at GET /api/v3/checks/.
	path := "/api/v3/checks/"
	// LockedClient.Get closes the body before it gives the response. The shared
	// per-source limiter admits only a real GET, so a warm cache hit and a
	// coalesced wait spend no slot.
	resp, body, err := c.HTTP.Get(ctx, c.DestName, path, c.Headers) //nolint:bodyclose
	if err != nil {
		return nil, time.Time{}, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, time.Time{}, fmt.Errorf("healthchecks authentication failed")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, time.Time{}, fmt.Errorf("healthchecks HTTP %d", resp.StatusCode)
	}
	observedAt := httpx.CollectionTime(resp, fallback)
	var lr listResponse
	if err := json.Unmarshal(body, &lr); err == nil && lr.Checks != nil {
		return *lr.Checks, observedAt, nil
	}
	// Some deployments give a JSON array without a wrapper.
	var arr []check
	if err := json.Unmarshal(body, &arr); err != nil || arr == nil {
		return nil, time.Time{}, fmt.Errorf("healthchecks decode: expected checks array")
	}
	return arr, observedAt, nil
}

// selectChecks applies the configured binding. A name, UUID, or unique key
// identifies one check, so more than one match fails closed. Tag-only bindings
// can deliberately aggregate several checks.
func selectChecks(checks []check, f Filter) ([]check, error) {
	if !f.selects() {
		return nil, nil
	}
	matched := filterChecks(checks, f)
	if len(matched) == 0 {
		return nil, ErrNoMatch
	}
	if f.Name != "" || f.UUID != "" || f.UniqueKey != "" {
		if len(matched) > 1 {
			return nil, ErrAmbiguousBinding
		}
	}
	return matched, nil
}

// filterChecks returns every check that satisfies each configured filter field.
func filterChecks(checks []check, f Filter) []check {
	var out []check
	for _, ch := range checks {
		if f.UUID != "" && !strings.EqualFold(ch.UUID, f.UUID) {
			continue
		}
		if f.UniqueKey != "" && !strings.EqualFold(ch.UniqueKey, f.UniqueKey) {
			continue
		}
		if f.Name != "" && !strings.EqualFold(ch.Name, f.Name) && !strings.EqualFold(ch.Slug, f.Name) {
			continue
		}
		if len(f.Tags) > 0 && !tagsMatch(ch.Tags, f.Tags) {
			continue
		}
		out = append(out, ch)
	}
	return out
}

func tagsMatch(tagStr string, want []string) bool {
	have := strings.Fields(tagStr)
	set := map[string]struct{}{}
	for _, t := range have {
		set[strings.ToLower(t)] = struct{}{}
	}
	for _, w := range want {
		if _, ok := set[strings.ToLower(w)]; !ok {
			return false
		}
	}
	return true
}

// Transitions reads dated up/down transitions for the selected checks.
// It keeps the service_status path as a current snapshot.
func (c *Client) Transitions(ctx context.Context, serviceID string, f Filter, start, end time.Time) (TransitionResult, error) {
	snapshot, err := c.Fetch(ctx)
	if err != nil {
		return TransitionResult{}, err
	}
	return c.TransitionsFrom(ctx, snapshot, serviceID, f, start, end)
}

// TransitionsFrom reads history from one collected checks inventory.
func (c *Client) TransitionsFrom(ctx context.Context, snapshot Snapshot, serviceID string, f Filter, start, end time.Time) (TransitionResult, error) {
	result := TransitionResult{}
	requestedAt := snapshot.retrievedAt
	checks := snapshot.checks
	var matched []check
	if serviceID != "" || f.selects() {
		var err error
		matched, err = selectChecks(checks, f)
		if err != nil {
			return result, err
		}
	} else {
		matched = checks
	}
	matched = orderChecks(matched)
	if len(matched) > maxTransitionChecks {
		result.Omitted = len(matched) - maxTransitionChecks
		result.Truncated = true
		matched = boundChecks(matched, maxTransitionChecks)
	}

	// The flips endpoint takes Unix seconds. The upstream bounds are exclusive:
	// start is newer than the value and end is older than the value. Widen each
	// bound by one second so the local inclusive filter sees every candidate,
	// including a flip exactly on a boundary or inside a sub-second bound.
	query := url.Values{}
	query.Set("start", strconv.FormatInt(start.UTC().Unix()-1, 10))
	query.Set("end", strconv.FormatInt(end.UTC().Unix()+1, 10))
	type historyJob struct {
		index int
		key   string
		ch    check
	}
	type historyResult struct {
		items        []evidence.Item
		requests     int
		failures     int
		unauthorized int
		discarded    int
		budget       int
		exhausted    int
		truncated    bool
	}
	history := make([]historyResult, len(matched))
	jobs := make(chan historyJob)
	var wg sync.WaitGroup
	workers := len(matched)
	if workers > maxHistoryWorkers {
		workers = maxHistoryWorkers
	}
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				entry := &history[job.index]
				path := "/api/v3/checks/" + url.PathEscape(job.key) + "/flips/?" + query.Encode()
				resp, body, err := c.HTTP.Get(ctx, c.DestName, path, c.Headers) //nolint:bodyclose
				entry.requests++
				if err != nil {
					entry.failures++
					if errors.Is(err, httpx.ErrRateLimitExceeded) {
						entry.budget++
					}
					if errors.Is(err, httpx.ErrRetryPolicyExhausted) {
						entry.exhausted++
					}
					continue
				}
				if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
					entry.unauthorized++
					continue
				}
				if resp.StatusCode != http.StatusOK {
					entry.failures++
					continue
				}
				flips, err := decodeFlips(body)
				if err != nil {
					entry.failures++
					continue
				}
				var parsed []struct {
					at time.Time
					up int
				}
				for _, flip := range flips {
					if flip.Up == nil || (*flip.Up != 0 && *flip.Up != 1) {
						entry.discarded++
						continue
					}
					at, ok := parseTS(flip.Timestamp)
					if !ok {
						entry.discarded++
						continue
					}
					if at.Before(start) || at.After(end) {
						continue
					}
					parsed = append(parsed, struct {
						at time.Time
						up int
					}{at, *flip.Up})
				}
				sort.SliceStable(parsed, func(i, j int) bool { return parsed[i].at.Before(parsed[j].at) })
				if len(parsed) > maxFlipsPerCheck {
					entry.truncated = true
					parsed = parsed[len(parsed)-maxFlipsPerCheck:]
				}
				for _, flip := range parsed {
					entry.items = append(entry.items, c.transitionItem(serviceID, job.ch, flip.at, flip.up, requestedAt, start, end))
				}
			}
		}()
	}
	for index, ch := range matched {
		key := strings.TrimSpace(ch.UniqueKey)
		if !transitionKeyRe.MatchString(key) {
			result.MissingIdentity++
			continue
		}
		jobs <- historyJob{index: index, key: key, ch: ch}
	}
	close(jobs)
	wg.Wait()
	for index := range history {
		entry := history[index]
		result.Requests += entry.requests
		result.Failures += entry.failures
		result.Unauthorized += entry.unauthorized
		result.Discarded += entry.discarded
		result.Budget += entry.budget
		result.Exhausted += entry.exhausted
		result.Truncated = result.Truncated || entry.truncated
		for _, item := range entry.items {
			item.Order = len(result.Items)
			result.Items = append(result.Items, item)
		}
	}
	// The last history response defines the retrieval time for every kept item.
	retrievedAt := c.now()
	for index := range result.Items {
		result.Items[index].RetrievedAt = retrievedAt
		result.Items[index].Freshness = evidence.ComputeFreshness(result.Items[index].ObservedAt, retrievedAt)
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if result.Requests > 0 && result.Failures+result.Unauthorized == result.Requests && len(result.Items) == 0 {
		if result.Unauthorized > 0 {
			return result, fmt.Errorf("healthchecks authentication failed")
		}
		// A refusal by the request budget is a local limit, not an upstream
		// fault. Keep the reason so the caller can report the budget.
		if result.Budget > 0 {
			return result, fmt.Errorf("healthchecks history requests refused by the request budget: %w", httpx.ErrRateLimitExceeded)
		}
		if result.Exhausted > 0 {
			return result, fmt.Errorf("healthchecks history requests failed: %w", httpx.ErrRetryPolicyExhausted)
		}
		return result, fmt.Errorf("healthchecks history requests failed")
	}
	return result, nil
}

func decodeFlips(body []byte) ([]flip, error) {
	var arr []flip
	if err := json.Unmarshal(body, &arr); err == nil && arr != nil {
		return arr, nil
	}
	var wrapped flipsResponse
	if err := json.Unmarshal(body, &wrapped); err != nil || wrapped.Flips == nil {
		return nil, fmt.Errorf("healthchecks history decode: expected flips array")
	}
	return *wrapped.Flips, nil
}

func (c *Client) transitionItem(serviceID string, ch check, at time.Time, up int, retrievedAt, start, end time.Time) evidence.Item {
	state := "down"
	sev := evidence.SeverityError
	if up == 1 {
		state = "up"
		sev = evidence.SeverityInfo
	}
	name, nameRedactions, nameCut := redaction.ApplyAndTruncate(c.Redact, ch.Name, 256)
	slug, slugRedactions, slugCut := redaction.ApplyAndTruncate(c.Redact, ch.Slug, 256)
	sourceRef, sourceVerified := c.checkSourceID(ch)
	sourceID, sourceRedactions, sourceCut := redaction.ApplyAndTruncate(c.Redact, sourceRef, 256)
	rawSummary := fmt.Sprintf("healthchecks %q transitioned %s", ch.Name, state)
	sum, summaryRedactions, summaryCut := redaction.ApplyAndTruncate(c.Redact, rawSummary, 512)
	return evidence.Item{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   serviceID,
		Source:      evidence.SourceHealthchecks,
		SourceID:    sourceID,
		Kind:        evidence.KindCronCheck,
		ObservedAt:  at.UTC(),
		RetrievedAt: retrievedAt,
		WindowStart: timePtr(start),
		WindowEnd:   timePtr(end),
		Summary:     sum,
		Severity:    sev,
		Attributes: map[string]any{
			"name":       name,
			"slug":       slug,
			"transition": state,
			"current":    false,
		},
		Truncated:          nameCut || slugCut || sourceCut || summaryCut,
		RedactionsApplied:  nameRedactions + slugRedactions + sourceRedactions + summaryRedactions,
		Freshness:          evidence.ComputeFreshness(at, retrievedAt),
		IdentityUnverified: !sourceVerified,
	}
}

func (c *Client) itemFrom(serviceID string, ch check, observedAt, retrievedAt time.Time) evidence.Item {
	st, statusRedactions := c.Redact.ApplyLower(strings.TrimSpace(ch.Status))
	var sev evidence.Severity
	rawSummary := fmt.Sprintf("healthchecks %q status=%s", ch.Name, st)
	switch st {
	case "up":
		sev = evidence.SeverityInfo
	case "grace":
		sev = evidence.SeverityWarning
		rawSummary = fmt.Sprintf("healthchecks %q is in grace", ch.Name)
	case "down":
		sev = evidence.SeverityError
		rawSummary = fmt.Sprintf("healthchecks %q is down", ch.Name)
	case "paused", "new":
		sev = evidence.SeverityWarning
	default:
		sev = evidence.SeverityUnknown
	}

	name, nameRedactions, nameCut := redaction.ApplyAndTruncate(c.Redact, ch.Name, 256)
	slug, slugRedactions, slugCut := redaction.ApplyAndTruncate(c.Redact, ch.Slug, 256)
	status, statusCut := redaction.Truncate(st, 64)
	sourceRef, sourceVerified := c.checkSourceID(ch)
	sourceID, sourceRedactions, sourceCut := redaction.ApplyAndTruncate(c.Redact, sourceRef, 256)
	// The summary shows the status too.
	redactions := nameRedactions + slugRedactions + 2*statusRedactions + sourceRedactions
	truncated := nameCut || slugCut || statusCut || sourceCut
	attrs := map[string]any{
		"name":    name,
		"slug":    slug,
		"status":  status,
		"grace":   ch.Grace,
		"current": true,
	}
	if !sourceVerified {
		attrs["identity_unverified"] = true
	}
	if ch.Tags != "" {
		rawTags := strings.Fields(ch.Tags)
		tagCount := len(rawTags)
		if tagCount > 32 {
			tagCount = 32
			truncated = true
		}
		tags := make([]string, 0, tagCount)
		for _, tag := range rawTags[:tagCount] {
			clean, n, cut := redaction.ApplyAndTruncate(c.Redact, tag, 128)
			redactions += n
			truncated = truncated || cut
			tags = append(tags, clean)
		}
		attrs["tags"] = tags
	}
	// Do not give the UUID or ping URLs.

	if lp, ok := parseTS(ch.LastPing); ok {
		attrs["last_ping"] = lp.Format(time.RFC3339Nano)
	}
	if np, ok := parseTS(ch.NextPing); ok {
		attrs["next_ping"] = np.Format(time.RFC3339Nano)
	}

	sum, summaryRedactions, summaryCut := redaction.ApplyAndTruncate(c.Redact, rawSummary, 512)
	redactions += summaryRedactions
	truncated = truncated || summaryCut
	return evidence.Item{
		ID:                 evidence.NewOpaqueID("ev"),
		ServiceID:          serviceID,
		Source:             evidence.SourceHealthchecks,
		SourceID:           sourceID,
		Kind:               evidence.KindCronCheck,
		ObservedAt:         observedAt,
		RetrievedAt:        retrievedAt,
		Summary:            sum,
		Severity:           sev,
		Attributes:         attrs,
		Truncated:          truncated,
		RedactionsApplied:  redactions,
		Freshness:          evidence.ComputeFreshness(observedAt, retrievedAt),
		IdentityUnverified: !sourceVerified,
	}
}

// checkSourceID gives bounded process-local check provenance. A stable unique
// identity is preferred. A check without one is marked unverified.
func (c *Client) checkSourceID(ch check) (string, bool) {
	identity := strings.TrimSpace(ch.UniqueKey)
	verified := identity != ""
	if !verified {
		identity = strings.TrimSpace(ch.UUID)
		verified = identity != ""
	}
	if !verified {
		identity = strings.ToLower(strings.TrimSpace(ch.Slug)) + "|" + strings.ToLower(strings.TrimSpace(ch.Name))
	}
	c.identityOnce.Do(func() {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			key = []byte("homelab-evidence-healthchecks-check-identity")
		}
		c.identityKey = key
	})
	mac := hmac.New(sha256.New, c.identityKey)
	_, _ = mac.Write([]byte(identity))
	return "check_" + hex.EncodeToString(mac.Sum(nil)[:10]), verified
}

// orderChecks gives a copy of the checks in an order that does not depend on the
// upstream list or on the process-local identity key. The snapshot is shared, so
// this function does not change its input.
func orderChecks(checks []check) []check {
	ordered := slices.Clone(checks)
	slices.SortStableFunc(ordered, func(a, b check) int {
		return cmp.Or(
			strings.Compare(safeSourceID(a), safeSourceID(b)),
			strings.Compare(a.UniqueKey, b.UniqueKey),
			strings.Compare(a.UUID, b.UUID),
			strings.Compare(a.Name, b.Name),
		)
	})
	return ordered
}

// statusRank orders the current states for the check bound of a history read.
// A state that needs attention goes first, so the bound keeps it.
func statusRank(status string) int {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "down":
		return 0
	case "grace", "paused", "new":
		return 1
	case "up":
		return 3
	}
	return 2
}

// boundChecks keeps the checks with the worst current state when the selected
// checks exceed the bound. The kept checks return to the order of orderChecks.
func boundChecks(ordered []check, limit int) []check {
	if limit <= 0 || len(ordered) <= limit {
		return ordered
	}
	positions := make([]int, len(ordered))
	for index := range positions {
		positions[index] = index
	}
	sort.SliceStable(positions, func(i, j int) bool {
		left, right := statusRank(ordered[positions[i]].Status), statusRank(ordered[positions[j]].Status)
		if left != right {
			return left < right
		}
		return positions[i] < positions[j]
	})
	kept := append([]int(nil), positions[:limit]...)
	sort.Ints(kept)
	out := make([]check, 0, limit)
	for _, position := range kept {
		out = append(out, ordered[position])
	}
	return out
}

func safeSourceID(ch check) string {
	if ch.Slug != "" {
		return ch.Slug
	}
	if ch.Name != "" {
		return ch.Name
	}
	return "check"
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

func parseTS(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" || s == "null" {
		return time.Time{}, false
	}
	for _, f := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(f, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

func timePtr(t time.Time) *time.Time {
	t = t.UTC()
	return &t
}
