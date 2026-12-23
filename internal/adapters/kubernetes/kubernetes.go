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
	"slices"
	"sort"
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
	// replicaSetGetsMaxPerRead bounds the ReplicaSet reads of one read.
	replicaSetGetsMaxPerRead = 8
	messageMax               = 512
	reasonMax                = 128
	summaryMax               = 512
	defaultRetention         = time.Hour
	defaultMaxItems          = 200
	// restartWindow bounds the time after a container end that still counts as
	// a current restart. The default kubelet backoff reaches five minutes, so a
	// container that ended longer ago and does not wait again is at rest.
	restartWindow = 10 * time.Minute
)

// Binding gives the namespace allowlist and the read bounds of one binding.
type Binding struct {
	Namespaces     []string
	LabelSelector  string
	PageLimit      int
	RestartWarning int
	IncludeMessage bool
	EventRetention time.Duration
	// Workloads names the workload objects of the service as "Kind/name".
	Workloads []string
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
	// Unattributed counts the events in the window that the label selector
	// cannot link to the service.
	Unattributed int
	// OtherObjects counts the events of an object that cannot name a pod of
	// the service.
	OtherObjects int
	// ReplicaSetForbidden counts the ReplicaSet get requests that returned
	// HTTP 403.
	ReplicaSetForbidden int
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

type requestBudget struct {
	used int
	// replicaSetGets counts the ReplicaSet reads of one read. It has its own
	// bound, so the optional lookup cannot stop a page walk.
	replicaSetGets int
}

type listOutcome struct {
	items                []evidence.Item
	discarded            int
	unknownTime          int
	unattributed         int
	otherObjects         int
	replicaSetForbidden  int
	paginationUnverified bool
	partial              bool
}

type recordOutcome int

const (
	recordOK recordOutcome = iota
	recordDiscard
	recordUnknownTime
	recordOutside
	// recordSpan is a repeated event without a dated occurrence in the window.
	recordSpan
	// recordUnattributed is an event that can name a deleted pod of the
	// service.
	recordUnattributed
	// recordOtherObject is an event of an object that cannot name a pod of the
	// service.
	recordOtherObject
)

// itemBuilder makes one item. collected is the time of the upstream response,
// and retrieved is the time of the current read.
type itemBuilder func(raw json.RawMessage, collected, retrieved time.Time) (evidence.Item, recordOutcome)

func pathFor(namespace, resource string) string {
	return "/api/v1/namespaces/" + url.PathEscape(namespace) + "/" + resource
}

// list reads one namespace list with its page walk and one restart on HTTP 410.
// Only the pod list uses the label selector: an event does not have the labels
// of its pod. A pod holds environment values, so its body stays out of the
// response cache.
func (c *Client) list(ctx context.Context, namespace, resource string, binding Binding, budget *requestBudget, build itemBuilder) (listOutcome, error) {
	var out listOutcome
	selector := ""
	if resource == "pods" {
		selector = binding.LabelSelector
		ctx = httpx.WithoutStore(ctx)
	}
	limit := pageLimit(binding)
	base := pathFor(namespace, resource)

	for attempt := 0; attempt < 2; attempt++ {
		var items []evidence.Item
		discarded, unknownTime, unattributed, otherObjects, span := 0, 0, 0, 0, false
		continueToken := ""
		pages := 0
		restart := false

		for {
			if pages >= pagesMaxPerList && continueToken != "" {
				out.paginationUnverified = true
				out.partial = true
				break
			}
			if budget.used >= requestsMaxPerRead {
				out.paginationUnverified = true
				out.partial = true
				break
			}
			query := url.Values{}
			query.Set("limit", strconv.Itoa(limit))
			if selector != "" {
				query.Set("labelSelector", selector)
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
					case pages == 0:
						return out, err
					default:
						out.partial = true
					}
				} else if pages == 0 {
					return out, err
				} else {
					out.partial = true
				}
				break
			}
			env, raws, err := decodeList(body)
			if err != nil {
				if pages == 0 {
					return out, fmt.Errorf("kubernetes %s list: %w", resource, err)
				}
				out.partial = true
				break
			}
			pages++
			retrieved := c.now()
			for _, raw := range raws {
				item, status := build(raw, collected, retrieved)
				switch status {
				case recordOK:
					items = append(items, item)
				case recordDiscard:
					discarded++
				case recordUnknownTime:
					unknownTime++
				case recordSpan:
					span = true
				case recordUnattributed:
					unattributed++
				case recordOtherObject:
					otherObjects++
				}
			}
			if env.Metadata.Continue == "" {
				break
			}
			continueToken = env.Metadata.Continue
		}

		if restart {
			continue
		}
		out.items = items
		out.discarded = discarded
		out.unknownTime = unknownTime
		out.unattributed = unattributed
		out.otherObjects = otherObjects
		out.partial = out.partial || span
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
	result, err := c.eachNamespace(binding, func(namespace string, budget *requestBudget) (listOutcome, error) {
		return c.list(ctx, namespace, "pods", binding, budget, func(raw json.RawMessage, collected, retrieved time.Time) (evidence.Item, recordOutcome) {
			item, ok := c.podItem(raw, serviceID, namespace, collected, retrieved, binding.RestartWarning)
			if !ok {
				return evidence.Item{}, recordDiscard
			}
			return item, recordOK
		})
	})
	if err != nil {
		return Result{}, err
	}
	kept, truncated := capPods(result.Items, max)
	result.Truncated = truncated
	result.Items = kept
	return result, nil
}

// podPriority orders the pods of one snapshot for the item bound. A pod that is
// not healthy comes first. Every pod of one response carries the same read
// time, so a cut by time alone keeps the last record of the list.
func podPriority(severity evidence.Severity) int {
	switch severity {
	case evidence.SeverityCritical, evidence.SeverityError:
		return 0
	case evidence.SeverityWarning:
		return 1
	case evidence.SeverityInfo:
		return 3
	}
	return 2
}

// capPods keeps the pods of the first priority classes when a bound cuts a
// snapshot. The newest pod wins inside one class. The kept pods keep the order
// of the lists.
func capPods(items []evidence.Item, limit int) ([]evidence.Item, bool) {
	if limit <= 0 || len(items) <= limit {
		return items, false
	}
	order := make([]int, len(items))
	for index := range order {
		order[index] = index
	}
	sort.SliceStable(order, func(i, j int) bool {
		first, second := podPriority(items[order[i]].Severity), podPriority(items[order[j]].Severity)
		if first != second {
			return first < second
		}
		if !items[order[i]].ObservedAt.Equal(items[order[j]].ObservedAt) {
			return items[order[i]].ObservedAt.After(items[order[j]].ObservedAt)
		}
		return order[i] > order[j]
	})
	keptIndex := order[:limit]
	slices.Sort(keptIndex)
	kept := make([]evidence.Item, 0, limit)
	for _, index := range keptIndex {
		kept = append(kept, items[index])
	}
	return kept, true
}

// eachNamespace runs one read for each allowlisted namespace with one shared
// request budget. A failed namespace keeps the items of the other namespaces.
func (c *Client) eachNamespace(binding Binding, read func(namespace string, budget *requestBudget) (listOutcome, error)) (Result, error) {
	budget := &requestBudget{}
	var result Result
	var firstErr error
	readable := 0
	for _, namespace := range binding.Namespaces {
		outcome, err := read(namespace, budget)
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
		result.Unattributed += outcome.unattributed
		result.OtherObjects += outcome.otherObjects
		result.ReplicaSetForbidden += outcome.replicaSetForbidden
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
	restarting := restarts > 0 && restartingNow(pod.Status.ContainerStatuses, ready, collected)
	failure := failureOf(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses)
	terminating := pod.Metadata.DeletionTimestamp != nil && *pod.Metadata.DeletionTimestamp != ""
	containerCount := len(pod.Status.ContainerStatuses)
	attrs := map[string]any{
		"state":               state,
		"ready":               ready,
		"restart_count":       restarts,
		"restarting":          restarting,
		"container_count":     containerCount,
		"terminating":         terminating,
		"labels_dropped":      len(pod.Metadata.Labels),
		"annotations_dropped": len(pod.Metadata.Annotations),
	}
	if failure.terminated != nil {
		attrs["exit_code"] = failure.terminated.ExitCode
		if failure.terminated.Reason != "" {
			reason := closedReason(failure.terminated.Reason, terminationReasons)
			if failure.restarts > 0 {
				attrs["restart_reason"] = reason
			} else {
				attrs["termination_reason"] = reason
			}
		}
	}
	if failure.waiting != "" {
		attrs["waiting_reason"] = closedReason(failure.waiting, waitingReasons)
	}
	if failure.init {
		attrs["init_container"] = true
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

// restartingNow reports a restart in progress. A ready pod serves traffic, so a
// restart of the past is not current. A container that waits for a start is in
// a restart. Otherwise the last termination time decides, and an unknown time
// keeps the claim.
func restartingNow(statuses []containerStatus, ready bool, collected time.Time) bool {
	if ready {
		return false
	}
	for _, status := range statuses {
		if status.RestartCount == 0 {
			continue
		}
		if status.State.Waiting != nil {
			return true
		}
		terminated := status.lastTermination()
		if terminated == nil {
			continue
		}
		finished, known := parseSourceTime(terminated.FinishedAt)
		if !known || !finished.Add(restartWindow).Before(collected) {
			return true
		}
	}
	return false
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
		InitContainerStatuses []containerStatus `json:"initContainerStatuses"`
		ContainerStatuses     []containerStatus `json:"containerStatuses"`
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
	Reason     string `json:"reason"`
	Message    string `json:"message"`
	ExitCode   int    `json:"exitCode"`
	FinishedAt string `json:"finishedAt"`
}

// containerFailure holds the state of the one container that explains the pod.
type containerFailure struct {
	waiting    string
	terminated *terminalReason
	init       bool
	// restarts is the restart count of that container. A termination without a
	// restart is not a restart reason.
	restarts int
}

// lastTermination gives the newest termination of a container.
func (s containerStatus) lastTermination() *terminalReason {
	if s.State.Terminated != nil {
		return s.State.Terminated
	}
	return s.LastState.Terminated
}

// failureOf selects one container, so the exit code and the reasons belong
// together. The order is: a nonzero exit code, a waiting container, and then a
// container that ended. The init containers come first, because the other
// containers wait for them. A completed init container explains nothing.
func failureOf(initContainers, containers []containerStatus) containerFailure {
	var best containerFailure
	bestRank := 0
	consider := func(status containerStatus, init bool) {
		current := containerFailure{terminated: status.lastTermination(), init: init, restarts: status.RestartCount}
		if status.State.Waiting != nil {
			current.waiting = status.State.Waiting.Reason
		}
		rank := 0
		switch {
		case current.terminated != nil && current.terminated.ExitCode != 0:
			rank = 3
		case current.waiting != "":
			rank = 2
		case current.terminated != nil && !init:
			rank = 1
		}
		if rank > bestRank {
			best, bestRank = current, rank
		}
	}
	for _, status := range initContainers {
		if done := status.State.Terminated; done == nil || done.ExitCode != 0 {
			consider(status, true)
		}
	}
	for _, status := range containers {
		consider(status, false)
	}
	return best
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
	effectiveRetention := binding.EventRetention
	if effectiveRetention <= 0 {
		effectiveRetention = defaultRetention
	}
	limited := start.Before(c.now().Add(-effectiveRetention))
	result, err := c.eachNamespace(binding, func(namespace string, budget *requestBudget) (listOutcome, error) {
		var scope *eventScope
		var pods listOutcome
		if binding.LabelSelector != "" {
			var err error
			if scope, pods, err = c.selectedObjects(ctx, namespace, binding, budget); err != nil {
				return listOutcome{}, err
			}
		}
		events, err := c.list(ctx, namespace, "events", binding, budget, func(raw json.RawMessage, _, retrieved time.Time) (evidence.Item, recordOutcome) {
			return c.eventItem(raw, serviceID, namespace, binding, scope, start, end, retrieved)
		})
		events.discarded += pods.discarded
		events.partial = events.partial || pods.partial
		events.paginationUnverified = events.paginationUnverified || pods.paginationUnverified
		events.replicaSetForbidden += pods.replicaSetForbidden
		return events, err
	})
	if err != nil {
		return Result{}, err
	}
	result.RetentionLimited = limited
	if result.UnknownTime > 0 {
		result.Partial = true
	}
	kept, truncated := evidence.KeepNewest(result.Items, c.limit())
	result.Truncated = truncated
	result.Items = kept
	return result, nil
}

// objectKey names one object of a namespace.
type objectKey struct{ kind, name string }

// objectKind gives the closed word of an object kind.
func objectKind(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

// workloadKinds are the object kinds that can hold a pod of the service. An
// event of one of these kinds can name the service without a current pod.
var workloadKinds = map[string]bool{
	"pod": true, "replicaset": true, "deployment": true, "statefulset": true,
	"daemonset": true, "job": true, "cronjob": true,
}

// topWorkloadKinds are the workload kinds that no other workload owns. An
// event of another object of one of these kinds belongs to another workload.
var topWorkloadKinds = map[string]bool{
	"deployment": true, "statefulset": true, "daemonset": true, "cronjob": true,
}

// eventVerdict states what one event tells about the service.
type eventVerdict int

const (
	// eventOfService is an object of the service.
	eventOfService eventVerdict = iota
	// eventOfOtherObject is an object that cannot name a pod of the service.
	eventOfOtherObject
	// eventUncertain is a pod or a workload object outside the scope.
	eventUncertain
)

// eventScope holds the objects of the service that an event can name.
type eventScope struct {
	objects map[objectKey]bool
	// statedWorkloads reports that the binding names the workload objects of
	// the service.
	statedWorkloads bool
	// resolutionIncomplete reports that the owner of a ReplicaSet of a selected
	// pod is unknown. The scope can then miss a workload.
	resolutionIncomplete bool
}

// classify gives the verdict of one event object.
func (s *eventScope) classify(kind, name string) eventVerdict {
	normalized := objectKind(kind)
	if s.objects[objectKey{normalized, name}] {
		return eventOfService
	}
	// A node holds no pod of the service, and no workload of the service is a
	// node.
	if normalized == "node" {
		return eventOfOtherObject
	}
	// A ReplicaSet or a Job outside the scope can be the child of a named
	// workload, and a pod can be a deleted pod of the service. The adapter does
	// not read the owner of an unknown ReplicaSet or Job, so these kinds stay
	// uncertain.
	if !s.statedWorkloads || s.resolutionIncomplete || !topWorkloadKinds[normalized] {
		return eventUncertain
	}
	return eventOfOtherObject
}

// objectNameMax is the length limit of a DNS subdomain, which is the name of a
// ReplicaSet.
const objectNameMax = 253

// namesOwnerOf reports that the scope holds the Deployment of a ReplicaSet. The
// Deployment controller names a ReplicaSet with the name of the Deployment, a
// hyphen, and a hash without a hyphen. It cuts the name of the Deployment to
// keep 253 characters, so the owner of a ReplicaSet with a name of that length
// stays unknown.
func (s *eventScope) namesOwnerOf(replicaSet string) bool {
	if len(replicaSet) >= objectNameMax {
		return false
	}
	cut := strings.LastIndex(replicaSet, "-")
	return cut > 0 && cut < len(replicaSet)-1 && s.objects[objectKey{"deployment", replicaSet[:cut]}]
}

// parseWorkload reads one "Kind/name" entry of the binding.
func parseWorkload(entry string) (objectKey, bool) {
	kind, name, found := strings.Cut(strings.TrimSpace(entry), "/")
	kind, name = objectKind(kind), strings.TrimSpace(name)
	if !found || name == "" || !workloadKinds[kind] || kind == "pod" {
		return objectKey{}, false
	}
	return objectKey{kind, name}, true
}

// selectedObjects gives the pods of the label selector, their direct owners,
// and the workload objects of the binding. An event names its object, but it
// does not have the labels of the object.
func (c *Client) selectedObjects(ctx context.Context, namespace string, binding Binding, budget *requestBudget) (*eventScope, listOutcome, error) {
	scope := &eventScope{objects: map[objectKey]bool{}}
	for _, entry := range binding.Workloads {
		if key, ok := parseWorkload(entry); ok {
			scope.objects[key] = true
			scope.statedWorkloads = true
		}
	}
	var replicaSets []string
	outcome, err := c.list(ctx, namespace, "pods", binding, budget, func(raw json.RawMessage, _, _ time.Time) (evidence.Item, recordOutcome) {
		var pod struct {
			Metadata struct {
				Name   string `json:"name"`
				Owners []struct {
					Kind string `json:"kind"`
					Name string `json:"name"`
				} `json:"ownerReferences"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal(raw, &pod); err != nil || pod.Metadata.Name == "" {
			return evidence.Item{}, recordDiscard
		}
		scope.objects[objectKey{"pod", pod.Metadata.Name}] = true
		for _, owner := range pod.Metadata.Owners {
			kind := objectKind(owner.Kind)
			if kind == "" || owner.Name == "" {
				continue
			}
			scope.objects[objectKey{kind, owner.Name}] = true
			if kind == "replicaset" {
				replicaSets = append(replicaSets, owner.Name)
			}
		}
		return evidence.Item{}, recordOutside
	})
	if err != nil {
		return scope, outcome, err
	}
	forbidden, unread := c.replicaSetOwners(ctx, namespace, replicaSets, budget, scope)
	outcome.replicaSetForbidden += forbidden
	scope.resolutionIncomplete = unread > 0
	return scope, outcome, nil
}

// replicaSetOwners reads each ReplicaSet that directly owns a selected pod, by
// name, and adds its owners. The count of these reads has a fixed bound. HTTP
// 403 stops the resolution and keeps the scope of the pods. The second value
// counts the ReplicaSets with an unknown owner. After HTTP 403, a ReplicaSet of
// a Deployment that the binding names does not count.
func (c *Client) replicaSetOwners(ctx context.Context, namespace string, names []string, budget *requestBudget, scope *eventScope) (forbidden, unread int) {
	sort.Strings(names)
	unique := names[:0]
	for index, name := range names {
		if index == 0 || name != names[index-1] {
			unique = append(unique, name)
		}
	}
	for index, name := range unique {
		if budget.replicaSetGets >= replicaSetGetsMaxPerRead {
			// The bound stops the reads. The scope can miss a workload.
			return forbidden, unread + len(unique) - index
		}
		budget.replicaSetGets++
		// The pod template of a ReplicaSet holds environment values, so the
		// body stays out of the source cache.
		path := "/apis/apps/v1/namespaces/" + url.PathEscape(namespace) + "/replicasets/" + url.PathEscape(name)
		body, _, err := c.get(httpx.WithoutStore(ctx), path)
		if err != nil {
			var se *httpStatusError
			if errors.As(err, &se) && se.code == http.StatusForbidden {
				for _, rest := range unique[index:] {
					if !scope.namesOwnerOf(rest) {
						unread++
					}
				}
				return 1, unread
			}
			unread++
			continue
		}
		var record struct {
			Metadata struct {
				Owners []struct {
					Kind string `json:"kind"`
					Name string `json:"name"`
				} `json:"ownerReferences"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal(body, &record); err != nil {
			unread++
			continue
		}
		for _, owner := range record.Metadata.Owners {
			if kind := objectKind(owner.Kind); kind != "" && owner.Name != "" {
				scope.objects[objectKey{kind, owner.Name}] = true
			}
		}
	}
	return forbidden, unread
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
		Count            int    `json:"count"`
		LastObservedTime string `json:"lastObservedTime"`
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

// timeField is one parsed time of an event record.
type timeField struct {
	name string
	at   time.Time
}

// firstTime gives the first field with a usable time.
func firstTime(fields ...[2]string) (timeField, bool) {
	for _, field := range fields {
		if at, ok := parseSourceTime(field[1]); ok {
			return timeField{name: field[0], at: at}, true
		}
	}
	return timeField{}, false
}

// eventItem builds the evidence of one event. A nil scope selects each object
// of the namespace.
func (c *Client) eventItem(raw json.RawMessage, serviceID, namespace string, binding Binding, scope *eventScope, start, end, retrievedAt time.Time) (evidence.Item, recordOutcome) {
	var event eventRecord
	if err := json.Unmarshal(raw, &event); err != nil {
		return evidence.Item{}, recordDiscard
	}
	if event.Metadata.Name == "" {
		return evidence.Item{}, recordDiscard
	}
	// eventTime is the first observation of a series. The last observation is in
	// the series.
	lastInSeries := ""
	if event.Series != nil {
		lastInSeries = event.Series.LastObservedTime
	}
	observed, known := firstTime([2]string{"series.lastObservedTime", lastInSeries}, [2]string{"eventTime", event.EventTime},
		[2]string{"lastTimestamp", event.LastTimestamp}, [2]string{"firstTimestamp", event.FirstTimestamp},
		[2]string{"creationTimestamp", event.Metadata.CreationTimestamp})
	if !known {
		return evidence.Item{}, recordUnknownTime
	}
	if observed.at.After(end) {
		// The last observation is after the window. The first one can be inside.
		first, ok := firstTime([2]string{"eventTime", event.EventTime}, [2]string{"firstTimestamp", event.FirstTimestamp})
		if !ok || first.at.After(end) {
			return evidence.Item{}, recordOutside
		}
		observed = first
		if first.at.Before(start) {
			return evidence.Item{}, recordSpan
		}
	}
	if observed.at.Before(start) {
		return evidence.Item{}, recordOutside
	}
	if scope != nil {
		switch scope.classify(event.InvolvedObject.Kind, event.InvolvedObject.Name) {
		case eventOfOtherObject:
			return evidence.Item{}, recordOtherObject
		case eventUncertain:
			return evidence.Item{}, recordUnattributed
		}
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
		"observed_at_field":    observed.name,
		"source_time_known":    true,
		"source_zone_known":    true,
		"involved_object_kind": involvedKind(event.InvolvedObject.Kind),
	}
	if stored, ok := parseSourceTime(event.Metadata.CreationTimestamp); ok {
		attrs["stored_at"] = stored.Format(time.RFC3339Nano)
	}
	switch {
	case event.Series != nil:
		attrs["count"] = event.Series.Count
	case event.Count == 0:
		// A record without a series and without a count is one occurrence.
		attrs["count"] = 1
	default:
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
		ObservedAt:        observed.at,
		RetrievedAt:       retrievedAt,
		Summary:           summary,
		Severity:          severity,
		Attributes:        attrs,
		Truncated:         truncated,
		RedactionsApplied: redactions,
		Freshness:         evidence.ComputeFreshness(observed.at, retrievedAt),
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
