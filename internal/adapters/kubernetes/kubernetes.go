// Package kubernetes reads pod state and core v1 events from a Kubernetes API.
// It reads only the namespaces, labels, and message field that the binding
// names. It never reads cluster-wide lists, secrets, logs, or exec routes.
package kubernetes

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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// Kind is the evidence source name and the configuration kind.
const Kind evidence.SourceKind = "kubernetes"

const (
	defaultPageLimit   = 200
	maxPageLimit       = 500
	pagesMaxPerList    = 10
	requestsMaxPerRead = 40
	messageMax         = 512
	reasonMax          = 128
	summaryMax         = 512
	defaultRetention   = time.Hour
	defaultMaxItems    = 200
)

// Binding gives the namespace allowlist and the read bounds of one binding.
type Binding struct {
	Namespaces     []string
	LabelSelector  string
	PageLimit      int
	RestartWarning int
	IncludeMessage bool
	EventRetention time.Duration
}

// Result holds the items and the loss flags of one read.
type Result struct {
	Items                []evidence.Item
	Partial              bool
	Truncated            bool
	PaginationUnverified bool
	Forbidden            int
	Discarded            int
	UnknownTime          int
	RetentionLimited     bool
}

// Client reads one Kubernetes API through the shared HTTP client.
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

type httpStatusError struct {
	code int
	msg  string
}

func (e *httpStatusError) Error() string { return e.msg }

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

func (c *Client) limit() int {
	if c.MaxItems > 0 {
		return c.MaxItems
	}
	return defaultMaxItems
}

func pageLimit(binding Binding) int {
	if binding.PageLimit <= 0 {
		return defaultPageLimit
	}
	if binding.PageLimit > maxPageLimit {
		return maxPageLimit
	}
	return binding.PageLimit
}

// get reads one list route and gives the body with the collection time.
func (c *Client) get(ctx context.Context, path string) ([]byte, time.Time, error) {
	if c.HTTP == nil {
		return nil, time.Time{}, errors.New("kubernetes HTTP client is nil")
	}
	resp, body, err := c.HTTP.Get(ctx, c.DestName, path, c.Headers) //nolint:bodyclose // the client closes the body
	if err != nil {
		return nil, time.Time{}, err
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return nil, time.Time{}, &httpStatusError{code: resp.StatusCode, msg: "kubernetes authentication failed with HTTP 401"}
	case http.StatusForbidden:
		return nil, time.Time{}, &httpStatusError{code: resp.StatusCode, msg: "kubernetes authentication failed with HTTP 403"}
	case http.StatusGone:
		return nil, time.Time{}, &httpStatusError{code: resp.StatusCode, msg: "kubernetes list continue token expired with HTTP 410"}
	default:
		return nil, time.Time{}, &httpStatusError{code: resp.StatusCode, msg: fmt.Sprintf("kubernetes list returned HTTP %d", resp.StatusCode)}
	}
	return body, httpx.CollectionTime(resp, c.now()), nil
}

func (c *Client) keyedID(prefix, namespace, name string) string {
	c.keyOnce.Do(func() {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			sum := sha256.Sum256([]byte(fmt.Sprintf("%p/%d", c, c.now().UnixNano())))
			key = sum[:]
		}
		c.key = key
	})
	mac := hmac.New(sha256.New, c.key)
	_, _ = mac.Write([]byte("kubernetes\x00" + namespace + "\x00" + name))
	return prefix + "_" + hex.EncodeToString(mac.Sum(nil))[:20]
}

type listEnvelope struct {
	Metadata struct {
		Continue string `json:"continue"`
	} `json:"metadata"`
	Items json.RawMessage `json:"items"`
}

func decodeList(body []byte) (listEnvelope, []json.RawMessage, error) {
	var env listEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return listEnvelope{}, nil, fmt.Errorf("invalid list document: %w", err)
	}
	raw := strings.TrimSpace(string(env.Items))
	if raw == "" || raw == "null" || !strings.HasPrefix(raw, "[") {
		return listEnvelope{}, nil, errors.New("list document has no item array")
	}
	var items []json.RawMessage
	if err := json.Unmarshal(env.Items, &items); err != nil {
		return listEnvelope{}, nil, fmt.Errorf("invalid item array: %w", err)
	}
	return env, items, nil
}

type requestBudget struct{ used int }

type listOutcome struct {
	items                []evidence.Item
	discarded            int
	unknownTime          int
	paginationUnverified bool
	partial              bool
	forbidden            bool
}

type recordOutcome int

const (
	recordOK recordOutcome = iota
	recordDiscard
	recordUnknownTime
	recordOutside
)

type itemBuilder func(raw json.RawMessage, namespace string, collected time.Time) (evidence.Item, recordOutcome)

func pathFor(namespace, resource string) string {
	return "/api/v1/namespaces/" + url.PathEscape(namespace) + "/" + resource
}

// list reads one namespace list with its page walk and one restart on HTTP 410.
func (c *Client) list(ctx context.Context, namespace, resource string, binding Binding, budget *requestBudget, build itemBuilder) (listOutcome, error) {
	var out listOutcome
	limit := pageLimit(binding)
	base := pathFor(namespace, resource)

	for attempt := 0; attempt < 2; attempt++ {
		var items []evidence.Item
		discarded, unknownTime := 0, 0
		continueToken := ""
		pages := 0
		restart := false
		final := false

		for {
			if pages >= pagesMaxPerList && continueToken != "" {
				out.paginationUnverified = true
				out.partial = true
				final = true
				break
			}
			if budget.used >= requestsMaxPerRead {
				out.paginationUnverified = true
				out.partial = true
				final = true
				break
			}
			query := url.Values{}
			query.Set("limit", strconv.Itoa(limit))
			if binding.LabelSelector != "" {
				query.Set("labelSelector", binding.LabelSelector)
			}
			if continueToken != "" {
				query.Set("continue", continueToken)
			}
			path := base + "?" + query.Encode()
			budget.used++
			body, collected, err := c.get(ctx, path)
			if err != nil {
				var se *httpStatusError
				if errors.As(err, &se) {
					switch {
					case se.code == http.StatusUnauthorized:
						return out, err
					case se.code == http.StatusGone && continueToken != "" && attempt == 0:
						restart = true
					case se.code == http.StatusGone && continueToken != "":
						out.paginationUnverified = true
						out.partial = true
						final = true
					case se.code == http.StatusForbidden && pages == 0:
						out.forbidden = true
						return out, err
					case pages == 0:
						return out, err
					default:
						out.partial = true
						final = true
					}
				} else if pages == 0 {
					return out, err
				} else {
					out.partial = true
					final = true
				}
				break
			}
			env, raws, err := decodeList(body)
			if err != nil {
				if pages == 0 {
					return out, fmt.Errorf("kubernetes %s list: %w", resource, err)
				}
				out.partial = true
				final = true
				break
			}
			pages++
			for _, raw := range raws {
				item, status := build(raw, namespace, collected)
				switch status {
				case recordOK:
					items = append(items, item)
				case recordDiscard:
					discarded++
				case recordUnknownTime:
					unknownTime++
				}
			}
			if env.Metadata.Continue == "" {
				final = true
				break
			}
			continueToken = env.Metadata.Continue
		}

		if restart {
			continue
		}
		if final || len(items) > 0 || discarded > 0 || unknownTime > 0 {
			out.items = items
			out.discarded = discarded
			out.unknownTime = unknownTime
		}
		break
	}
	return out, nil
}

// Snapshot reads the pod lists of the allowlisted namespaces.
func (c *Client) Snapshot(ctx context.Context, serviceID string, binding Binding, max int) (Result, error) {
	if len(binding.Namespaces) == 0 {
		return Result{}, errors.New("kubernetes binding has no namespace")
	}
	if max <= 0 {
		max = c.limit()
	}
	retrievedAt := c.now()
	budget := &requestBudget{}
	var result Result
	var firstErr error
	readable := 0

	for _, namespace := range binding.Namespaces {
		ns := namespace
		build := func(raw json.RawMessage, namespace string, collected time.Time) (evidence.Item, recordOutcome) {
			item, ok := c.podItem(raw, serviceID, namespace, collected, retrievedAt, binding.RestartWarning)
			if !ok {
				return evidence.Item{}, recordDiscard
			}
			return item, recordOK
		}
		outcome, err := c.list(ctx, ns, "pods", binding, budget, build)
		if err != nil {
			var se *httpStatusError
			if errors.As(err, &se) && se.code == http.StatusUnauthorized {
				return Result{}, err
			}
			isForbidden := errors.As(err, &se) && se.code == http.StatusForbidden
			if errors.Is(err, httpx.ErrRateLimitExceeded) || errors.Is(err, httpx.ErrConcurrencyLimitExceeded) || errors.Is(err, httpx.ErrRetryPolicyExhausted) {
				if readable == 0 {
					return Result{}, err
				}
				result.Partial = true
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			if isForbidden {
				result.Forbidden++
				result.Partial = true
			} else if readable > 0 || len(binding.Namespaces) > 1 {
				result.Partial = true
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		readable++
		result.Items = append(result.Items, outcome.items...)
		result.Discarded += outcome.discarded
		result.UnknownTime += outcome.unknownTime
		result.Partial = result.Partial || outcome.partial
		result.PaginationUnverified = result.PaginationUnverified || outcome.paginationUnverified
	}
	if readable == 0 {
		if firstErr != nil {
			return Result{}, firstErr
		}
		return Result{}, errors.New("kubernetes read no namespace")
	}
	for index := range result.Items {
		result.Items[index].Order = index
	}
	kept, truncated := evidence.KeepNewest(result.Items, max)
	result.Truncated = truncated
	result.Items = kept
	return result, nil
}

func (c *Client) podItem(raw json.RawMessage, serviceID, namespace string, collected, retrievedAt time.Time, restartWarning int) (evidence.Item, bool) {
	var pod podRecord
	if err := json.Unmarshal(raw, &pod); err != nil {
		return evidence.Item{}, false
	}
	if pod.Metadata.Name == "" {
		return evidence.Item{}, false
	}
	phase := pod.Status.Phase
	state := "unknown"
	switch phase {
	case "Pending":
		state = "pending"
	case "Running":
		state = "running"
	case "Succeeded":
		state = "succeeded"
	case "Failed":
		state = "failed"
	}
	ready := false
	foundReady := false
	for _, condition := range pod.Status.Conditions {
		if condition.Type == "Ready" {
			foundReady = true
			ready = condition.Status == "True"
		}
	}
	if !foundReady {
		ready = len(pod.Status.ContainerStatuses) > 0
		for _, status := range pod.Status.ContainerStatuses {
			if !status.Ready {
				ready = false
			}
		}
	}
	restarts := 0
	for _, status := range pod.Status.ContainerStatuses {
		restarts += status.RestartCount
	}
	waitingReason := ""
	restartReason := ""
	exitCode := 0
	haveExitCode := false
	for _, status := range pod.Status.ContainerStatuses {
		if waitingReason == "" && status.State.Waiting != nil && status.State.Waiting.Reason != "" {
			waitingReason = closedReason(status.State.Waiting.Reason, waitingReasons)
		}
		terminated := status.LastState.Terminated
		if terminated == nil {
			terminated = status.State.Terminated
		}
		if terminated != nil {
			if restartReason == "" && terminated.Reason != "" {
				restartReason = closedReason(terminated.Reason, terminationReasons)
			}
			if !haveExitCode {
				exitCode = terminated.ExitCode
				haveExitCode = true
			}
		}
	}
	terminating := pod.Metadata.DeletionTimestamp != nil && *pod.Metadata.DeletionTimestamp != ""
	containerCount := len(pod.Status.ContainerStatuses)
	attrs := map[string]any{
		"state":               state,
		"ready":               ready,
		"restart_count":       restarts,
		"restarting":          restarts > 0,
		"container_count":     containerCount,
		"terminating":         terminating,
		"labels_dropped":      len(pod.Metadata.Labels),
		"annotations_dropped": len(pod.Metadata.Annotations),
	}
	if restartReason != "" {
		attrs["restart_reason"] = restartReason
	}
	if waitingReason != "" {
		attrs["waiting_reason"] = waitingReason
	}
	if haveExitCode {
		attrs["exit_code"] = exitCode
	}
	summary := fmt.Sprintf("kubernetes pod %s ready=%t restarts=%d containers=%d", state, ready, restarts, containerCount)
	if terminating {
		summary += " terminating=true"
	}
	summary, _ = redaction.Truncate(summary, summaryMax)
	return evidence.Item{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   serviceID,
		Source:      Kind,
		SourceID:    c.keyedID("pod", namespace, pod.Metadata.Name),
		Kind:        evidence.KindResourceState,
		ObservedAt:  collected,
		RetrievedAt: retrievedAt,
		Summary:     summary,
		Severity:    podSeverity(phase, ready, restarts, restartWarning),
		Attributes:  attrs,
		Freshness:   evidence.ComputeFreshness(collected, retrievedAt),
		Untrusted:   true,
	}, true
}

type podRecord struct {
	Metadata struct {
		Name              string            `json:"name"`
		Namespace         string            `json:"namespace"`
		UID               string            `json:"uid"`
		CreationTimestamp string            `json:"creationTimestamp"`
		DeletionTimestamp *string           `json:"deletionTimestamp"`
		Labels            map[string]string `json:"labels"`
		Annotations       map[string]string `json:"annotations"`
	} `json:"metadata"`
	Status struct {
		Phase      string `json:"phase"`
		Conditions []struct {
			Type   string `json:"type"`
			Status string `json:"status"`
		} `json:"conditions"`
		ContainerStatuses []containerStatus `json:"containerStatuses"`
	} `json:"status"`
}

type containerStatus struct {
	Name         string `json:"name"`
	Ready        bool   `json:"ready"`
	RestartCount int    `json:"restartCount"`
	State        struct {
		Waiting    *terminalReason `json:"waiting"`
		Terminated *terminalReason `json:"terminated"`
	} `json:"state"`
	LastState struct {
		Terminated *terminalReason `json:"terminated"`
	} `json:"lastState"`
}

type terminalReason struct {
	Reason   string `json:"reason"`
	Message  string `json:"message"`
	ExitCode int    `json:"exitCode"`
}

var waitingReasons = map[string]bool{
	"containercreating": true, "crashloopbackoff": true, "imagepullbackoff": true,
	"errimagepull": true, "createcontainerconfigerror": true,
	"createcontainererror": true, "invalidimagename": true, "runcontainererror": true,
	"podinitializing": true, "terminating": true,
}

var terminationReasons = map[string]bool{
	"completed": true, "oomkilled": true, "error": true, "containercannotrun": true,
	"starterror": true, "deadlineexceeded": true, "evicted": true, "nodelost": true,
	"shutdown": true, "terminated": true, "containerstatusunknown": true, "failed": true,
}

func closedReason(raw string, known map[string]bool) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	if known[value] {
		return value
	}
	return "unknown"
}

func podSeverity(phase string, ready bool, restarts, restartWarning int) evidence.Severity {
	switch phase {
	case "Failed":
		return evidence.SeverityError
	case "Pending":
		return evidence.SeverityWarning
	case "Running":
		if !ready {
			return evidence.SeverityWarning
		}
		if restartWarning > 0 && restarts >= restartWarning {
			return evidence.SeverityWarning
		}
		return evidence.SeverityInfo
	case "Succeeded":
		return evidence.SeverityInfo
	default:
		return evidence.SeverityUnknown
	}
}

// Window reads the core v1 event lists of the allowlisted namespaces.
func (c *Client) Window(ctx context.Context, serviceID string, binding Binding, start, end time.Time) (Result, error) {
	if len(binding.Namespaces) == 0 {
		return Result{}, errors.New("kubernetes binding has no namespace")
	}
	retrievedAt := c.now()
	effectiveRetention := binding.EventRetention
	if effectiveRetention <= 0 {
		effectiveRetention = defaultRetention
	}
	budget := &requestBudget{}
	var result Result
	var firstErr error
	readable := 0

	for _, namespace := range binding.Namespaces {
		ns := namespace
		build := func(raw json.RawMessage, namespace string, collected time.Time) (evidence.Item, recordOutcome) {
			item, status := c.eventItem(raw, serviceID, namespace, binding, start, end, retrievedAt)
			return item, status
		}
		outcome, err := c.list(ctx, ns, "events", binding, budget, build)
		if err != nil {
			var se *httpStatusError
			if errors.As(err, &se) && se.code == http.StatusUnauthorized {
				return Result{}, err
			}
			isForbidden := errors.As(err, &se) && se.code == http.StatusForbidden
			if errors.Is(err, httpx.ErrRateLimitExceeded) || errors.Is(err, httpx.ErrConcurrencyLimitExceeded) || errors.Is(err, httpx.ErrRetryPolicyExhausted) {
				if readable == 0 {
					return Result{}, err
				}
				result.Partial = true
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			if isForbidden {
				result.Forbidden++
				result.Partial = true
			} else if readable > 0 || len(binding.Namespaces) > 1 {
				result.Partial = true
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		readable++
		result.Items = append(result.Items, outcome.items...)
		result.Discarded += outcome.discarded
		result.UnknownTime += outcome.unknownTime
		result.Partial = result.Partial || outcome.partial
		result.PaginationUnverified = result.PaginationUnverified || outcome.paginationUnverified
	}
	if readable == 0 {
		if firstErr != nil {
			return Result{}, firstErr
		}
		return Result{}, errors.New("kubernetes read no namespace")
	}
	result.RetentionLimited = start.Before(retrievedAt.Add(-effectiveRetention))
	if result.UnknownTime > 0 {
		result.Partial = true
	}
	for index := range result.Items {
		result.Items[index].Order = index
	}
	kept, truncated := evidence.KeepNewest(result.Items, c.limit())
	result.Truncated = truncated
	result.Items = kept
	return result, nil
}

type eventRecord struct {
	Metadata struct {
		Name              string `json:"name"`
		Namespace         string `json:"namespace"`
		UID               string `json:"uid"`
		CreationTimestamp string `json:"creationTimestamp"`
	} `json:"metadata"`
	InvolvedObject struct {
		Kind      string `json:"kind"`
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
	} `json:"involvedObject"`
	Reason         string `json:"reason"`
	Message        string `json:"message"`
	Type           string `json:"type"`
	Count          int    `json:"count"`
	EventTime      string `json:"eventTime"`
	LastTimestamp  string `json:"lastTimestamp"`
	FirstTimestamp string `json:"firstTimestamp"`
	Series         *struct {
		Count int `json:"count"`
	} `json:"series"`
}

func parseSourceTime(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false
	}
	return parsed.UTC(), true
}

func (c *Client) eventItem(raw json.RawMessage, serviceID, namespace string, binding Binding, start, end, retrievedAt time.Time) (evidence.Item, recordOutcome) {
	var event eventRecord
	if err := json.Unmarshal(raw, &event); err != nil {
		return evidence.Item{}, recordDiscard
	}
	if event.Metadata.Name == "" {
		return evidence.Item{}, recordDiscard
	}
	var observed time.Time
	field := ""
	candidates := []struct {
		name string
		raw  string
	}{
		{"eventTime", event.EventTime},
		{"lastTimestamp", event.LastTimestamp},
		{"firstTimestamp", event.FirstTimestamp},
		{"creationTimestamp", event.Metadata.CreationTimestamp},
	}
	for _, candidate := range candidates {
		if parsed, ok := parseSourceTime(candidate.raw); ok {
			observed = parsed
			field = candidate.name
			break
		}
	}
	if field == "" {
		return evidence.Item{}, recordUnknownTime
	}
	if observed.Before(start) || observed.After(end) {
		return evidence.Item{}, recordOutside
	}
	eventType := "unknown"
	severity := evidence.SeverityUnknown
	switch {
	case strings.EqualFold(event.Type, "Warning"):
		eventType, severity = "warning", evidence.SeverityWarning
	case strings.EqualFold(event.Type, "Normal"):
		eventType, severity = "normal", evidence.SeverityInfo
	}
	reasonText := singleLine(event.Reason)
	if reasonText == "" {
		reasonText = "unknown"
	}
	reason, reasonRedactions, reasonCut := redaction.ApplyAndTruncate(c.Redact, reasonText, reasonMax)
	if reason == "" {
		reason = "unknown"
	}
	redactions := reasonRedactions
	truncated := reasonCut
	attrs := map[string]any{
		"event_type":           eventType,
		"reason":               reason,
		"observed_at_field":    field,
		"source_time_known":    true,
		"source_zone_known":    true,
		"involved_object_kind": involvedKind(event.InvolvedObject.Kind),
	}
	if stored, ok := parseSourceTime(event.Metadata.CreationTimestamp); ok {
		attrs["stored_at"] = stored.Format(time.RFC3339Nano)
	}
	if event.Series != nil {
		attrs["count"] = event.Series.Count
	} else {
		attrs["count"] = event.Count
	}
	if binding.IncludeMessage {
		message, messageRedactions, cut := redaction.ApplyAndTruncate(c.Redact, event.Message, messageMax)
		attrs["message"] = message
		redactions += messageRedactions
		truncated = truncated || cut
	} else {
		attrs["message_dropped"] = true
	}
	count, _ := attrs["count"].(int)
	summary := fmt.Sprintf("kubernetes event %s reason=%s count=%d", eventType, reason, count)
	summary, _ = redaction.Truncate(summary, summaryMax)
	return evidence.Item{
		ID:                evidence.NewOpaqueID("ev"),
		ServiceID:         serviceID,
		Source:            Kind,
		SourceID:          c.keyedID("event", namespace, event.Metadata.Name),
		Kind:              evidence.KindEvent,
		ObservedAt:        observed,
		RetrievedAt:       retrievedAt,
		Summary:           summary,
		Severity:          severity,
		Attributes:        attrs,
		Truncated:         truncated,
		RedactionsApplied: redactions,
		Freshness:         evidence.ComputeFreshness(observed, retrievedAt),
		Untrusted:         true,
	}, recordOK
}

func singleLine(text string) string {
	clean := redaction.SanitizeControl(text)
	return strings.Join(strings.Fields(clean), " ")
}

func involvedKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "pod":
		return "pod"
	case "node":
		return "node"
	case "deployment":
		return "deployment"
	case "replicaset":
		return "replicaset"
	case "statefulset":
		return "statefulset"
	case "daemonset":
		return "daemonset"
	case "job":
		return "job"
	case "cronjob":
		return "cronjob"
	case "service":
		return "service"
	default:
		return "other"
	}
}
