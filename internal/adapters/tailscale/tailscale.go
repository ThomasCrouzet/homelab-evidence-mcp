// Package tailscale contains the read-only Tailscale control API adapter.
//
// The adapter reads one tailnet device list through a fixed GET route and
// filters it locally to the devices that the binding names. It reads no
// local API and changes nothing in the tailnet. Device state becomes a
// resource_state item.
package tailscale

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
	"strings"
	"sync"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// Kind is the source kind of this adapter.
const Kind evidence.SourceKind = "tailscale"

const (
	defaultMaxItems = 200
	summaryMax      = 256
)

// Binding names the tailnet and the devices that one service reads.
type Binding struct {
	// Tailnet is the tailnet name or "-" for the default tailnet of the
	// credential. It stays out of evidence.
	Tailnet string
	// Devices are the configured device identifiers. The adapter reads only
	// these devices from the tailnet list.
	Devices []string
}

// Result is one read with its coverage counters.
type Result struct {
	Items []evidence.Item
	// Discarded counts device records that the adapter cannot decode.
	Discarded int
	// Truncated reports that the response list or the item list exceeded the
	// read bound.
	Truncated bool
	// MissingExpected reports a configured device that the complete list did
	// not contain.
	MissingExpected bool
	// Partial reports a list with an invalid record beside valid records.
	Partial bool
}

// Client reads one configured Tailscale source.
type Client struct {
	HTTP     *httpx.LockedClient
	DestName string
	Headers  map[string]string
	Redact   *redaction.Engine
	Now      func() time.Time
	// MaxItems bounds the device records and the items of one read.
	MaxItems int

	keyOnce sync.Once
	key     []byte
}

// deviceRecord holds only the fields that the adapter reads. Identity fields,
// addresses, user, tags, keys, endpoints, and distro stay out of the struct.
type deviceRecord struct {
	ID                 string  `json:"id"`
	NodeID             string  `json:"nodeId"`
	ConnectedToControl *bool   `json:"connectedToControl"`
	LastSeen           *string `json:"lastSeen"`
	KeyExpiryDisabled  *bool   `json:"keyExpiryDisabled"`
	Expires            *string `json:"expires"`
	Authorized         *bool   `json:"authorized"`
	UpdateAvailable    *bool   `json:"updateAvailable"`
	IsExternal         *bool   `json:"isExternal"`
	OS                 string  `json:"os"`
}

// Snapshot reads the device list once and reports the configured devices.
func (c *Client) Snapshot(ctx context.Context, serviceID string, binding Binding, max int) (Result, error) {
	if len(binding.Devices) == 0 {
		return Result{}, errors.New("tailscale binding has no device")
	}
	tailnet := strings.TrimSpace(binding.Tailnet)
	if tailnet == "" {
		tailnet = "-"
	}
	if !validTailnet(tailnet) {
		return Result{}, errors.New("tailscale tailnet must be - or a safe name")
	}
	if c.HTTP == nil || c.DestName == "" {
		return Result{}, errors.New("the tailscale adapter has no destination")
	}
	limit := c.limit(max)
	path := "/tailnet/" + url.PathEscape(tailnet) + "/devices"
	body, collected, retrieved, err := c.get(ctx, path)
	if err != nil {
		return Result{}, err
	}
	records, total, err := decodeDevices(body)
	if err != nil {
		return Result{}, err
	}
	result := Result{}
	if total > limit {
		// The tailnet can have more devices than the local budget. Read only
		// the first records and report the cut.
		result.Truncated = true
		records = records[:limit]
	}

	index := make(map[string]int, len(binding.Devices))
	order := make([]string, 0, len(binding.Devices))
	for _, id := range binding.Devices {
		if _, seen := index[id]; seen {
			continue
		}
		index[id] = len(order)
		order = append(order, id)
	}
	found := make(map[string]deviceRecord, len(order))
	for _, raw := range records {
		var record deviceRecord
		if err := json.Unmarshal(raw, &record); err != nil {
			result.Discarded++
			result.Partial = true
			continue
		}
		configured, ok := matchDevice(index, record.NodeID, record.ID)
		if !ok {
			continue
		}
		if _, seen := found[configured]; seen {
			// One device must not give two items.
			result.Discarded++
			result.Partial = true
			continue
		}
		found[configured] = record
	}
	for _, id := range order {
		record, ok := found[id]
		if !ok {
			if result.Truncated {
				// A cut list cannot prove that the device is absent.
				continue
			}
			result.MissingExpected = true
			result.Items = append(result.Items, c.missingItem(serviceID, id, collected, retrieved))
			continue
		}
		result.Items = append(result.Items, c.deviceItem(serviceID, id, record, collected, retrieved))
	}
	if len(result.Items) > limit {
		result.Items = result.Items[:limit]
		result.Truncated = true
	}
	for index := range result.Items {
		result.Items[index].Order = index
	}
	return result, nil
}

// limit gives the record and item bound of one read.
func (c *Client) limit(requested int) int {
	bound := c.MaxItems
	if bound <= 0 {
		bound = defaultMaxItems
	}
	if requested > 0 && requested < bound {
		bound = requested
	}
	if bound < 1 {
		bound = 1
	}
	return bound
}

// validTailnet accepts "-" or a tailnet identifier without path or query
// characters.
func validTailnet(value string) bool {
	if value == "-" {
		return true
	}
	if len(value) > 128 {
		return false
	}
	for index, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.' || r == '_' || r == '-':
			if index == 0 && r != '-' {
				return false
			}
		default:
			return false
		}
	}
	return value != ""
}

// get reads the device list and gives the body and the two times. The body
// holds the personal data of the whole tailnet, so it stays out of the source
// cache.
func (c *Client) get(ctx context.Context, path string) ([]byte, time.Time, time.Time, error) {
	headers := make(map[string]string, len(c.Headers)+1)
	for name, value := range c.Headers {
		headers[name] = value
	}
	headers["Accept"] = "application/json"
	resp, body, err := c.HTTP.Get(httpx.WithoutStore(ctx), c.DestName, path, headers)
	if err != nil {
		return nil, time.Time{}, time.Time{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, time.Time{}, time.Time{}, fmt.Errorf("tailscale authentication failed with HTTP %d", resp.StatusCode)
	default:
		return nil, time.Time{}, time.Time{}, fmt.Errorf("tailscale device list returned HTTP %d", resp.StatusCode)
	}
	collected := httpx.CollectionTime(resp, c.now())
	retrieved := c.now().UTC()
	if retrieved.Before(collected) {
		retrieved = collected
	}
	return body, collected, retrieved, nil
}

// decodeDevices gives the raw device records in the envelope. A null list and
// a missing devices member are errors, not an empty tailnet.
func decodeDevices(body []byte) ([]json.RawMessage, int, error) {
	raw := bytes.TrimSpace(body)
	if len(raw) == 0 {
		return nil, 0, errors.New("empty response")
	}
	if bytes.Equal(raw, []byte("null")) {
		return nil, 0, errors.New("null device list")
	}
	var envelope struct {
		Devices json.RawMessage `json:"devices"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, 0, fmt.Errorf("tailscale device list decode: %w", err)
	}
	if len(envelope.Devices) == 0 {
		return nil, 0, errors.New("response has no devices member")
	}
	devices := bytes.TrimSpace(envelope.Devices)
	if bytes.Equal(devices, []byte("null")) {
		return nil, 0, errors.New("null device list")
	}
	var records []json.RawMessage
	if err := json.Unmarshal(devices, &records); err != nil {
		return nil, 0, fmt.Errorf("tailscale device list decode: %w", err)
	}
	return records, len(records), nil
}

// matchDevice gives the configured device id for one record. The nodeId is
// the preferred identifier; the legacy numeric id is accepted as a fallback.
func matchDevice(index map[string]int, nodeID, legacyID string) (string, bool) {
	for _, value := range []string{nodeID, legacyID} {
		if value == "" {
			continue
		}
		if _, ok := index[value]; ok {
			return value, true
		}
	}
	return "", false
}

// deviceItem builds the resource_state item of one device. Identity fields of
// the upstream record never reach the item.
func (c *Client) deviceItem(serviceID, deviceID string, record deviceRecord, collected, retrieved time.Time) evidence.Item {
	attrs := map[string]any{
		"device":            deviceID,
		"found":             true,
		"source_time_known": false,
	}
	state := "unknown"
	severity := evidence.SeverityUnknown
	if record.ConnectedToControl != nil {
		attrs["connected_to_control"] = *record.ConnectedToControl
		if *record.ConnectedToControl {
			state = "control_connected"
			severity = evidence.SeverityInfo
		} else {
			state = "control_disconnected"
			severity = evidence.SeverityError
		}
	}

	lastSeenPresent := record.LastSeen != nil && strings.TrimSpace(*record.LastSeen) != ""
	if lastSeenPresent {
		if parsed, ok := parseTime(*record.LastSeen); ok {
			attrs["last_seen"] = parsed.Format(time.RFC3339)
		} else {
			attrs["last_seen_invalid"] = true
		}
		if record.ConnectedToControl != nil && *record.ConnectedToControl {
			// The upstream client documents lastSeen as nil while the device
			// is connected to control. A present value is a contradiction.
			state = "unknown"
			if severity != evidence.SeverityError {
				severity = evidence.SeverityUnknown
			}
			attrs["last_seen_conflict"] = true
		}
	}
	attrs["state"] = state

	if record.Authorized != nil {
		attrs["authorized"] = *record.Authorized
	}
	if record.UpdateAvailable != nil {
		attrs["update_available"] = *record.UpdateAvailable
	}
	if record.IsExternal != nil {
		attrs["is_external"] = *record.IsExternal
	}
	if osName := osLabel(record.OS); osName != "" {
		attrs["os"] = osName
	}
	if record.KeyExpiryDisabled != nil {
		attrs["key_expiry_disabled"] = *record.KeyExpiryDisabled
	}

	expiry := "unknown"
	expiryWarning := false
	if record.KeyExpiryDisabled != nil && *record.KeyExpiryDisabled {
		expiry = "disabled"
	} else if record.Expires != nil && strings.TrimSpace(*record.Expires) != "" {
		if expiresAt, ok := parseTime(*record.Expires); ok {
			attrs["expires_at"] = expiresAt.Format(time.RFC3339)
			if expiresAt.After(collected) {
				expiry = "future"
				remaining := expiresAt.Sub(collected) / time.Second
				if remaining > 0 {
					attrs["expires_in_seconds"] = int64(remaining)
				}
			} else {
				expiry = "expired"
				expiryWarning = true
			}
		} else {
			attrs["expires_invalid"] = true
		}
	}
	attrs["key_expiry"] = expiry

	severity = mergeSeverity(severity, attrs, expiryWarning)

	summary := "tailscale device state=" + state + " key_expiry=" + expiry
	summary, cut := redaction.Truncate(summary, summaryMax)
	return evidence.Item{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   serviceID,
		Source:      Kind,
		SourceID:    c.deviceSourceID(deviceID),
		Kind:        evidence.KindResourceState,
		ObservedAt:  collected,
		RetrievedAt: retrieved,
		Summary:     summary,
		Severity:    severity,
		Attributes:  attrs,
		Truncated:   cut,
		Freshness:   evidence.ComputeFreshness(collected, retrieved),
		Untrusted:   true,
	}
}

// mergeSeverity raises the item severity for the closed facts of the record.
// Error stays first, then warning, then unknown, then info.
func mergeSeverity(base evidence.Severity, attrs map[string]any, expiryWarning bool) evidence.Severity {
	if base == evidence.SeverityError {
		return base
	}
	if authorized, ok := attrs["authorized"].(bool); ok && !authorized {
		return evidence.SeverityWarning
	}
	if expiryWarning {
		return evidence.SeverityWarning
	}
	if base == evidence.SeverityWarning {
		return base
	}
	if base == evidence.SeverityUnknown || attrs["key_expiry"] == "unknown" {
		return evidence.SeverityUnknown
	}
	return evidence.SeverityInfo
}

// osLabel maps the upstream os text to a closed label. Unknown text never
// reaches the evidence.
func osLabel(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return ""
	case "linux":
		return "linux"
	case "windows":
		return "windows"
	case "macos", "macosx", "macos x":
		return "macos"
	case "ios":
		return "ios"
	case "android":
		return "android"
	case "freebsd":
		return "freebsd"
	case "openbsd":
		return "openbsd"
	case "solaris":
		return "solaris"
	default:
		return "other"
	}
}

// missingItem gives the explicit outcome of one configured device that the
// complete list does not contain.
func (c *Client) missingItem(serviceID, deviceID string, collected, retrieved time.Time) evidence.Item {
	summary, _ := redaction.Truncate("tailscale device absent from the device list", summaryMax)
	return evidence.Item{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   serviceID,
		Source:      Kind,
		SourceID:    c.deviceSourceID(deviceID),
		Kind:        evidence.KindResourceState,
		ObservedAt:  collected,
		RetrievedAt: retrieved,
		Summary:     summary,
		Severity:    evidence.SeverityUnknown,
		Attributes: map[string]any{
			"device":            deviceID,
			"state":             "missing",
			"found":             false,
			"source_time_known": false,
		},
		Freshness: evidence.FreshnessMissing,
		Untrusted: true,
	}
}

// parseTime reads the RFC3339 timestamps of the control API.
func parseTime(value string) (time.Time, bool) {
	parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(value))
	if err != nil {
		return time.Time{}, false
	}
	return parsed.UTC(), true
}

// deviceSourceID gives a keyed opaque id for one configured device
// identifier. The raw identifier stays out of the source_id.
func (c *Client) deviceSourceID(deviceID string) string {
	c.keyOnce.Do(func() {
		c.key = make([]byte, 32)
		if _, err := rand.Read(c.key); err != nil {
			sum := sha256.Sum256([]byte("tailscale:" + c.DestName))
			c.key = sum[:]
		}
	})
	mac := hmac.New(sha256.New, c.key)
	_, _ = mac.Write([]byte(deviceID))
	return "device_" + hex.EncodeToString(mac.Sum(nil)[:16])
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}
