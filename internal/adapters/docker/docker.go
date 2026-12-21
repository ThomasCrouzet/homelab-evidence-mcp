// Package docker contains the GET-only Docker Engine adapter.
package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// Client gets container data through GET /containers/json.
type Client struct {
	HTTP     *httpx.LockedClient
	DestName string
	Headers  map[string]string
	Redact   *redaction.Engine
	Now      func() time.Time
	// APIVersion adds an explicit /vX.Y Engine API prefix to read routes.
	APIVersion string
}

// ErrAmbiguousContainer reports more than one container that matches a name.
var ErrAmbiguousContainer = errors.New("docker container selection is ambiguous")

// containerSummary holds only the Docker fields used.
type containerSummary struct {
	ID      string            `json:"Id"`
	Names   []string          `json:"Names"`
	Image   string            `json:"Image"`
	State   string            `json:"State"`
	Status  string            `json:"Status"`
	Labels  map[string]string `json:"Labels"`
	Created int64             `json:"Created"`
}

// Status gives the state selected for containerName.
func (c *Client) Status(ctx context.Context, serviceID, containerName string) (evidence.Item, error) {
	requestedAt := c.now()
	list, observedAt, err := c.list(ctx, requestedAt)
	if err != nil {
		return evidence.Item{}, err
	}
	retrievedAt := c.now()
	ct, ok, err := findContainer(list, containerName)
	if err != nil {
		return evidence.Item{}, err
	}
	if !ok {
		cleanName, redactions, truncated := redaction.ApplyAndTruncate(c.Redact, containerName, 256)
		return evidence.Item{
			ID:          evidence.NewOpaqueID("ev"),
			ServiceID:   serviceID,
			Source:      evidence.SourceDocker,
			SourceID:    cleanName,
			Kind:        evidence.KindContainer,
			ObservedAt:  observedAt,
			RetrievedAt: retrievedAt,
			Summary:     "docker container not found in list",
			Severity:    evidence.SeverityUnknown,
			Attributes: map[string]any{
				"container_name": cleanName,
				"found":          false,
			},
			Truncated:         truncated,
			RedactionsApplied: redactions,
			Freshness:         evidence.FreshnessMissing,
		}, nil
	}
	return c.itemFrom(serviceID, ct, observedAt, retrievedAt), nil
}

// Evidence gives the current state. The list API gives no history.
func (c *Client) Evidence(ctx context.Context, serviceID, containerName string) ([]evidence.Item, error) {
	item, err := c.Status(ctx, serviceID, containerName)
	if err != nil {
		return nil, err
	}
	return []evidence.Item{item}, nil
}

func (c *Client) list(ctx context.Context, fallback time.Time) ([]containerSummary, time.Time, error) {
	// all=true includes stopped containers. The name filter stays local.
	prefix := ""
	if v := strings.TrimSpace(c.APIVersion); v != "" {
		if !strings.HasPrefix(v, "v") {
			v = "v" + v
		}
		prefix = "/" + v
	}
	path := prefix + "/containers/json?" + url.Values{"all": {"true"}}.Encode()
	// LockedClient.Get closes the body before it gives the response.
	resp, body, err := c.HTTP.Get(ctx, c.DestName, path, c.Headers) //nolint:bodyclose
	if err != nil {
		return nil, time.Time{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, time.Time{}, fmt.Errorf("docker HTTP %d", resp.StatusCode)
	}
	var list []containerSummary
	if err := json.Unmarshal(body, &list); err != nil {
		// Give a decode error instead of an incorrect empty list.
		return nil, time.Time{}, fmt.Errorf("docker decode: invalid JSON")
	}
	if list == nil {
		return nil, time.Time{}, fmt.Errorf("docker decode: expected container array")
	}
	return list, httpx.CollectionTime(resp, fallback), nil
}

// findContainer chooses one container. Exact case wins over case folding, and
// a canonical Names[0] entry wins over an alias. More than one distinct
// container in the winning stage is ambiguous.
func findContainer(list []containerSummary, want string) (containerSummary, bool, error) {
	want = strings.TrimSpace(want)
	if want == "" {
		return containerSummary{}, false, nil
	}
	want = strings.TrimPrefix(want, "/")
	for _, fold := range []bool{false, true} {
		for _, canonical := range []bool{true, false} {
			matched := map[string]int{}
			for index, c := range list {
				names := c.Names
				if canonical {
					if len(names) == 0 {
						continue
					}
					names = names[:1]
				} else {
					if len(names) <= 1 {
						continue
					}
					names = names[1:]
				}
				for _, name := range names {
					if nameEqual(name, want, fold) {
						key := strings.TrimSpace(c.ID)
						if key == "" {
							key = fmt.Sprintf("#%d", index)
						}
						matched[key] = index
						break
					}
				}
			}
			if len(matched) == 0 {
				continue
			}
			if len(matched) > 1 {
				return containerSummary{}, false, ErrAmbiguousContainer
			}
			for _, index := range matched {
				return list[index], true, nil
			}
		}
	}
	return containerSummary{}, false, nil
}

func nameEqual(name, want string, fold bool) bool {
	name = strings.TrimPrefix(strings.TrimSpace(name), "/")
	if fold {
		name = strings.ToLower(name)
		want = strings.ToLower(want)
	}
	return name == want
}

func (c *Client) itemFrom(serviceID string, ct containerSummary, observedAt, retrievedAt time.Time) evidence.Item {
	state, stateRedactions := c.Redact.ApplyLower(strings.TrimSpace(ct.State))
	primary, nameRedactions := "", 0
	if len(ct.Names) > 0 {
		primary, nameRedactions = c.cleanName(ct.Names[0])
	}
	var sev evidence.Severity
	rawSummary := fmt.Sprintf("docker container %s state=%s", primary, state)
	switch state {
	case "running":
		sev = evidence.SeverityInfo
	case "restarting":
		sev = evidence.SeverityWarning
		rawSummary = fmt.Sprintf("docker container %s state=restarting (%s)", primary, ct.Status)
	case "exited", "dead":
		sev = evidence.SeverityError
		rawSummary = fmt.Sprintf("docker container %s state=%s (%s)", primary, state, ct.Status)
	case "paused", "created":
		sev = evidence.SeverityWarning
	default:
		sev = evidence.SeverityUnknown
	}

	health := healthFromStatus(ct.Status)
	readiness := "unproven"
	switch health {
	case "unhealthy":
		sev = evidence.SeverityError
		readiness = "unhealthy"
		rawSummary = fmt.Sprintf("docker container %s state=%s health=unhealthy", primary, state)
	case "starting":
		// Docker defines starting as not yet ready. Runtime state stays running,
		// but readiness is not proven.
		if sev == evidence.SeverityInfo {
			sev = evidence.SeverityWarning
		}
		readiness = "starting"
		rawSummary = fmt.Sprintf("docker container %s state=%s health=starting", primary, state)
	case "healthy":
		readiness = "ready"
	}

	name, nameCut := redaction.Truncate(primary, 256)
	stateClean, stateCut := redaction.Truncate(state, 64)
	statusClean, statusRedactions, statusCut := redaction.ApplyAndTruncate(c.Redact, ct.Status, 256)
	imageClean, imageRedactions, imageCut := redaction.ApplyAndTruncate(c.Redact, ct.Image, 256)
	names, namesRedactions, namesCut := c.cleanNames(ct.Names)
	// The summary shows the name and the state too.
	redactions := 2*nameRedactions + 2*stateRedactions + statusRedactions + imageRedactions + namesRedactions
	truncated := nameCut || stateCut || statusCut || imageCut || namesCut

	attrs := map[string]any{
		"container_name": name,
		"names":          names,
		"state":          stateClean,
		"status":         statusClean,
		"image":          imageClean,
		"found":          true,
		// The list API does not show the last state change. observed_at is the collection time.
		"snapshot": true,
	}
	if health != "" {
		attrs["health"] = health
	}
	attrs["health_readiness"] = readiness
	// Give only labels with keys in the allowlist.
	if v := safeLabel(ct.Labels, "com.docker.compose.service"); v != "" {
		clean, n, cut := redaction.ApplyAndTruncate(c.Redact, v, 128)
		redactions += n
		truncated = truncated || cut
		attrs["compose_service"] = clean
	}
	if v := safeLabel(ct.Labels, "com.docker.compose.project"); v != "" {
		clean, n, cut := redaction.ApplyAndTruncate(c.Redact, v, 128)
		redactions += n
		truncated = truncated || cut
		attrs["compose_project"] = clean
	}

	// Created is container creation time, not last state change.
	// Keep that date as an attribute and timestamp the snapshot at collection.
	if ct.Created > 0 {
		attrs["created_at"] = time.Unix(ct.Created, 0).UTC().Format(time.RFC3339)
	}
	sum, summaryRedactions, summaryCut := redaction.ApplyAndTruncate(c.Redact, rawSummary, 512)
	redactions += summaryRedactions
	truncated = truncated || summaryCut
	return evidence.Item{
		ID:                evidence.NewOpaqueID("ev"),
		ServiceID:         serviceID,
		Source:            evidence.SourceDocker,
		SourceID:          name,
		Kind:              evidence.KindContainer,
		ObservedAt:        observedAt,
		RetrievedAt:       retrievedAt,
		Summary:           sum,
		Severity:          sev,
		Attributes:        attrs,
		Truncated:         truncated,
		RedactionsApplied: redactions,
		Freshness:         evidence.ComputeFreshness(observedAt, retrievedAt),
	}
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

// cleanName redacts one container name and gives it in lower case without the
// initial slash.
func (c *Client) cleanName(name string) (string, int) {
	return c.Redact.ApplyLower(strings.TrimPrefix(strings.TrimSpace(name), "/"))
}

func (c *Client) cleanNames(names []string) ([]string, int, bool) {
	count := len(names)
	truncated := false
	if count > 32 {
		count = 32
		truncated = true
	}
	out := make([]string, 0, count)
	redactions := 0
	for _, name := range names[:count] {
		clean, n := c.cleanName(name)
		clean, cut := redaction.Truncate(clean, 128)
		redactions += n
		truncated = truncated || cut
		out = append(out, clean)
	}
	return out, redactions, truncated
}

func healthFromStatus(status string) string {
	ls := strings.ToLower(status)
	switch {
	case strings.Contains(ls, "(healthy)"):
		return "healthy"
	case strings.Contains(ls, "(unhealthy)"):
		return "unhealthy"
	case strings.Contains(ls, "(health: starting)"):
		return "starting"
	}
	return ""
}

func safeLabel(labels map[string]string, key string) string {
	if labels == nil {
		return ""
	}
	return labels[key]
}
