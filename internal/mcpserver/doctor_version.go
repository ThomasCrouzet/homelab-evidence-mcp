package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// DoctorVersion gives the optional upstream version check of one source. The
// doctor fills it only when the source sets version_route. The status and the
// reason use the source outcome vocabulary of the evidence model.
type DoctorVersion struct {
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Error   string `json:"error,omitempty"`
	Version string `json:"version,omitempty"`
}

// upstreamVersionRe matches a reported upstream version string. It rejects
// whitespace, separators, and control characters, so a hostile body cannot
// smuggle text into the report.
var upstreamVersionRe = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._+-]{0,63}$`)

// checkSourceVersion runs the opt-in version route of one source. The request
// goes through the same locked client, the same registered destination, and
// the same headers as the adapter reads of the source, so it cannot change
// the destination, the method, or the credential scope. The existing source
// limits and the per-source timeout bound it. The outcome uses the source
// outcome vocabulary, and every error text is redacted. The read bypasses the
// source cache, because the report has no freshness field for the version.
func (a *App) checkSourceVersion(ctx context.Context, name string, src config.Source) DoctorVersion {
	client := a.httpBySource[name]
	if client == nil {
		return DoctorVersion{Status: "error", Reason: "upstream_error", Error: "version check client is unavailable"}
	}
	var parsed string
	outcome, _ := a.RunSource(ctx, name, evidence.SourceKind(src.Kind), func(sctx context.Context) ([]evidence.Item, error) {
		// LockedClient.Get closes the body before it gives the response.
		resp, body, err := client.Get(httpx.WithoutStore(sctx), name, src.VersionRoute, a.headersBySource[name]) //nolint:bodyclose
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("version route returned HTTP %d", resp.StatusCode)
		}
		version, err := parseVersionBody(body)
		if err != nil {
			return nil, err
		}
		parsed = version
		return nil, nil
	})
	result := DoctorVersion{Status: outcome.Status, Reason: outcome.Reason, Error: outcome.Error}
	if outcome.Status == "ok" && parsed != "" {
		// The version string is upstream data. Redact and size-limit it
		// before it reaches the report.
		cleaned, _, _ := redaction.ApplyAndTruncate(a.Redact, parsed, 64)
		result.Version = cleaned
	}
	return result
}

// parseVersionBody extracts the upstream version from a version route body.
// It accepts a JSON object with a top-level "version" or "Version" string
// field, or a plain text body. Every other shape is malformed. The error
// text names no body content, so it cannot leak upstream data.
func parseVersionBody(body []byte) (string, error) {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return "", errors.New("version route returned an empty body")
	}
	candidate := trimmed
	if strings.HasPrefix(trimmed, "{") {
		var fields map[string]any
		if err := json.Unmarshal(body, &fields); err != nil {
			return "", errors.New("version route returned malformed JSON")
		}
		candidate = ""
		for _, key := range []string{"version", "Version"} {
			if value, ok := fields[key].(string); ok && value != "" {
				candidate = value
				break
			}
		}
		if candidate == "" {
			return "", errors.New("version route JSON has no version string")
		}
	}
	candidate = strings.TrimSpace(candidate)
	if !upstreamVersionRe.MatchString(candidate) {
		return "", errors.New("version route returned an invalid version string")
	}
	return candidate, nil
}
