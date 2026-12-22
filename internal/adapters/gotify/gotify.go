// Package gotify reads the stored message history of one Gotify application.
//
// The adapter sends GET /application/{id}/message only. It never calls
// GET /application, which returns application tokens, and it never follows the
// next URL of the response. It uses the checked integer cursor in
// paging.since and builds each request itself.
package gotify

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

// Kind is the source kind of the adapter.
const Kind evidence.SourceKind = "gotify"

// The read uses at most PageLimit messages per request and at most MaxPages
// requests. The server accepts a limit of 1 to 200.
const (
	PageLimit = 200
	MaxPages  = 5
)

const (
	defaultMaxLineBytes = 2048
	defaultMaxItems     = 200
	summaryMaxRunes     = 200
	priorityMin         = 0
	priorityMax         = 10
)

// Binding is the resolved configuration of one read.
type Binding struct {
	ApplicationID  int
	IncludeTitle   bool
	IncludeMessage bool
	// Retention is the operator-stated retention span of the server. Zero
	// means that no retention was stated, so every read is retention limited.
	Retention time.Duration
}

// Result reports the items and the losses of one window read.
type Result struct {
	Items []evidence.Item
	// Discarded counts records that violate the response model. A record of
	// another application is discarded too.
	Discarded int
	// UnknownTime counts records with a missing, invalid, or out-of-range
	// date.
	UnknownTime int
	// Overlap reports a repeated message id across or within pages.
	Overlap bool
	// Truncated reports that the page budget or the item budget cut the read
	// while the server reported more stored messages.
	Truncated bool
	// Partial reports a later page that failed or a response without its
	// required paging object.
	Partial bool
	// PaginationUnverified reports a cursor that did not go down or that did
	// not match the last returned message.
	PaginationUnverified bool
	// WalkStoppedByDate reports that the walk stopped because the oldest date
	// of a page is before the window start, while the server reported more
	// pages.
	WalkStoppedByDate bool
	// ReachedEnd reports that the server reported no further page.
	ReachedEnd bool
	// RetentionLimited reports that the window can exceed the retention.
	RetentionLimited bool
	Pages            int
}

// Client reads one Gotify server through the locked HTTP client.
type Client struct {
	HTTP         *httpx.LockedClient
	DestName     string
	Headers      map[string]string
	Redact       *redaction.Engine
	Now          func() time.Time
	MaxItems     int
	MaxLineBytes int

	keyOnce sync.Once
	key     []byte
}

// statusError holds the reason code of an HTTP failure. The message never
// contains a body or a name that only the upstream supplies.
type statusError struct {
	code   int
	reason string
	msg    string
}

func (e *statusError) Error() string { return e.msg }

// Reason gives the closed reason code of the outcome.
func (e *statusError) Reason() string { return e.reason }

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

func (c *Client) maxLineBytes() int {
	if c.MaxLineBytes > 0 {
		return c.MaxLineBytes
	}
	return defaultMaxLineBytes
}

func (c *Client) maxItems() int {
	if c.MaxItems > 0 {
		return c.MaxItems
	}
	return defaultMaxItems
}

func (c *Client) redact(s string) (string, int) {
	if c.Redact == nil {
		return redaction.SanitizeControl(s), 0
	}
	return c.Redact.Apply(s)
}

// severityForPriority maps the stored integer priority of one message.
//
// Gotify stores the integer that the sender supplied, or the application
// default. The Gotify clients present priorities 0 to 10. Bands: 0 to 3 gives
// info, 4 to 8 gives warning, and 9 to 10 gives error. A value outside 0 to 10
// gives unknown with priority_valid false.
func severityForPriority(priority int) (evidence.Severity, bool) {
	switch {
	case priority < priorityMin || priority > priorityMax:
		return evidence.SeverityUnknown, false
	case priority <= 3:
		return evidence.SeverityInfo, true
	case priority <= 8:
		return evidence.SeverityWarning, true
	default:
		return evidence.SeverityError, true
	}
}

// uintFrom reads a JSON number that must be a plain non-negative integer.
func uintFrom(number *json.Number) (uint64, bool) {
	if number == nil {
		return 0, false
	}
	raw := number.String()
	if raw == "" || strings.ContainsAny(raw, ".eE+-") {
		return 0, false
	}
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

// intFrom reads a JSON number that must be a plain integer.
func intFrom(number *json.Number) (int64, bool) {
	if number == nil {
		return 0, false
	}
	raw := number.String()
	if raw == "" || strings.ContainsAny(raw, ".eE+") {
		return 0, false
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

// parseSourceTime reads the RFC 3339 date that the server encoder writes. It
// rejects a year outside 1 to 9999.
func parseSourceTime(raw string) (time.Time, bool) {
	ts, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false
	}
	if ts.Year() < 1 || ts.Year() > 9999 {
		return time.Time{}, false
	}
	return ts.UTC(), true
}

// rawPage is the PagedMessages envelope of the server.
type rawPage struct {
	Paging   *rawPaging         `json:"paging"`
	Messages *[]json.RawMessage `json:"messages"`
}

// rawPaging is the Paging object of the server.
type rawPaging struct {
	Next  *string      `json:"next"`
	Size  *json.Number `json:"size"`
	Since *json.Number `json:"since"`
	Limit *json.Number `json:"limit"`
}

// rawMessage is one MessageExternal record. The extras field is always
// dropped, so the struct does not name it.
type rawMessage struct {
	ID       *json.Number `json:"id"`
	AppID    *json.Number `json:"appid"`
	Message  *string      `json:"message"`
	Title    *string      `json:"title"`
	Priority *json.Number `json:"priority"`
	Date     *string      `json:"date"`
}

// record is one validated message of a page.
type record struct {
	id            uint64
	ts            time.Time
	title         string
	message       string
	priority      int
	priorityOK    bool
	priorityGiven bool
}

// Window reads the stored messages of the bound application in one time
// window. The walk moves backwards with the paging.since cursor.
func (c *Client) Window(ctx context.Context, serviceID string, binding Binding, start, end time.Time) (Result, error) {
	var result Result
	now := c.now()
	result.RetentionLimited = binding.Retention <= 0 || start.Before(now.Add(-binding.Retention))
	if binding.ApplicationID < 1 {
		return result, errors.New("gotify application id is required")
	}
	if !start.Before(end) {
		return result, errors.New("invalid time window")
	}
	maxLineBytes := c.maxLineBytes()
	appID := uint64(binding.ApplicationID)
	ctx = httpx.WithoutStore(ctx)
	seen := make(map[uint64]bool)
	var items []evidence.Item
	var since uint64
	order := 0
	pageIndex := 0

pages:
	for {
		query := url.Values{}
		query.Set("limit", strconv.Itoa(PageLimit))
		if since > 0 {
			query.Set("since", strconv.FormatUint(since, 10))
		}
		path := "/application/" + strconv.FormatUint(appID, 10) + "/message?" + query.Encode()
		resp, body, err := c.HTTP.Get(ctx, c.DestName, path, c.Headers) //nolint:bodyclose
		result.Pages = pageIndex + 1
		if err != nil && !errors.Is(err, httpx.ErrBodyTooLarge) {
			if pageIndex == 0 {
				return result, err
			}
			result.Partial = true
			break pages
		}
		if resp == nil {
			if pageIndex == 0 {
				if err != nil {
					return result, err
				}
				return result, errors.New("gotify: no response")
			}
			result.Partial = true
			break pages
		}
		switch {
		case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
			if pageIndex == 0 {
				return result, &statusError{
					code:   resp.StatusCode,
					reason: "authentication_failed",
					msg:    fmt.Sprintf("gotify authentication failed with HTTP %d", resp.StatusCode),
				}
			}
			result.Partial = true
			break pages
		case resp.StatusCode == http.StatusNotFound:
			if pageIndex == 0 {
				return result, &statusError{
					code:   http.StatusNotFound,
					reason: "unmatched_binding",
					msg:    "gotify application is not found with HTTP 404",
				}
			}
			result.Partial = true
			break pages
		case resp.StatusCode != http.StatusOK:
			if pageIndex == 0 {
				return result, &statusError{
					code:   resp.StatusCode,
					reason: "upstream_error",
					msg:    fmt.Sprintf("gotify returned HTTP %d", resp.StatusCode),
				}
			}
			result.Partial = true
			break pages
		}

		var page rawPage
		if decodeErr := json.Unmarshal(body, &page); decodeErr != nil || page.Messages == nil {
			if pageIndex == 0 {
				return result, errors.New("gotify decode: invalid response")
			}
			result.Partial = true
			break pages
		}
		records := *page.Messages

		var cursor uint64
		pagingOK := false
		if page.Paging != nil {
			_, sizeOK := uintFrom(page.Paging.Size)
			_, limitOK := uintFrom(page.Paging.Limit)
			sinceValue, sinceOK := uintFrom(page.Paging.Since)
			if sizeOK && limitOK && sinceOK {
				cursor = sinceValue
				pagingOK = true
			}
		}
		if !pagingOK {
			// The paging object is required. Without it, coverage cannot be
			// verified. The records that are valid stay evidence.
			result.Partial = true
		}

		var lastID uint64
		lastValid := false
		var oldest time.Time
		for _, raw := range records {
			var m rawMessage
			if unmarshalErr := json.Unmarshal(raw, &m); unmarshalErr != nil {
				result.Discarded++
				lastValid = false
				continue
			}
			id, okID := uintFrom(m.ID)
			if !okID || id == 0 {
				result.Discarded++
				lastValid = false
				continue
			}
			lastID, lastValid = id, true
			recordApp, okApp := uintFrom(m.AppID)
			if !okApp || recordApp != appID {
				result.Discarded++
				continue
			}
			if m.Message == nil {
				result.Discarded++
				continue
			}
			if m.Date == nil {
				result.Discarded++
				result.UnknownTime++
				continue
			}
			ts, okTime := parseSourceTime(*m.Date)
			if !okTime {
				result.Discarded++
				result.UnknownTime++
				continue
			}
			priority := 0
			priorityGiven := false
			priorityOK := false
			if m.Priority != nil {
				priorityGiven = true
				value, okPriority := intFrom(m.Priority)
				if !okPriority || value < -1<<31 || value > 1<<31-1 {
					result.Discarded++
					continue
				}
				priority = int(value)
				_, priorityOK = severityForPriority(priority)
			}
			if since > 0 && id >= since {
				result.Discarded++
				continue
			}
			if seen[id] {
				result.Overlap = true
				continue
			}
			seen[id] = true
			if oldest.IsZero() || ts.Before(oldest) {
				oldest = ts
			}
			if ts.Before(start) || ts.After(end) {
				continue
			}
			title := ""
			if m.Title != nil {
				title = *m.Title
			}
			item := c.itemFrom(serviceID, binding, record{
				id:            id,
				ts:            ts,
				title:         title,
				message:       *m.Message,
				priority:      priority,
				priorityOK:    priorityOK,
				priorityGiven: priorityGiven,
			}, now, maxLineBytes, order)
			items = append(items, item)
			order++
		}

		stop := false
		switch {
		case !pagingOK:
			stop = true
		case cursor == 0:
			if page.Paging.Next != nil && *page.Paging.Next != "" {
				result.PaginationUnverified = true
			} else {
				result.ReachedEnd = true
			}
			stop = true
		case (since > 0 && cursor >= since) || len(records) == 0 || !lastValid || lastID != cursor:
			// A cursor that does not go down, or that does not name the last
			// returned message, stops the read as partial.
			result.PaginationUnverified = true
			stop = true
		case pageIndex+1 >= MaxPages:
			// The page budget ends before the server reports the end.
			result.Truncated = true
			stop = true
		case !oldest.IsZero() && oldest.Before(start):
			result.WalkStoppedByDate = true
			stop = true
		default:
			since = cursor
		}
		if stop {
			break pages
		}
		pageIndex++
	}

	if max := c.maxItems(); len(items) > max {
		kept, cut := evidence.KeepNewest(items, max)
		items = kept
		result.Truncated = result.Truncated || cut
	}
	result.Items = items
	return result, nil
}

// itemFrom builds one notification item. Free text stays out unless the
// binding opts in.
func (c *Client) itemFrom(serviceID string, binding Binding, r record, now time.Time, maxLineBytes, order int) evidence.Item {
	attrs := map[string]any{
		"application_id":    binding.ApplicationID,
		"source_time_known": true,
		"source_zone_known": true,
	}
	if r.priorityGiven {
		attrs["priority"] = r.priority
	}
	if !r.priorityOK {
		attrs["priority_valid"] = false
	}
	titleText, titleRedactions, titleCut := "", 0, false
	messageText, messageRedactions, messageCut := "", 0, false
	if binding.IncludeTitle {
		titleText, titleRedactions, titleCut = c.cleanText(r.title, maxLineBytes)
		attrs["title"] = titleText
	}
	if binding.IncludeMessage {
		messageText, messageRedactions, messageCut = c.cleanText(r.message, maxLineBytes)
		attrs["message"] = messageText
	}
	summary := ""
	switch {
	case titleText != "" && messageText != "":
		summary = titleText + ": " + messageText
	case titleText != "":
		summary = titleText
	case messageText != "":
		summary = messageText
	case r.priorityGiven:
		summary = fmt.Sprintf("gotify notification priority=%d", r.priority)
	default:
		summary = "gotify notification with unknown priority"
	}
	summaryCut := false
	if len([]rune(summary)) > summaryMaxRunes {
		summary, summaryCut = redaction.Truncate(summary, summaryMaxRunes)
	}
	severity := evidence.SeverityUnknown
	if r.priorityOK {
		severity, _ = severityForPriority(r.priority)
	}
	return evidence.Item{
		ID:                evidence.NewOpaqueID("ev"),
		ServiceID:         serviceID,
		Source:            Kind,
		SourceID:          c.keyedID("gotify", binding.ApplicationID, r.id),
		Kind:              evidence.KindNotification,
		ObservedAt:        r.ts,
		RetrievedAt:       now,
		Summary:           summary,
		Severity:          severity,
		Attributes:        attrs,
		Truncated:         titleCut || messageCut || summaryCut,
		RedactionsApplied: titleRedactions + messageRedactions,
		Freshness:         evidence.ComputeFreshness(r.ts, now),
		Order:             order,
	}
}

// cleanText removes control characters, applies redaction, neutralizes
// instruction-like text, and bounds the byte length.
func (c *Client) cleanText(raw string, maxBytes int) (string, int, bool) {
	cleaned := redaction.SanitizeControl(raw)
	cleaned, redactions := c.redact(cleaned)
	cleaned = redaction.NeutralizeInstructionLike(cleaned)
	cleaned, cut := redaction.TruncateBytes(cleaned, maxBytes)
	return cleaned, redactions, cut
}

// keyedID gives a stable opaque id for an upstream identifier that only the
// server supplies. The adapter keeps the raw message id out of the evidence.
func (c *Client) keyedID(prefix string, appID int, messageID uint64) string {
	c.keyOnce.Do(func() {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			sum := sha256.Sum256([]byte(fmt.Sprintf("%p/%d", c, c.now().UnixNano())))
			key = sum[:]
		}
		c.key = key
	})
	mac := hmac.New(sha256.New, c.key)
	_, _ = mac.Write([]byte("gotify\x00" + strconv.Itoa(appID) + "\x00" + strconv.FormatUint(messageID, 10)))
	return prefix + "_" + hex.EncodeToString(mac.Sum(nil))[:20]
}
