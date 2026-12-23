// Package proxmox reads the current state of a Proxmox VE cluster and the
// recent tasks of its nodes. All reads use HTTP GET. No read changes state.
package proxmox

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
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// Kind is the source kind of this adapter.
const Kind evidence.SourceKind = "proxmox"

// Fixed paths. The source base_url sets the host and prefix.
const (
	ResourcesPath = "/cluster/resources"
	VersionPath   = "/version"
)

// Item text and record bounds.
const (
	maxSummaryRunes = 200
	maxTaskType     = 64
	maxNodes        = 64
	defaultGuests   = 100
	defaultStorages = 32
	defaultTasks    = 50
)

var (
	nodeNameRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,62}$`)
	storageNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)
	warningsRe    = regexp.MustCompile(`^WARNINGS: \d+$`)
)

// Client reads one Proxmox VE cluster endpoint.
type Client struct {
	// HTTP is the shared HTTP client. The destination stays fixed at startup.
	HTTP *httpx.LockedClient
	// DestName is the registered destination name.
	DestName string
	// Headers are the source headers, including any credential.
	Headers map[string]string
	// Redact removes configured secrets from the evidence text.
	Redact *redaction.Engine
	// Now gives the current time. A nil value uses time.Now.
	Now func() time.Time
	// MaxItems bounds the items of one read. Zero gives no bound.
	MaxItems int

	keyOnce sync.Once
	key     []byte
}

// Options holds the allowlists and bounds of one binding. An empty node list
// selects each node of the cluster. An empty guest or storage list selects none.
type Options struct {
	Nodes         []string
	Guests        []int
	Storages      []string
	MaxGuests     int
	MaxStorages   int
	TaskLimit     int
	TaskRetention time.Duration
}

// Result states what one read gave and what it left out.
type Result struct {
	Items           []evidence.Item
	Discarded       int
	Omitted         int
	Truncated       bool
	Partial         bool
	MissingExpected bool
	UnknownTime     int
}

// resourceRow is one record of /cluster/resources. The adapter reads only the
// fields that it needs, so unknown upstream properties do not fail a read.
type resourceRow struct {
	Type    string `json:"type"`
	Node    string `json:"node"`
	Status  string `json:"status"`
	Vmid    *int   `json:"vmid"`
	Storage string `json:"storage"`
}

// nodeStatusRow is the part of /nodes/{node}/status that the adapter reads.
type nodeStatusRow struct {
	// The API gives each load average as a string. json.Number reads both forms.
	LoadAvg []json.Number `json:"loadavg"`
}

// storageRow is one record of /nodes/{node}/storage.
type storageRow struct {
	Storage string `json:"storage"`
	Active  *int   `json:"active"`
	Enabled *int   `json:"enabled"`
}

// taskRow is one record of /nodes/{node}/tasks. User, upid, id, and status
// text stay out of the evidence.
type taskRow struct {
	Upid      string `json:"upid"`
	ID        string `json:"id"`
	Type      string `json:"type"`
	Status    string `json:"status"`
	StartTime *int64 `json:"starttime"`
	EndTime   *int64 `json:"endtime"`
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

// clean redacts, removes control characters, and bounds one text value.
func (c *Client) clean(value string, max int) (string, int, bool) {
	if c.Redact != nil {
		return redaction.ApplyAndTruncate(c.Redact, value, max)
	}
	out, cut := redaction.Truncate(redaction.SanitizeControl(value), max)
	return out, 0, cut
}

// opaque returns the keyed opaque identifier of one upstream identifier.
func (c *Client) opaque(prefix, value string) string {
	c.keyOnce.Do(func() {
		c.key = make([]byte, 32)
		if _, err := rand.Read(c.key); err != nil {
			sum := sha256.Sum256([]byte("proxmox:" + c.DestName))
			c.key = sum[:]
		}
	})
	mac := hmac.New(sha256.New, c.key)
	_, _ = mac.Write([]byte(value))
	return prefix + "_" + hex.EncodeToString(mac.Sum(nil)[:8])
}

// get reads one route with GET and returns the body and the two times.
func (c *Client) get(ctx context.Context, path string, query url.Values) ([]byte, time.Time, time.Time, error) {
	if c.HTTP == nil || c.DestName == "" {
		return nil, time.Time{}, time.Time{}, errors.New("the proxmox adapter has no destination")
	}
	headers := make(map[string]string, len(c.Headers)+1)
	for name, value := range c.Headers {
		headers[name] = value
	}
	headers["Accept"] = "application/json"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	resp, body, err := c.HTTP.Get(ctx, c.DestName, path, headers) //nolint:bodyclose
	if err != nil {
		return nil, time.Time{}, time.Time{}, err
	}
	retrievedAt := c.now()
	if resp == nil {
		return nil, time.Time{}, time.Time{}, errors.New("the proxmox read got no response")
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, time.Time{}, time.Time{}, fmt.Errorf("proxmox authentication failed with HTTP %d", resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, time.Time{}, time.Time{}, fmt.Errorf("proxmox route %s answered HTTP %d", routeLabel(path), resp.StatusCode)
	}
	collectedAt := httpx.CollectionTime(resp, retrievedAt)
	return body, collectedAt, retrievedAt, nil
}

// routeLabel names a route without its query and its node name. The node name
// can come from the source only.
func routeLabel(path string) string {
	path, _, _ = strings.Cut(path, "?")
	if parts := strings.Split(path, "/"); len(parts) == 4 && parts[1] == "nodes" {
		return "/nodes/{node}/" + parts[3]
	}
	return path
}

// listData extracts the data array of one success envelope. A missing, null,
// or non-array data field is an error.
func listData(body []byte) ([]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("the proxmox response is not a JSON object")
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return nil, fmt.Errorf("the proxmox response does not decode: %w", err)
	}
	data := bytes.TrimSpace(envelope.Data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		return nil, errors.New("the proxmox response has no data field")
	}
	if data[0] != '[' {
		return nil, errors.New("the proxmox response data field is not a list")
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(data, &rows); err != nil {
		return nil, fmt.Errorf("the proxmox data list does not decode: %w", err)
	}
	return rows, nil
}

// objectData extracts the data object of one success envelope.
func objectData(body []byte, out any) error {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("the proxmox response is not a JSON object")
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return fmt.Errorf("the proxmox response does not decode: %w", err)
	}
	data := bytes.TrimSpace(envelope.Data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		return errors.New("the proxmox response has no data field")
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("the proxmox data object does not decode: %w", err)
	}
	return nil
}

// stopsRead reports an error that the next request of the same read would also
// get. The read keeps its items and sends no other request.
func stopsRead(err error) bool {
	return errors.Is(err, httpx.ErrRateLimitExceeded) ||
		errors.Is(err, httpx.ErrConcurrencyLimitExceeded) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded)
}

// Snapshot reads /cluster/resources and enriches the configured nodes with
// their status and storage state. All items are current state, so observed_at
// is the collection time.
func (c *Client) Snapshot(ctx context.Context, serviceID string, opts Options) (Result, error) {
	var result Result
	body, collectedAt, retrievedAt, err := c.get(ctx, ResourcesPath, nil)
	if err != nil {
		return result, err
	}
	rows, err := listData(body)
	if err != nil {
		return result, err
	}

	nodeSet := map[string]bool{}
	for _, name := range opts.Nodes {
		nodeSet[name] = true
	}
	guestSet := map[int]bool{}
	for _, vmid := range opts.Guests {
		guestSet[vmid] = true
	}
	storageSet := map[string]bool{}
	for _, name := range opts.Storages {
		storageSet[name] = true
	}

	var nodes []resourceRow
	var guests []resourceRow
	var storages []resourceRow
	for _, raw := range rows {
		var row resourceRow
		if err := json.Unmarshal(raw, &row); err != nil {
			result.Discarded++
			continue
		}
		switch row.Type {
		case "node":
			if !nodeNameRe.MatchString(row.Node) {
				result.Discarded++
				continue
			}
			if len(nodeSet) > 0 && !nodeSet[row.Node] {
				continue
			}
			nodes = append(nodes, row)
		case "qemu", "lxc":
			if row.Vmid == nil || *row.Vmid < 1 || *row.Vmid > 999999999 {
				result.Discarded++
				continue
			}
			if !guestSet[*row.Vmid] {
				continue
			}
			guests = append(guests, row)
		case "storage":
			if !storageNameRe.MatchString(row.Storage) || !nodeNameRe.MatchString(row.Node) {
				result.Discarded++
				continue
			}
			if !storageSet[row.Storage] || (len(nodeSet) > 0 && !nodeSet[row.Node]) {
				continue
			}
			storages = append(storages, row)
		}
	}

	sort.SliceStable(nodes, func(i, j int) bool { return nodes[i].Node < nodes[j].Node })
	sort.SliceStable(guests, func(i, j int) bool {
		if *guests[i].Vmid != *guests[j].Vmid {
			return *guests[i].Vmid < *guests[j].Vmid
		}
		return guests[i].Node < guests[j].Node
	})
	sort.SliceStable(storages, func(i, j int) bool {
		if storages[i].Node != storages[j].Node {
			return storages[i].Node < storages[j].Node
		}
		return storages[i].Storage < storages[j].Storage
	})

	seenNodes := map[string]bool{}
	for _, row := range nodes {
		seenNodes[row.Node] = true
	}
	seenGuests := map[int]bool{}
	for _, row := range guests {
		seenGuests[*row.Vmid] = true
	}
	seenStorages := map[string]bool{}
	for _, row := range storages {
		seenStorages[row.Storage] = true
	}

	nodesBound := maxNodes
	if c.MaxItems > 0 && c.MaxItems < nodesBound {
		nodesBound = c.MaxItems
	}
	result.Omitted += applyBound(&nodes, nodesBound, &result, nodeRowSeverity)
	guessBound := opts.MaxGuests
	if guessBound <= 0 {
		guessBound = defaultGuests
	}
	if c.MaxItems > 0 && c.MaxItems < guessBound {
		guessBound = c.MaxItems
	}
	result.Omitted += applyBound(&guests, guessBound, &result, guestRowSeverity)
	storageBound := opts.MaxStorages
	if storageBound <= 0 {
		storageBound = defaultStorages
	}
	if c.MaxItems > 0 && c.MaxItems < storageBound {
		storageBound = c.MaxItems
	}
	result.Omitted += applyBound(&storages, storageBound, &result, storageRowSeverity)

	// Optional node status for each configured online node.
	nodeLoad := map[string]float64{}
	stopped := false
	for _, row := range nodes {
		if stopped {
			break
		}
		if len(nodeSet) == 0 || row.Status != "online" {
			continue
		}
		statusPath := "/nodes/" + url.PathEscape(row.Node) + "/status"
		statusBody, _, _, err := c.get(ctx, statusPath, nil)
		if err != nil {
			stopped = stopsRead(err)
			result.Partial = true
			continue
		}
		var status nodeStatusRow
		if err := objectData(statusBody, &status); err != nil {
			result.Partial = true
			continue
		}
		if len(status.LoadAvg) > 0 {
			if load, err := status.LoadAvg[0].Float64(); err == nil {
				nodeLoad[row.Node] = load
			}
		}
	}

	// Optional storage detail for each online configured node that has a
	// selected storage row.
	storageDetail := map[string]map[string]storageRow{}
	nodeOnline := map[string]bool{}
	for _, row := range nodes {
		if row.Status == "online" {
			nodeOnline[row.Node] = true
		}
	}
	nodeWithStorage := map[string]bool{}
	for _, row := range storages {
		if nodeOnline[row.Node] {
			nodeWithStorage[row.Node] = true
		}
	}
	for _, row := range nodes {
		node := row.Node
		if !nodeWithStorage[node] {
			continue
		}
		if stopped {
			result.Partial = true
			break
		}
		storagePath := "/nodes/" + url.PathEscape(node) + "/storage"
		storageBody, _, _, err := c.get(ctx, storagePath, nil)
		if err != nil {
			stopped = stopsRead(err)
			result.Partial = true
			continue
		}
		srows, err := listData(storageBody)
		if err != nil {
			result.Partial = true
			continue
		}
		detail := map[string]storageRow{}
		for _, raw := range srows {
			var row storageRow
			if err := json.Unmarshal(raw, &row); err != nil {
				result.Discarded++
				continue
			}
			if !storageNameRe.MatchString(row.Storage) {
				result.Discarded++
				continue
			}
			detail[row.Storage] = row
		}
		storageDetail[node] = detail
	}

	// A node name that only the source gives becomes an opaque identifier.
	nodeID := func(node string) string {
		if nodeSet[node] {
			return node
		}
		return c.opaque("node", node)
	}
	var items []evidence.Item
	for _, row := range nodes {
		state, severity := nodeState(row.Status)
		attrs := map[string]any{
			"state":             state,
			"found":             true,
			"acl_filtered":      true,
			"source_time_known": false,
		}
		if load, ok := nodeLoad[row.Node]; ok {
			attrs["load1"] = load
		}
		items = append(items, evidence.Item{
			ID:          evidence.NewOpaqueID("ev"),
			ServiceID:   serviceID,
			Source:      Kind,
			SourceID:    "node/" + nodeID(row.Node),
			Kind:        evidence.KindResourceState,
			ObservedAt:  collectedAt,
			RetrievedAt: retrievedAt,
			Summary:     "proxmox node state " + state,
			Severity:    severity,
			Attributes:  attrs,
			Freshness:   evidence.ComputeFreshness(collectedAt, retrievedAt),
			Untrusted:   true,
		})
	}
	for _, name := range opts.Nodes {
		if seenNodes[name] {
			continue
		}
		result.MissingExpected = true
		items = append(items, missingItem(serviceID, "node/"+name, "node", collectedAt, retrievedAt))
	}

	for _, row := range guests {
		state, severity := guestState(row.Status)
		vmid := *row.Vmid
		items = append(items, evidence.Item{
			ID:          evidence.NewOpaqueID("ev"),
			ServiceID:   serviceID,
			Source:      Kind,
			SourceID:    "guest/" + strconv.Itoa(vmid),
			Kind:        evidence.KindResourceState,
			ObservedAt:  collectedAt,
			RetrievedAt: retrievedAt,
			Summary:     "proxmox guest state " + state,
			Severity:    severity,
			Attributes: map[string]any{
				"state":             state,
				"vmid":              vmid,
				"found":             true,
				"acl_filtered":      true,
				"source_time_known": false,
			},
			Freshness: evidence.ComputeFreshness(collectedAt, retrievedAt),
			Untrusted: true,
		})
	}
	for _, vmid := range opts.Guests {
		if seenGuests[vmid] {
			continue
		}
		result.MissingExpected = true
		items = append(items, missingItem(serviceID, "guest/"+strconv.Itoa(vmid), "guest", collectedAt, retrievedAt))
	}

	for _, row := range storages {
		state, severity, active, enabled := storageState(row, storageDetail[row.Node][row.Storage])
		attrs := map[string]any{
			"state":             state,
			"found":             true,
			"acl_filtered":      true,
			"source_time_known": false,
		}
		if active != nil {
			attrs["active"] = *active == 1
		}
		if enabled != nil {
			attrs["enabled"] = *enabled == 1
		}
		items = append(items, evidence.Item{
			ID:        evidence.NewOpaqueID("ev"),
			ServiceID: serviceID,
			Source:    Kind,
			// One storage name has one state on each node.
			SourceID:    "storage/" + nodeID(row.Node) + "/" + row.Storage,
			Kind:        evidence.KindResourceState,
			ObservedAt:  collectedAt,
			RetrievedAt: retrievedAt,
			Summary:     "proxmox storage state " + state,
			Severity:    severity,
			Attributes:  attrs,
			Freshness:   evidence.ComputeFreshness(collectedAt, retrievedAt),
			Untrusted:   true,
		})
	}
	for _, name := range opts.Storages {
		if seenStorages[name] {
			continue
		}
		result.MissingExpected = true
		items = append(items, missingItem(serviceID, "storage/"+name, "storage", collectedAt, retrievedAt))
	}

	for i := range items {
		items[i].Order = i + 1
	}
	if c.MaxItems > 0 && len(items) > c.MaxItems {
		kept, cut := evidence.KeepWorst(items, c.MaxItems)
		result.Omitted += len(items) - len(kept)
		items = kept
		result.Truncated = result.Truncated || cut
	}
	result.Items = items
	return result, nil
}

// applyBound truncates a selected slice to max and records the loss. It keeps
// the rows whose state is worst first, so a bound never hides a failed row.
func applyBound[T any](rows *[]T, max int, result *Result, severity func(T) evidence.Severity) int {
	kept, omitted := evidence.KeepWorstRows(*rows, max, severity)
	if omitted == 0 {
		return 0
	}
	*rows = kept
	result.Truncated = true
	return omitted
}

// nodeRowSeverity gives the severity of one node row before the item exists.
func nodeRowSeverity(row resourceRow) evidence.Severity {
	_, severity := nodeState(row.Status)
	return severity
}

// guestRowSeverity gives the severity of one guest row before the item exists.
func guestRowSeverity(row resourceRow) evidence.Severity {
	_, severity := guestState(row.Status)
	return severity
}

// storageRowSeverity gives the severity of one storage row before the adapter
// reads its detail. Only the row state is available at the row bound.
func storageRowSeverity(row resourceRow) evidence.Severity {
	if row.Status == "available" {
		return evidence.SeverityInfo
	}
	return evidence.SeverityUnknown
}

// missingItem gives the explicit outcome of one expected object that the
// source did not list.
func missingItem(serviceID, sourceID, object string, collectedAt, retrievedAt time.Time) evidence.Item {
	return evidence.Item{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   serviceID,
		Source:      Kind,
		SourceID:    sourceID,
		Kind:        evidence.KindResourceState,
		ObservedAt:  collectedAt,
		RetrievedAt: retrievedAt,
		Summary:     "expected " + object + " is absent from the source",
		Severity:    evidence.SeverityUnknown,
		Attributes: map[string]any{
			"state":             "missing",
			"found":             false,
			"source_time_known": false,
		},
		Freshness: evidence.FreshnessMissing,
		Untrusted: true,
	}
}

func nodeState(status string) (string, evidence.Severity) {
	switch status {
	case "online":
		return "online", evidence.SeverityInfo
	case "offline":
		return "offline", evidence.SeverityWarning
	default:
		return "unknown", evidence.SeverityUnknown
	}
}

// guestState maps the guest status. The server sends the QEMU run state when it
// has one. A stop or a pause can be deliberate, so it is not a warning.
func guestState(status string) (string, evidence.Severity) {
	switch status {
	case "running", "stopped", "paused", "suspended":
		return status, evidence.SeverityInfo
	case "io-error", "internal-error", "guest-panicked":
		return status, evidence.SeverityWarning
	default:
		return "unknown", evidence.SeverityUnknown
	}
}

func storageState(row resourceRow, detail storageRow) (string, evidence.Severity, *int, *int) {
	if detail.Active != nil {
		active := *detail.Active == 1
		if active {
			return "active", evidence.SeverityInfo, detail.Active, detail.Enabled
		}
		if detail.Enabled != nil && *detail.Enabled == 0 {
			return "disabled", evidence.SeverityInfo, detail.Active, detail.Enabled
		}
		return "inactive", evidence.SeverityWarning, detail.Active, detail.Enabled
	}
	if row.Status == "available" {
		return "available", evidence.SeverityInfo, nil, nil
	}
	return "unknown", evidence.SeverityUnknown, nil, nil
}

// Tasks reads the task history of the configured nodes inside one window. A
// task is an event at its start time. The read is always retention limited:
// the API does not publish its task history retention.
func (c *Client) Tasks(ctx context.Context, serviceID string, opts Options, start, end time.Time) (Result, error) {
	var result Result
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return result, errors.New("the proxmox task window is invalid")
	}
	now := c.now()
	windowStart := start.UTC()
	end = end.UTC()
	var cutoff time.Time
	if opts.TaskRetention > 0 {
		cutoff = now.Add(-opts.TaskRetention)
		if windowStart.Before(cutoff) {
			windowStart = cutoff
		}
	}
	// The tasks route filters on starttime only, so the window keeps a task
	// that started before it and ran into it. Ask for the lookback before the
	// window start, bounded by the retention cutoff.
	fetchStart := windowStart.Add(-taskLookback)
	if !cutoff.IsZero() && fetchStart.Before(cutoff) {
		fetchStart = cutoff
	}
	if fetchStart.After(windowStart) {
		fetchStart = windowStart
	}

	nodes := append([]string(nil), opts.Nodes...)
	if len(nodes) == 0 {
		body, _, _, err := c.get(ctx, "/nodes", nil)
		if err != nil {
			return result, err
		}
		rows, err := listData(body)
		if err != nil {
			return result, err
		}
		type nodeRow struct {
			Node string `json:"node"`
		}
		var discovered []string
		for _, raw := range rows {
			var row nodeRow
			if err := json.Unmarshal(raw, &row); err != nil {
				result.Discarded++
				continue
			}
			if !nodeNameRe.MatchString(row.Node) {
				result.Discarded++
				continue
			}
			discovered = append(discovered, row.Node)
		}
		sort.Strings(discovered)
		if len(discovered) > maxNodes {
			result.Omitted += len(discovered) - maxNodes
			result.Truncated = true
			discovered = discovered[:maxNodes]
		}
		nodes = discovered
	}

	bound := opts.TaskLimit
	if bound <= 0 {
		bound = defaultTasks
	}
	if c.MaxItems > 0 && c.MaxItems < bound {
		bound = c.MaxItems
	}

	guests := map[string]bool{}
	for _, vmid := range opts.Guests {
		guests[strconv.Itoa(vmid)] = true
	}
	storages := map[string]bool{}
	for _, name := range opts.Storages {
		storages[name] = true
	}

	var all []taskItem
	var firstErr error
	readable := 0
	for _, node := range nodes {
		query := url.Values{}
		query.Set("since", strconv.FormatInt(fetchStart.Unix(), 10))
		query.Set("until", strconv.FormatInt(end.Unix(), 10))
		query.Set("limit", strconv.Itoa(bound+1))
		query.Set("source", "all")
		path := "/nodes/" + url.PathEscape(node) + "/tasks"
		// One failed node must not hide the tasks of the other nodes.
		body, _, retrievedAt, err := c.get(ctx, path, query)
		var rows []json.RawMessage
		if err == nil {
			rows, err = listData(body)
		}
		if err != nil {
			result.Partial = true
			if firstErr == nil {
				firstErr = err
			}
			if stopsRead(err) {
				break
			}
			continue
		}
		readable++
		// A page of bound+1 rows proves that the server has more tasks. The
		// rows out of scope use the limit too.
		if len(rows) > bound {
			result.Truncated = true
		}
		for _, raw := range rows {
			var row taskRow
			if err := json.Unmarshal(raw, &row); err != nil {
				result.Discarded++
				continue
			}
			if strings.TrimSpace(row.Upid) == "" {
				result.Discarded++
				continue
			}
			if !taskInScope(row.ID, guests, storages) {
				continue
			}
			if row.StartTime == nil || *row.StartTime <= 0 {
				result.UnknownTime++
				continue
			}
			if *row.StartTime > 253402300799 {
				result.UnknownTime++
				continue
			}
			observed := time.Unix(*row.StartTime, 0).UTC()
			if observed.Year() < 1 || observed.Year() > 9999 {
				result.UnknownTime++
				continue
			}
			// Keep every task whose run overlaps the window. A task without a
			// usable end time is running, so it runs past the window.
			if observed.After(end) {
				continue
			}
			if last, closed := taskRunEnd(row, observed); closed && last.Before(windowStart) {
				continue
			}
			all = append(all, taskItem{
				row:         row,
				observed:    observed,
				retrievedAt: retrievedAt,
				beforeStart: observed.Before(start),
			})
		}
	}

	if readable == 0 && firstErr != nil {
		return Result{}, firstErr
	}
	if len(all) == 0 {
		return result, nil
	}
	sort.SliceStable(all, func(i, j int) bool {
		if !all[i].observed.Equal(all[j].observed) {
			return all[i].observed.Before(all[j].observed)
		}
		return all[i].row.Upid < all[j].row.Upid
	})
	// Keep the newest rows.
	if len(all) > bound {
		result.Omitted += len(all) - bound
		all = all[len(all)-bound:]
		result.Truncated = true
	}

	items := make([]evidence.Item, 0, len(all))
	for i, entry := range all {
		row := entry.row
		rawType := strings.TrimSpace(row.Type)
		typeText, redactions, cut := c.clean(rawType, maxTaskType)
		typeText = strings.TrimSpace(typeText)
		if typeText == "" {
			typeText = "unknown"
		}
		state, severity := taskState(row)
		summary := "proxmox task " + typeText + " state " + state
		attrs := map[string]any{
			"state":             state,
			"source_time_known": true,
			"source_zone_known": true,
		}
		if state != "unknown" {
			attrs["current"] = state == "running"
		}
		if entry.beforeStart {
			attrs["started_before_window"] = true
		}
		items = append(items, evidence.Item{
			ID:                evidence.NewOpaqueID("ev"),
			ServiceID:         serviceID,
			Source:            Kind,
			SourceID:          c.opaque("task", row.Upid),
			Kind:              evidence.KindEvent,
			ObservedAt:        entry.observed,
			RetrievedAt:       entry.retrievedAt,
			Summary:           summary,
			Severity:          severity,
			Attributes:        attrs,
			Truncated:         cut,
			RedactionsApplied: redactions,
			Freshness:         evidence.ComputeFreshness(entry.observed, entry.retrievedAt),
			Untrusted:         true,
			Order:             i + 1,
		})
	}
	result.Items = items
	return result, nil
}

// taskItem keeps one decoded task row with its start time.
type taskItem struct {
	row         taskRow
	observed    time.Time
	retrievedAt time.Time
	// beforeStart marks a task that started before the window start.
	beforeStart bool
}

// taskLookback is the span before the window start that the task read asks
// for. The API filters tasks by their start time, so a task that started
// before the window and ran into it is invisible without the lookback.
const taskLookback = 24 * time.Hour

// taskRunEnd gives the end of one task run. An absent or unusable end time is
// an open end, because the API writes no endtime field for a running task.
func taskRunEnd(row taskRow, observed time.Time) (time.Time, bool) {
	if row.EndTime == nil || *row.EndTime <= 0 || *row.EndTime > 253402300799 {
		return time.Time{}, false
	}
	last := time.Unix(*row.EndTime, 0).UTC()
	if last.Before(observed) {
		return time.Time{}, false
	}
	return last, true
}

// taskInScope reports a task of the node itself or of an object that the
// binding names. The id of a task is empty, a vmid, a storage name, or
// "<vmid>@<storage>". A task of any other object is not evidence.
func taskInScope(id string, guests, storages map[string]bool) bool {
	if id == "" || guests[id] || storages[id] {
		return true
	}
	guest, storage, found := strings.Cut(id, "@")
	return found && (guests[guest] || storages[storage])
}

// taskState maps the task status to a closed state word. The status text of a
// failed task is free text and stays out of the evidence. An active task has
// the status "RUNNING".
func taskState(row taskRow) (string, evidence.Severity) {
	switch {
	case row.Status == "RUNNING":
		return "running", evidence.SeverityInfo
	case row.Status == "OK":
		return "ok", evidence.SeverityInfo
	case row.Status == "" || row.Status == "unexpected status":
		return "unknown", evidence.SeverityUnknown
	case warningsRe.MatchString(row.Status):
		return "warning", evidence.SeverityWarning
	default:
		return "failed", evidence.SeverityWarning
	}
}
