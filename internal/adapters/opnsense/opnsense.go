// Package opnsense reads the current firmware, gateway, interface, and service
// state of one OPNsense firewall. All reads use HTTP GET. No read changes state.
package opnsense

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
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// Kind is the source kind of this adapter.
const Kind evidence.SourceKind = "opnsense"

// Fixed GET routes. The source base_url sets the host and prefix. The adapter
// never calls core/system/status, a log route, or a route that needs POST.
const (
	FirmwarePath   = "/api/core/firmware/status"
	GatewayPath    = "/api/routes/gateway/status"
	InterfacesPath = "/api/interfaces/overview/interfacesInfo"
	ServicesPath   = "/api/core/service/search"
)

var (
	versionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+~-]{0,63}$`)
	delayRe   = regexp.MustCompile(`^([0-9]{1,7}(?:\.[0-9]{1,3})?) ms$`)
	lossRe    = regexp.MustCompile(`^([0-9]{1,7}(?:\.[0-9]{1,3})?) %$`)
)

// Client reads one OPNsense firewall endpoint.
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
	// MaxItems bounds the items of one read. Zero gives the default bound.
	MaxItems int

	keyOnce sync.Once
	key     []byte
}

// Options holds the allowlists of one binding. An empty list reads no object of
// that kind.
type Options struct {
	Gateways   []string
	Interfaces []string
	Services   []string
}

// Result states what one read gave and what it left out.
type Result struct {
	Items     []evidence.Item
	Discarded int
	// Truncated reports that the item bound dropped items.
	Truncated bool
	// UpstreamTruncated reports a list with fewer rows than its total.
	UpstreamTruncated bool
	// Partial reports a route that failed or was not read.
	Partial         bool
	MissingExpected bool
}

// routeRead is the contribution of one GET route.
type routeRead struct {
	items     []evidence.Item
	discarded int
	truncated bool
	missing   bool
}

// statusError is a non-200 answer of one fixed route.
type statusError struct {
	code int
	path string
}

func (e *statusError) Error() string {
	if e.code == http.StatusUnauthorized || e.code == http.StatusForbidden {
		return fmt.Sprintf("opnsense authentication failed with HTTP %d", e.code)
	}
	return fmt.Sprintf("opnsense route %s answered HTTP %d", e.path, e.code)
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

// opaque returns the keyed opaque identifier of one configured object name.
func (c *Client) opaque(prefix, value string) string {
	c.keyOnce.Do(func() {
		c.key = make([]byte, 32)
		if _, err := rand.Read(c.key); err != nil {
			sum := sha256.Sum256([]byte("opnsense:" + c.DestName))
			c.key = sum[:]
		}
	})
	mac := hmac.New(sha256.New, c.key)
	_, _ = mac.Write([]byte(value))
	return prefix + "_" + hex.EncodeToString(mac.Sum(nil)[:8])
}

// get reads one fixed route with GET. The context marks the response as not
// stored, because each body holds configuration data.
func (c *Client) get(ctx context.Context, path string) ([]byte, time.Time, time.Time, error) {
	if c.HTTP == nil || c.DestName == "" {
		return nil, time.Time{}, time.Time{}, errors.New("the opnsense adapter has no destination")
	}
	headers := make(map[string]string, len(c.Headers)+1)
	for name, value := range c.Headers {
		headers[name] = value
	}
	headers["Accept"] = "application/json"
	resp, body, err := c.HTTP.Get(httpx.WithoutStore(ctx), c.DestName, path, headers) //nolint:bodyclose
	if err != nil {
		return nil, time.Time{}, time.Time{}, err
	}
	retrievedAt := c.now()
	if resp == nil {
		return nil, time.Time{}, time.Time{}, errors.New("the opnsense read got no response")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, time.Time{}, time.Time{}, &statusError{code: resp.StatusCode, path: path}
	}
	collectedAt := httpx.CollectionTime(resp, retrievedAt)
	if collectedAt.After(retrievedAt) {
		collectedAt = retrievedAt
	}
	return body, collectedAt, retrievedAt, nil
}

// stopsRead reports an error that the next route also gets. HTTP 403 is not one
// of them, because OPNsense grants a privilege for each page.
func stopsRead(err error) bool {
	var status *statusError
	if errors.As(err, &status) {
		return status.code == http.StatusUnauthorized
	}
	return errors.Is(err, httpx.ErrRateLimitExceeded) ||
		errors.Is(err, httpx.ErrConcurrencyLimitExceeded) ||
		errors.Is(err, httpx.ErrRetryPolicyExhausted) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded)
}

// Read reads the firmware state and the named gateways, interfaces, and
// services. A failed route makes the read partial; it does not hide the items
// of the other routes.
func (c *Client) Read(ctx context.Context, serviceID string, opts Options) (Result, error) {
	var result Result
	if c.HTTP == nil || c.DestName == "" {
		return result, errors.New("the opnsense adapter has no destination")
	}
	var firstErr error
	stopped := false
	okRoutes := 0
	run := func(fn func() (routeRead, error)) {
		if stopped {
			return
		}
		read, err := fn()
		if err != nil {
			stopped = stopsRead(err)
			if firstErr == nil {
				firstErr = err
			}
			result.Partial = true
			return
		}
		okRoutes++
		result.Items = append(result.Items, read.items...)
		result.Discarded += read.discarded
		result.UpstreamTruncated = result.UpstreamTruncated || read.truncated
		result.MissingExpected = result.MissingExpected || read.missing
	}

	run(func() (routeRead, error) {
		return c.readFirmware(ctx, serviceID)
	})
	if len(opts.Gateways) > 0 {
		run(func() (routeRead, error) {
			return c.readGateways(ctx, serviceID, opts.Gateways)
		})
	}
	if len(opts.Interfaces) > 0 {
		run(func() (routeRead, error) {
			return c.readInterfaces(ctx, serviceID, opts.Interfaces)
		})
	}
	if len(opts.Services) > 0 {
		run(func() (routeRead, error) {
			return c.readServices(ctx, serviceID, opts.Services)
		})
	}

	if okRoutes == 0 {
		return Result{}, firstErr
	}
	if c.MaxItems > 0 && len(result.Items) > c.MaxItems {
		var cut bool
		result.Items, cut = evidence.KeepWorst(result.Items, c.MaxItems)
		result.Truncated = result.Truncated || cut
	}
	for index := range result.Items {
		result.Items[index].Order = index + 1
	}
	return result, nil
}

// newItem fills the common fields of one resource state item.
func newItem(serviceID, sourceID, summary string, severity evidence.Severity, attrs map[string]any, collectedAt, retrievedAt time.Time) evidence.Item {
	return evidence.Item{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   serviceID,
		Source:      Kind,
		SourceID:    sourceID,
		Kind:        evidence.KindResourceState,
		ObservedAt:  collectedAt,
		RetrievedAt: retrievedAt,
		Summary:     summary,
		Severity:    severity,
		Attributes:  attrs,
		Freshness:   evidence.ComputeFreshness(collectedAt, retrievedAt),
		Untrusted:   true,
	}
}

// missingItem gives the explicit outcome of one configured object that the
// source did not list.
func missingItem(serviceID, sourceID, object, kindName string, collectedAt, retrievedAt time.Time) evidence.Item {
	return evidence.Item{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   serviceID,
		Source:      Kind,
		SourceID:    sourceID,
		Kind:        evidence.KindResourceState,
		ObservedAt:  collectedAt,
		RetrievedAt: retrievedAt,
		Summary:     "expected opnsense " + kindName + " " + object + " is absent from the source",
		Severity:    evidence.SeverityUnknown,
		Attributes: map[string]any{
			"object":  object,
			"state":   "missing",
			"found":   false,
			"missing": true,
		},
		Freshness: evidence.FreshnessMissing,
		Untrusted: true,
	}
}

// firmwareBody is the part of GET /api/core/firmware/status that the adapter
// reads. At tag 26.7.11 the status word is none, error, update, or upgrade.
type firmwareBody struct {
	Status       string          `json:"status"`
	StatusReboot json.RawMessage `json:"status_reboot"`
	NeedsReboot  json.RawMessage `json:"needs_reboot"`
	Product      json.RawMessage `json:"product"`
}

func (c *Client) readFirmware(ctx context.Context, serviceID string) (routeRead, error) {
	var out routeRead
	body, collectedAt, retrievedAt, err := c.get(ctx, FirmwarePath)
	if err != nil {
		return out, err
	}
	var raw firmwareBody
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		// A null body decodes into a zero struct without an error, so without
		// this check a route that answered nothing would read as a firmware
		// status without a word.
		return out, errors.New("the opnsense firmware response does not decode")
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return out, errors.New("the opnsense firmware response does not decode")
	}
	status := strings.ToLower(strings.TrimSpace(raw.Status))
	version := ""
	checkRun := false
	productKnown := false
	if product := bytes.TrimSpace(raw.Product); len(product) > 0 && !bytes.Equal(product, []byte("null")) {
		productKnown = true
		var prod struct {
			Version string          `json:"product_version"`
			Check   json.RawMessage `json:"product_check"`
		}
		if err := json.Unmarshal(product, &prod); err != nil {
			return out, errors.New("the opnsense firmware product does not decode")
		}
		if versionRe.MatchString(prod.Version) {
			version = prod.Version
		}
		check := bytes.TrimSpace(prod.Check)
		// PHP compares the value with null, so an empty list is no check too.
		checkRun = len(check) > 2 && !bytes.Equal(check, []byte("null"))
	}
	state := "unknown"
	selection := evidence.SeverityUnknown
	switch status {
	case "update", "upgrade":
		state = status
		selection = evidence.SeverityWarning
	case "none":
		if checkRun {
			state = "none"
			selection = evidence.SeverityInfo
		} else {
			// The source sends none before any version check has run. The
			// value cannot prove that no update exists.
			state = "no_check"
		}
	case "error":
		state = "error"
		selection = evidence.SeverityWarning
	}
	attrs := map[string]any{
		"object":                     "firmware",
		"state":                      state,
		"reported_status":            reportedFirmwareStatus(status),
		"firmware_check_age_unknown": true,
	}
	if productKnown {
		attrs["check_run"] = checkRun
	}
	if version != "" {
		attrs["version"] = version
	}
	if reboot, ok := parseReboot(raw.StatusReboot); ok {
		attrs["reboot_required"] = reboot
	} else if reboot, ok := parseReboot(raw.NeedsReboot); ok {
		attrs["reboot_required"] = reboot
	}
	summary := "opnsense firmware state=" + state
	if version != "" {
		summary += " version=" + version
	}
	out.items = append(out.items, newItem(serviceID, c.opaque("firmware", "firmware"), summary, selection, attrs, collectedAt, retrievedAt))
	return out, nil
}

func reportedFirmwareStatus(status string) string {
	switch status {
	case "none", "error", "update", "upgrade":
		return status
	default:
		return "unknown"
	}
}

// parseReboot reads the reboot flag, which the source sends as the text 0 or 1.
func parseReboot(raw json.RawMessage) (bool, bool) {
	switch string(bytes.Trim(raw, "\" ")) {
	case "0":
		return false, true
	case "1":
		return true, true
	default:
		return false, false
	}
}

// recordset is the list envelope that OPNsense search actions return. The total
// counts the records before the page cut.
type recordset struct {
	Total int               `json:"total"`
	Rows  []json.RawMessage `json:"rows"`
}

// decodeRecordset gives the rows and reports a page cut of the source.
func decodeRecordset(body []byte) ([]json.RawMessage, bool, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false, errors.New("the opnsense response is not a JSON object")
	}
	var set recordset
	if err := json.Unmarshal(trimmed, &set); err != nil {
		return nil, false, errors.New("the opnsense response does not decode")
	}
	if set.Rows == nil {
		return nil, false, errors.New("the opnsense response has no rows field")
	}
	return set.Rows, set.Total > len(set.Rows), nil
}

type gatewayRow struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Delay  string `json:"delay"`
	Loss   string `json:"loss"`
	Stddev string `json:"stddev"`
}

func (c *Client) readGateways(ctx context.Context, serviceID string, names []string) (routeRead, error) {
	var out routeRead
	body, collectedAt, retrievedAt, err := c.get(ctx, GatewayPath)
	if err != nil {
		return out, err
	}
	var envelope struct {
		Status string            `json:"status"`
		Items  []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return out, errors.New("the opnsense gateway response does not decode")
	}
	if strings.TrimSpace(envelope.Status) != "ok" {
		return out, errors.New("the opnsense gateway route reported a failed status")
	}
	allow := map[string]bool{}
	for _, name := range names {
		allow[name] = true
	}
	seen := map[string]bool{}
	for _, raw := range envelope.Items {
		var row gatewayRow
		if err := json.Unmarshal(raw, &row); err != nil {
			out.discarded++
			continue
		}
		if !allow[row.Name] {
			continue
		}
		seen[row.Name] = true
		state := gatewayState(row.Status)
		selection := gatewaySeverity(state)
		attrs := map[string]any{
			"object": row.Name,
			"state":  state,
		}
		delayMs, delayOK := parseUnit(row.Delay, delayRe)
		lossPercent, lossOK := parseUnit(row.Loss, lossRe)
		stddevMs, stddevOK := parseUnit(row.Stddev, delayRe)
		attrs["delay_known"] = delayOK
		attrs["loss_known"] = lossOK
		attrs["stddev_known"] = stddevOK
		if delayOK {
			attrs["delay_ms"] = delayMs
		}
		if lossOK {
			attrs["loss_percent"] = lossPercent
		}
		if stddevOK {
			attrs["stddev_ms"] = stddevMs
		}
		if state == "none" && !delayOK && !lossOK {
			// The source also sends none for a gateway that it does not
			// monitor. The word then proves no connection.
			selection = evidence.SeverityUnknown
		}
		summary := "opnsense gateway " + row.Name + " state=" + state
		out.items = append(out.items, newItem(serviceID, c.opaque("gateway", row.Name), summary, selection, attrs, collectedAt, retrievedAt))
	}
	for _, name := range names {
		if seen[name] || out.truncated || out.discarded > 0 {
			// A list that is not complete cannot prove an absence.
			continue
		}
		out.missing = true
		out.items = append(out.items, missingItem(serviceID, c.opaque("gateway", name), name, "gateway", collectedAt, retrievedAt))
	}
	return out, nil
}

func gatewayState(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "none", "force_down", "down", "delay", "loss", "delay+loss":
		return strings.ToLower(strings.TrimSpace(status))
	default:
		return "unknown"
	}
}

func gatewaySeverity(state string) evidence.Severity {
	switch state {
	case "down", "force_down":
		return evidence.SeverityError
	case "delay", "loss", "delay+loss":
		return evidence.SeverityWarning
	case "none":
		return evidence.SeverityInfo
	default:
		return evidence.SeverityUnknown
	}
}

// parseUnit reads a value with its unit, such as 12.3 ms or 0.0 %. A tilde or
// any other text is unknown.
func parseUnit(value string, pattern *regexp.Regexp) (float64, bool) {
	match := pattern.FindStringSubmatch(strings.TrimSpace(value))
	if match == nil {
		return 0, false
	}
	number, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		return 0, false
	}
	return number, true
}

type interfaceRow struct {
	Identifier string `json:"identifier"`
	Status     string `json:"status"`
	Enabled    *bool  `json:"enabled"`
}

func (c *Client) readInterfaces(ctx context.Context, serviceID string, names []string) (routeRead, error) {
	var out routeRead
	body, collectedAt, retrievedAt, err := c.get(ctx, InterfacesPath)
	if err != nil {
		return out, err
	}
	rows, cut, err := decodeRecordset(body)
	if err != nil {
		return out, err
	}
	out.truncated = cut
	allow := map[string]bool{}
	for _, name := range names {
		allow[name] = true
	}
	seen := map[string]bool{}
	for _, raw := range rows {
		var row interfaceRow
		if err := json.Unmarshal(raw, &row); err != nil {
			out.discarded++
			continue
		}
		if !allow[row.Identifier] {
			continue
		}
		seen[row.Identifier] = true
		state := interfaceState(row.Status)
		var selection evidence.Severity
		switch state {
		case "up":
			selection = evidence.SeverityInfo
		case "not_up":
			selection = evidence.SeverityWarning
			if row.Enabled != nil && !*row.Enabled {
				// The configuration disables this interface.
				selection = evidence.SeverityInfo
			}
		default:
			selection = evidence.SeverityUnknown
		}
		attrs := map[string]any{
			"object": row.Identifier,
			"state":  state,
		}
		if row.Enabled != nil {
			attrs["enabled"] = *row.Enabled
		}
		summary := "opnsense interface " + row.Identifier + " state=" + state
		out.items = append(out.items, newItem(serviceID, c.opaque("interface", row.Identifier), summary, selection, attrs, collectedAt, retrievedAt))
	}
	for _, name := range names {
		if seen[name] || out.truncated || out.discarded > 0 {
			// A list that is not complete cannot prove an absence.
			continue
		}
		out.missing = true
		out.items = append(out.items, missingItem(serviceID, c.opaque("interface", name), name, "interface", collectedAt, retrievedAt))
	}
	return out, nil
}

// interfaceState maps the status word to a closed value. The source sends up
// when the link is up. Any other reported word is not up.
func interfaceState(status string) string {
	text := strings.ToLower(strings.TrimSpace(status))
	switch text {
	case "":
		return "unknown"
	case "up":
		return "up"
	default:
		return "not_up"
	}
}

type serviceRow struct {
	ID      string `json:"id"`
	Running *int   `json:"running"`
	Locked  *int   `json:"locked"`
}

func (c *Client) readServices(ctx context.Context, serviceID string, names []string) (routeRead, error) {
	var out routeRead
	body, collectedAt, retrievedAt, err := c.get(ctx, ServicesPath)
	if err != nil {
		return out, err
	}
	rows, cut, err := decodeRecordset(body)
	if err != nil {
		return out, err
	}
	out.truncated = cut
	allow := map[string]bool{}
	for _, name := range names {
		allow[name] = true
	}
	seen := map[string]bool{}
	for _, raw := range rows {
		var row serviceRow
		if err := json.Unmarshal(raw, &row); err != nil {
			out.discarded++
			continue
		}
		if !allow[row.ID] {
			continue
		}
		seen[row.ID] = true
		state := "unknown"
		selection := evidence.SeverityUnknown
		attrs := map[string]any{
			"object": row.ID,
			"state":  state,
		}
		if row.Running != nil {
			switch *row.Running {
			case 1:
				state = "running"
				selection = evidence.SeverityInfo
				attrs["state"] = state
				attrs["reported_running"] = true
			case 0:
				// A zero value does not prove that the service is stopped.
				state = "not_reported_running"
				attrs["state"] = state
				attrs["reported_running"] = false
			}
		}
		if row.Locked != nil {
			attrs["locked"] = *row.Locked != 0
		}
		summary := "opnsense service " + row.ID + " state=" + state
		out.items = append(out.items, newItem(serviceID, c.opaque("service", row.ID), summary, selection, attrs, collectedAt, retrievedAt))
	}
	for _, name := range names {
		if seen[name] || out.truncated || out.discarded > 0 {
			// A list that is not complete cannot prove an absence.
			continue
		}
		out.missing = true
		out.items = append(out.items, missingItem(serviceID, c.opaque("service", name), name, "service", collectedAt, retrievedAt))
	}
	return out, nil
}
