// Package proxmoxbackup contains the read-only Proxmox Backup Server adapter.
//
// The adapter reads one configured datastore through fixed GET routes. It
// never starts a task and never changes a datastore setting. Datastore state
// becomes a resource_state item. Backup, verification, and prune tasks become
// event items, and failed tasks become cron_check items.
package proxmoxbackup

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
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// Kind is the source kind of this adapter.
const Kind evidence.SourceKind = "proxmox_backup"

// Covered routes. Each route is a GET request with no body.
const (
	usagePath     = "/status/datastore-usage"
	datastorePath = "/admin/datastore"
)

const (
	defaultMaxItems = 200
	summaryMax      = 256
	// maxEpochSeconds is 9999-12-31T23:59:59Z. A larger time is outside the
	// RFC3339 year range and is never written as a date.
	maxEpochSeconds = 253402300799
	// minEpochSeconds is 1970-01-01T00:00:00Z.
	minEpochSeconds = 0
)

// Result is one read with its coverage counters.
type Result struct {
	Items []evidence.Item
	// Partial reports a source row that answers but is not healthy, or a
	// maintenance list that does not answer for the configured datastore.
	Partial bool
	// Discarded counts task records that the adapter cannot use.
	Discarded int
	// Truncated reports that the task bound dropped records.
	Truncated bool
	// RetentionLimited reports that a task read covers one bounded window only.
	RetentionLimited bool
	// WindowClamped reports that the configured task span shortened the window.
	WindowClamped bool
}

// Client reads one configured Proxmox Backup Server source.
type Client struct {
	HTTP     *httpx.LockedClient
	DestName string
	Headers  map[string]string
	Redact   *redaction.Engine
	Now      func() time.Time
	// MaxItems bounds the records of one read.
	MaxItems int

	keyOnce sync.Once
	key     []byte
}

// reasonError gives an explicit reason code for a failed read.
type reasonError struct {
	reason  string
	message string
}

func (e reasonError) Error() string  { return e.message }
func (e reasonError) Reason() string { return e.reason }

// usageRow holds the datastore usage fields that the adapter reads. Other
// fields, including gc-status and history, stay out.
type usageRow struct {
	Store             string `json:"store"`
	MountStatus       string `json:"mount-status"`
	Total             *int64 `json:"total"`
	Used              *int64 `json:"used"`
	Avail             *int64 `json:"avail"`
	BackendType       string `json:"backend-type"`
	EstimatedFullDate *int64 `json:"estimated-full-date"`
	Error             string `json:"error"`
}

// adminRow holds one datastore configuration row. Comment and other free text
// fields stay out.
type adminRow struct {
	Store       string  `json:"store"`
	Maintenance *string `json:"maintenance"`
}

// taskRow holds the task list fields that the adapter reads. The user, the
// worker id, and the raw error message stay out. The node field is not read:
// the server always answers "localhost", and the path fixes the node.
type taskRow struct {
	UPID       string `json:"upid"`
	StartTime  *int64 `json:"starttime"`
	EndTime    *int64 `json:"endtime"`
	WorkerType string `json:"worker_type"`
	Status     string `json:"status"`
}

// Snapshot reads the configured datastore state and its maintenance state.
func (c *Client) Snapshot(ctx context.Context, serviceID, datastore string) (Result, error) {
	usageBody, observed, err := c.get(ctx, "datastore usage", usagePath, true)
	if err != nil {
		return Result{}, err
	}
	var usage []usageRow
	if err := decodeData(usageBody, &usage); err != nil {
		return Result{}, fmt.Errorf("proxmox_backup datastore usage decode: %w", err)
	}
	row, found := findUsage(usage, datastore)
	if !found {
		// The route filters by ACL. An absent datastore is not an empty one.
		return Result{}, reasonError{reason: "unmatched_binding", message: "proxmox_backup datastore is not in the usage list"}
	}

	// The datastore list carries comments and maintenance configuration. Keep
	// that body out of the response cache.
	adminBody, _, err := c.get(httpx.WithoutStore(ctx), "datastore list", datastorePath, false)
	if err != nil {
		return Result{}, err
	}
	var admin []adminRow
	if err := decodeData(adminBody, &admin); err != nil {
		return Result{}, fmt.Errorf("proxmox_backup datastore list decode: %w", err)
	}
	adminFound := false
	maintenance := ""
	for _, entry := range admin {
		if entry.Store != datastore {
			continue
		}
		adminFound = true
		maintenance = maintenanceType(entry.Maintenance)
		break
	}

	retrieved := c.now().UTC()
	result := Result{}
	attrs := map[string]any{
		"source_time_known": false,
		"datastore":         "configured",
	}
	if findSize(row.Total) {
		attrs["total_bytes"] = *row.Total
	}
	if findSize(row.Used) {
		attrs["used_bytes"] = *row.Used
	}
	switch {
	case row.Avail == nil:
		attrs["avail_unknown"] = true
	case *row.Avail < 0:
		// -1 is the upstream error sentinel, not a byte count.
		attrs["avail_unavailable"] = true
	default:
		attrs["avail_bytes"] = *row.Avail
	}
	attrs["backend_type"] = backendType(row.BackendType)
	if row.Error != "" {
		attrs["datastore_error"] = true
		result.Partial = true
	} else if row.Avail != nil && *row.Avail < 0 {
		attrs["datastore_error"] = true
		result.Partial = true
	}
	if row.EstimatedFullDate != nil {
		epoch := *row.EstimatedFullDate
		switch {
		case epoch < minEpochSeconds || epoch > maxEpochSeconds:
			attrs["estimated_full_invalid"] = true
		case epoch == 0:
			// The server sends 0 when the usage does not change. It is not a date.
			attrs["estimated_full_past"] = true
		default:
			full := time.Unix(epoch, 0).UTC()
			attrs["estimated_full_at"] = full.Format(time.RFC3339)
			attrs["estimated_full_past"] = full.Before(observed)
		}
	}
	if !adminFound {
		// The usage row does not prove the maintenance state without its
		// datastore list row.
		attrs["maintenance_known"] = false
		result.Partial = true
	} else {
		attrs["maintenance_known"] = true
		if maintenance != "" {
			attrs["maintenance"] = maintenance
		}
	}

	severity := evidence.SeverityInfo
	summary := "proxmox_backup datastore available"
	switch {
	case maintenance != "" && maintenance != "read-only" && row.Error != "":
		// This maintenance mode blocks the usage read, so the error row is the
		// expected answer.
		severity = evidence.SeverityWarning
		summary = "proxmox_backup datastore maintenance " + maintenance
	case row.Error != "" || (row.Avail != nil && *row.Avail < 0):
		severity = evidence.SeverityError
		summary = "proxmox_backup datastore error"
	case maintenance != "":
		severity = evidence.SeverityWarning
		summary = "proxmox_backup datastore maintenance " + maintenance
	case row.MountStatus == "notmounted":
		severity = evidence.SeverityWarning
		summary = "proxmox_backup datastore not mounted"
	case row.Total == nil && row.Avail == nil:
		// The server sends no size when the token has no audit right on the
		// datastore. The row does not prove an available datastore.
		severity = evidence.SeverityUnknown
		summary = "proxmox_backup datastore state unknown"
		result.Partial = true
	}
	summary, redactions, cut := redaction.ApplyAndTruncate(c.Redact, summary, summaryMax)
	item := evidence.Item{
		ID:                evidence.NewOpaqueID("ev"),
		ServiceID:         serviceID,
		Source:            Kind,
		SourceID:          "datastore_state",
		Kind:              evidence.KindResourceState,
		ObservedAt:        observed,
		RetrievedAt:       retrieved,
		Summary:           summary,
		Severity:          severity,
		Attributes:        attrs,
		Truncated:         cut,
		RedactionsApplied: redactions,
		Freshness:         evidence.ComputeFreshness(observed, retrieved),
		Untrusted:         true,
	}
	result.Items = []evidence.Item{item}
	return result, nil
}

// Window reads the configured backup, verification, and prune tasks that start
// inside the window.
func (c *Client) Window(ctx context.Context, serviceID, datastore, node string, start, end time.Time, max int, taskLimit int, taskWindow time.Duration) (Result, error) {
	return c.collectTasks(ctx, serviceID, datastore, node, start, end, max, taskLimit, taskWindow, false)
}

// Crons reads the failed tasks of the configured datastore inside the window.
func (c *Client) Crons(ctx context.Context, serviceID, datastore, node string, start, end time.Time, max int, taskLimit int, taskWindow time.Duration) (Result, error) {
	return c.collectTasks(ctx, serviceID, datastore, node, start, end, max, taskLimit, taskWindow, true)
}

func (c *Client) collectTasks(ctx context.Context, serviceID, datastore, node string, start, end time.Time, max, taskLimit int, taskWindow time.Duration, failedOnly bool) (Result, error) {
	start, end = start.UTC(), end.UTC()
	if !end.After(start) {
		return Result{}, fmt.Errorf("proxmox_backup task window is empty")
	}
	if start.Year() < 1970 || end.Year() > 9999 {
		return Result{}, fmt.Errorf("proxmox_backup task window is outside the supported year range")
	}
	bound := c.limit(max, taskLimit)
	result := Result{RetentionLimited: true}
	if taskWindow > 0 && end.Sub(start) > taskWindow {
		start = end.Add(-taskWindow)
		result.WindowClamped = true
	}
	query := url.Values{}
	// The tasks route filters on starttime only, so the window keeps a task
	// that started before it and ran into it. Ask for the lookback before the
	// window start.
	fetchStart := start.Add(-taskLookback)
	query.Set("since", fmt.Sprint(fetchStart.Unix()))
	query.Set("until", fmt.Sprint(end.Unix()))
	query.Set("limit", fmt.Sprint(bound+1))
	query.Set("store", datastore)
	if failedOnly {
		query.Set("errors", "1")
	}
	path := "/nodes/" + url.PathEscape(node) + "/tasks?" + query.Encode()
	body, _, err := c.get(ctx, "tasks", path, true)
	if err != nil {
		return Result{}, err
	}
	var rows []taskRow
	if err := decodeData(body, &rows); err != nil {
		return Result{}, fmt.Errorf("proxmox_backup tasks decode: %w", err)
	}
	if len(rows) > bound {
		result.Truncated = true
	}

	startUnix, endUnix := start.Unix(), end.Unix()
	type candidate struct {
		row    taskRow
		state  string
		at     time.Time
		order  int
		before bool
	}
	candidates := make([]candidate, 0, len(rows))
	for index, row := range rows {
		if row.UPID == "" {
			result.Discarded++
			continue
		}
		if row.StartTime == nil || *row.StartTime < minEpochSeconds || *row.StartTime > maxEpochSeconds {
			result.Discarded++
			continue
		}
		if *row.StartTime > endUnix {
			continue
		}
		// Keep every task whose run overlaps the window. A task without an end
		// time is running, so it runs past the window.
		if last, closed := taskEnd(row); closed && last < startUnix {
			continue
		}
		if taskTypeOf(row.WorkerType) == "" {
			// Garbage collection and sync tasks are outside the binding scope.
			continue
		}
		state := taskState(row)
		if failedOnly && state != "error" {
			continue
		}
		candidates = append(candidates, candidate{
			row:    row,
			state:  state,
			at:     time.Unix(*row.StartTime, 0).UTC(),
			order:  index,
			before: *row.StartTime < startUnix,
		})
	}
	// Keep the newest records. Equal times keep the response order.
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].at.After(candidates[j].at)
	})
	if len(candidates) > bound {
		candidates = candidates[:bound]
		result.Truncated = true
	}
	// Return oldest first for a timeline.
	for i, j := 0, len(candidates)-1; i < j; i, j = i+1, j-1 {
		candidates[i], candidates[j] = candidates[j], candidates[i]
	}

	retrieved := c.now().UTC()
	lastSuccess := time.Time{}
	hasLastSuccess := false
	for _, cand := range candidates {
		if taskTypeOf(cand.row.WorkerType) == "backup" && cand.state == "ok" && !cand.at.After(retrieved) {
			if !hasLastSuccess || cand.at.After(lastSuccess) {
				lastSuccess = cand.at
				hasLastSuccess = true
			}
		}
	}

	result.Items = make([]evidence.Item, 0, len(candidates))
	for index, cand := range candidates {
		taskType := taskTypeOf(cand.row.WorkerType)
		state := cand.state
		kind := evidence.KindEvent
		if state == "error" {
			kind = evidence.KindCronCheck
		}
		summary := "proxmox_backup task " + taskType + " " + state
		summary, redactions, cut := redaction.ApplyAndTruncate(c.Redact, summary, summaryMax)
		attrs := map[string]any{
			"task_type":           taskType,
			"state":               state,
			"source_time_known":   true,
			"source_zone_known":   true,
			"backup_window_start": start.Format(time.RFC3339),
			"backup_window_end":   end.Format(time.RFC3339),
			"history_scope":       "task_window",
			"window_clamped":      result.WindowClamped,
		}
		if state != "unknown" {
			attrs["current"] = state == "running"
		}
		if cand.before {
			attrs["started_before_window"] = true
		}
		if failedOnly {
			attrs["last_successful_backup"] = "not_read_for_failed_crons"
		} else if hasLastSuccess {
			attrs["last_successful_backup"] = "observed"
			attrs["last_successful_backup_at"] = lastSuccess.Format(time.RFC3339)
			attrs["last_successful_backup_age_seconds"] = int64(retrieved.Sub(lastSuccess) / time.Second)
		} else if result.Truncated || result.Discarded > 0 {
			// The read did not see each task, so it cannot deny a backup.
			attrs["last_successful_backup"] = "unknown_incomplete_read"
		} else {
			attrs["last_successful_backup"] = "missing_in_read_window"
		}
		item := evidence.Item{
			ID:                evidence.NewOpaqueID("ev"),
			ServiceID:         serviceID,
			Source:            Kind,
			SourceID:          c.taskID(cand.row.UPID),
			Kind:              kind,
			ObservedAt:        cand.at,
			RetrievedAt:       retrieved,
			WindowStart:       timePtr(start),
			WindowEnd:         timePtr(end),
			Summary:           summary,
			Severity:          taskSeverity(state),
			Attributes:        attrs,
			Truncated:         cut,
			RedactionsApplied: redactions,
			Freshness:         evidence.ComputeFreshness(cand.at, retrieved),
			Untrusted:         true,
			Order:             index,
		}
		result.Items = append(result.Items, item)
	}
	return result, nil
}

// limit gives the record bound of one task read.
func (c *Client) limit(requested, taskLimit int) int {
	bound := c.MaxItems
	if bound <= 0 {
		bound = defaultMaxItems
	}
	if taskLimit > 0 && taskLimit < bound {
		bound = taskLimit
	}
	if requested > 0 && requested < bound {
		bound = requested
	}
	if bound < 1 {
		bound = 1
	}
	return bound
}

// get reads one route and gives the body with the collection time.
func (c *Client) get(ctx context.Context, name, path string, store bool) ([]byte, time.Time, error) {
	if !store {
		ctx = httpx.WithoutStore(ctx)
	}
	resp, body, err := c.HTTP.Get(ctx, c.DestName, path, c.Headers) //nolint:bodyclose // the client closes the body
	if err != nil {
		return nil, time.Time{}, err
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, time.Time{}, fmt.Errorf("proxmox_backup authentication failed with HTTP %d on %s", resp.StatusCode, name)
	default:
		return nil, time.Time{}, fmt.Errorf("proxmox_backup route %s returned HTTP %d", name, resp.StatusCode)
	}
	return body, httpx.CollectionTime(resp, c.now()), nil
}

// decodeData accepts a wrapped data member or a bare array. A null collection
// is an error, not an empty list.
func decodeData(body []byte, dest any) error {
	raw := bytes.TrimSpace(body)
	if len(raw) == 0 {
		return errors.New("empty response")
	}
	if bytes.Equal(raw, []byte("null")) {
		return errors.New("null collection")
	}
	if raw[0] == '{' {
		var envelope struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return err
		}
		if len(envelope.Data) == 0 {
			return errors.New("response has no data member")
		}
		raw = bytes.TrimSpace(envelope.Data)
		if bytes.Equal(raw, []byte("null")) {
			return errors.New("null collection")
		}
	}
	return json.Unmarshal(raw, dest)
}

func findUsage(rows []usageRow, datastore string) (usageRow, bool) {
	for _, row := range rows {
		if row.Store == datastore {
			return row, true
		}
	}
	return usageRow{}, false
}

func findSize(value *int64) bool {
	return value != nil && *value >= 0
}

func backendType(raw string) string {
	switch raw {
	case "filesystem", "s3":
		return raw
	case "":
		return "unknown"
	default:
		return "other"
	}
}

// maintenanceType maps the maintenance property string to a fixed label. The
// string holds the type, with or without its key, and an optional message, for
// example "type=offline,message=text". An unknown type becomes other.
func maintenanceType(raw *string) string {
	if raw == nil {
		return ""
	}
	first, _, _ := strings.Cut(*raw, ",")
	key, value, keyed := strings.Cut(first, "=")
	if !keyed {
		value = key
	} else if key != "type" {
		return "unknown"
	}
	switch value {
	case "read-only", "offline", "delete", "unmount", "s3-refresh":
		return value
	case "":
		return "unknown"
	default:
		return "other"
	}
}

// taskTypeOf maps an upstream worker type to the fixed task classes of this
// adapter. Other worker types are outside the read scope.
func taskTypeOf(raw string) string {
	switch raw {
	case "backup":
		return "backup"
	case "verify", "verificationjob":
		return "verify"
	case "prune", "prunejob":
		return "prune"
	default:
		return ""
	}
}

// taskState maps the task status to a fixed state without free text. A running
// task has no status and no end time. A finished task has "OK", "unknown",
// "WARNINGS: <count>", or the raw error message.
func taskState(row taskRow) string {
	switch {
	case row.Status == "" && row.EndTime == nil:
		return "running"
	case row.Status == "" || row.Status == "unknown":
		return "unknown"
	case row.Status == "OK":
		return "ok"
	case strings.HasPrefix(row.Status, "WARNINGS: "):
		return "warning"
	default:
		return "error"
	}
}

func taskSeverity(state string) evidence.Severity {
	switch state {
	case "error":
		return evidence.SeverityError
	case "warning":
		return evidence.SeverityWarning
	case "unknown":
		return evidence.SeverityUnknown
	default:
		return evidence.SeverityInfo
	}
}

// taskID gives a keyed opaque id for one upstream task identifier. The raw
// identifier, which can contain an authentication id, never reaches evidence.
func (c *Client) taskID(upid string) string {
	c.keyOnce.Do(func() {
		c.key = make([]byte, 32)
		_, _ = rand.Read(c.key) // it never returns an error
	})
	mac := hmac.New(sha256.New, c.key)
	mac.Write([]byte(upid))
	return "task_" + hex.EncodeToString(mac.Sum(nil)[:16])
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

func timePtr(t time.Time) *time.Time { return &t }

// taskLookback is the span before the window start that the task read asks
// for. The tasks route filters on starttime, so a task that started before the
// window and ran into it is invisible without the lookback.
const taskLookback = 24 * time.Hour

// taskEnd gives the end of one task run as an epoch. An absent or unusable end
// time is an open end, because the server writes no endtime for a running task.
func taskEnd(row taskRow) (int64, bool) {
	if row.EndTime == nil || *row.EndTime < 0 || *row.EndTime > maxEpochSeconds {
		return 0, false
	}
	if row.StartTime != nil && *row.EndTime < *row.StartTime {
		return 0, false
	}
	return *row.EndTime, true
}
