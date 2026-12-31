package mcpserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
)

const (
	authWiringToken    = "wiring-bearer-token-0123456789"
	authWiringUser     = "monitoring"
	authWiringPassword = "wiring-read-only-pass"
	authWiringSecret   = "11111111-2222-3333-4444-555555555555"
)

// authProbe records the requests of a local fixture server.
type authProbe struct {
	mu       sync.Mutex
	requests int
	headers  []http.Header
	paths    []string
	queries  []string
}

func (p *authProbe) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.requests
}

func newAuthProbe(t *testing.T, body string) (*httptest.Server, *authProbe) {
	t.Helper()
	probe := &authProbe{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probe.mu.Lock()
		probe.requests++
		probe.headers = append(probe.headers, r.Header.Clone())
		probe.paths = append(probe.paths, r.URL.Path)
		probe.queries = append(probe.queries, r.URL.RawQuery)
		probe.mu.Unlock()
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	return server, probe
}

// newAuthApp makes an App for one gatus source with the given source block.
func newAuthApp(t *testing.T, sourceBlock, baseURL string, logWriter io.Writer) (*App, error) {
	t.Helper()
	raw := fmt.Sprintf(`version: 1
limits:
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  gatus:
    kind: gatus
    base_url: %s
%s
services:
  - id: api
    sources:
      gatus: { source: gatus, endpoint_key: api }
`, baseURL, sourceBlock)
	cfg, err := config.Parse([]byte(raw))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(logWriter, nil))
	return NewApp(cfg, logger, audit.New(io.Discard))
}

func okEndpointBody() string {
	return `[{"name":"api","group":"lab","key":"api","results":[` +
		`{"success":true,"status":200,"timestamp":"2026-07-25T02:12:00Z"}]}]`
}

func TestAuthSchemeBearerReachesSourceHeader(t *testing.T) {
	t.Setenv("AUTH_WIRING_TOKEN", authWiringToken)
	server, probe := newAuthProbe(t, okEndpointBody())
	app, err := newAuthApp(t, "    auth:\n      scheme: bearer\n      token_env: AUTH_WIRING_TOKEN", server.URL, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	_, out, err := app.toolServiceStatus(context.Background(), nil, serviceIDIn{ServiceID: "api"})
	if err != nil {
		t.Fatal(err)
	}
	if probe.count() != 1 {
		t.Fatalf("upstream requests=%d", probe.count())
	}
	probe.mu.Lock()
	gotAuth := probe.headers[0].Get("Authorization")
	gotPath := probe.paths[0]
	gotQuery := probe.queries[0]
	probe.mu.Unlock()
	if gotAuth != "Bearer "+authWiringToken {
		t.Fatalf("upstream Authorization=%q", gotAuth)
	}
	if gotPath != "/api/v1/endpoints/statuses" {
		t.Fatalf("upstream path=%q", gotPath)
	}
	if gotQuery != "" {
		t.Fatalf("upstream query=%q", gotQuery)
	}
	payload, _ := json.Marshal(out)
	if bytes.Contains(payload, []byte(authWiringToken)) {
		t.Fatalf("tool output disclosed the token: %s", payload)
	}
}

func TestAuthSchemeBasicSendsDerivedFormAndRedactsEcho(t *testing.T) {
	t.Setenv("AUTH_WIRING_PASSWORD", authWiringPassword)
	pair := authWiringUser + ":" + authWiringPassword
	encoded := base64.StdEncoding.EncodeToString([]byte(pair))
	// The upstream echoes the credential in an error string. This is hostile
	// replay text, so the evidence must show a redaction marker only.
	body := `[{"name":"api","group":"lab","key":"api","results":[{"success":false,"status":401,` +
		`"timestamp":"2026-07-25T02:12:00Z","errors":["pair=` + pair + `","b64=` + encoded + `"]}]}]`
	server, probe := newAuthProbe(t, body)
	app, err := newAuthApp(t, "    auth:\n      scheme: basic\n      username: "+authWiringUser+
		"\n      password_env: AUTH_WIRING_PASSWORD", server.URL, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	_, out, err := app.toolServiceStatus(context.Background(), nil, serviceIDIn{ServiceID: "api"})
	if err != nil {
		t.Fatal(err)
	}
	probe.mu.Lock()
	gotAuth := probe.headers[0].Get("Authorization")
	probe.mu.Unlock()
	if gotAuth != "Basic "+encoded {
		t.Fatalf("upstream Authorization=%q", gotAuth)
	}
	payload, _ := json.Marshal(out)
	if bytes.Contains(payload, []byte(authWiringPassword)) ||
		bytes.Contains(payload, []byte(pair)) || bytes.Contains(payload, []byte(encoded)) {
		t.Fatalf("tool output disclosed a credential form: %s", payload)
	}
	if !bytes.Contains(payload, []byte("[REDACTED]")) {
		t.Fatalf("tool output has no redaction marker: %s", payload)
	}
}

func TestAuthSchemeCacheHitKeepsOneUpstreamRead(t *testing.T) {
	t.Setenv("AUTH_WIRING_TOKEN", authWiringToken)
	server, probe := newAuthProbe(t, okEndpointBody())
	app, err := newAuthApp(t, "    auth:\n      scheme: header\n      header: X-Api-Key\n      token_env: AUTH_WIRING_TOKEN", server.URL, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, _, err := app.toolServiceStatus(context.Background(), nil, serviceIDIn{ServiceID: "api"}); err != nil {
			t.Fatal(err)
		}
	}
	if probe.count() != 1 {
		t.Fatalf("expected one upstream read for one credential, got %d", probe.count())
	}
	stats := app.HTTP.Stats()
	if stats.Hits != 1 || stats.Misses != 1 {
		t.Fatalf("cache hits=%d misses=%d", stats.Hits, stats.Misses)
	}
	probe.mu.Lock()
	defer probe.mu.Unlock()
	for i, header := range probe.headers {
		if value := header.Get("X-Api-Key"); value != authWiringToken {
			t.Fatalf("request %d X-Api-Key=%q", i, value)
		}
		if _, ok := header["Authorization"]; ok {
			t.Fatalf("request %d set Authorization", i)
		}
	}
}

func TestNewAppAuthFailureMakesNoRequest(t *testing.T) {
	server, probe := newAuthProbe(t, okEndpointBody())
	app, err := newAuthApp(t, "    auth:\n      scheme: bearer\n      token_env: AUTH_WIRING_ABSENT", server.URL, io.Discard)
	if err == nil {
		t.Fatal("NewApp accepted an empty credential environment variable")
	}
	if app != nil {
		t.Fatal("NewApp gave an App after a credential failure")
	}
	if probe.count() != 0 {
		t.Fatalf("a request occurred before the credential check: %d", probe.count())
	}
	if !strings.Contains(err.Error(), "auth") {
		t.Fatalf("error does not name the auth block: %v", err)
	}
}

func TestAuthSchemeSecretFileFailureMakesNoRequest(t *testing.T) {
	server, probe := newAuthProbe(t, okEndpointBody())
	// The file is absent. The reference passes the parse check, so startup
	// must refuse it before a client can send a request.
	missing := t.TempDir() + "/absent-token"
	app, err := newAuthApp(t, "    auth:\n      scheme: bearer\n      token_file: "+missing, server.URL, io.Discard)
	if err == nil {
		t.Fatal("NewApp accepted an absent secret file")
	}
	if app != nil || probe.count() != 0 {
		t.Fatalf("app=%v requests=%d", app, probe.count())
	}
}

func TestAuthSchemeStartupLogHasNoCredential(t *testing.T) {
	t.Setenv("AUTH_WIRING_TOKEN", authWiringToken)
	server, _ := newAuthProbe(t, okEndpointBody())
	var logBuffer bytes.Buffer
	app, err := newAuthApp(t, "    auth:\n      scheme: bearer\n      token_env: AUTH_WIRING_TOKEN", server.URL, &logBuffer)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.toolServiceStatus(context.Background(), nil, serviceIDIn{ServiceID: "api"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logBuffer.String(), authWiringToken) {
		t.Fatalf("startup log disclosed the token: %s", logBuffer.String())
	}
}

// A hostile upstream can return the request header in a body, an error page, or
// a redirect. No form can reach a tool result, the doctor report, the log, or
// the audit log, and the credential must not reach the redirect target.
func TestAuthSchemeHostileUpstreamDisclosesNothing(t *testing.T) {
	const secret = `wiring<p"ss/w+rd>~`
	pair := authWiringUser + ":" + secret
	quoted, err := json.Marshal(secret)
	if err != nil {
		t.Fatal(err)
	}
	forms := map[string]string{
		"password":        secret,
		"pair":            pair,
		"base64":          base64.StdEncoding.EncodeToString([]byte(pair)),
		"unpadded base64": base64.RawStdEncoding.EncodeToString([]byte(pair)),
		"base64url":       base64.RawURLEncoding.EncodeToString([]byte(pair)),
		"query escape":    url.QueryEscape(secret),
		"json escape":     strings.Trim(string(quoted), `"`),
	}
	echo := make([]string, 0, len(forms))
	for _, form := range forms {
		echo = append(echo, "echo="+form)
	}
	errorList, err := json.Marshal(echo)
	if err != nil {
		t.Fatal(err)
	}
	evidenceBody := `[{"name":"api","group":"lab","key":"api","results":[{"success":false,"status":401,` +
		`"timestamp":"2026-07-25T02:12:00Z","errors":` + string(errorList) + `}]}]`

	other, otherProbe := newAuthProbe(t, okEndpointBody())
	for name, respond := range map[string]http.HandlerFunc{
		"evidence": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, evidenceBody)
		},
		"error page": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, r.Header.Get("Authorization")+strings.Join(echo, " "))
		},
		"malformed body": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, r.Header.Get("Authorization")+strings.Join(echo, " "))
		},
		"redirect": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL+"/?echo="+url.QueryEscape(r.Header.Get("Authorization")), http.StatusTemporaryRedirect)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AUTH_WIRING_PASSWORD", secret)
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				respond(w, r)
			}))
			defer server.Close()
			var logs bytes.Buffer
			app, err := newAuthApp(t, "    auth:\n      scheme: basic\n      username: "+authWiringUser+
				"\n      password_env: AUTH_WIRING_PASSWORD", server.URL, &logs)
			if err != nil {
				t.Fatal(err)
			}
			app.Audit = audit.New(&logs)
			var output strings.Builder
			encoder := json.NewEncoder(&output)
			encoder.SetEscapeHTML(false)
			_, out, toolErr := app.toolServiceStatus(context.Background(), nil, serviceIDIn{ServiceID: "api"})
			if err := encoder.Encode(out); err != nil {
				t.Fatal(err)
			}
			if err := encoder.Encode(app.Doctor(context.Background())); err != nil {
				t.Fatal(err)
			}
			_, _ = fmt.Fprintln(&output, toolErr, logs.String())
			if requests.Load() == 0 {
				t.Fatal("the fixture received no request")
			}
			for form, value := range forms {
				escaped, _ := json.Marshal(value)
				if strings.Contains(output.String(), value) || strings.Contains(output.String(), strings.Trim(string(escaped), `"`)) {
					t.Errorf("output disclosed the %s form: %s", form, output.String())
				}
			}
		})
	}
	if otherProbe.count() != 0 {
		t.Fatalf("the redirect target received %d requests", otherProbe.count())
	}
}

// The local fixture shows the exact request header of every scheme. Two schemes
// have no adapter yet, so this test drives the locked client directly.
func TestAuthSchemeHeaderFixtureCoversEveryScheme(t *testing.T) {
	encodedBasic := base64.StdEncoding.EncodeToString([]byte(authWiringUser + ":" + authWiringPassword))
	cases := []struct {
		name       string
		block      string
		envName    string
		envValue   string
		wantHeader string
		wantValue  string
		secrets    []string
	}{
		{
			name:       "bearer",
			block:      "      scheme: bearer\n      token_env: AUTH_WIRING_TOKEN\n",
			envName:    "AUTH_WIRING_TOKEN",
			envValue:   authWiringToken,
			wantHeader: "Authorization",
			wantValue:  "Bearer " + authWiringToken,
			secrets:    []string{authWiringToken},
		},
		{
			name: "basic",
			block: "      scheme: basic\n      username: " + authWiringUser +
				"\n      password_env: AUTH_WIRING_PASSWORD\n",
			envName:    "AUTH_WIRING_PASSWORD",
			envValue:   authWiringPassword,
			wantHeader: "Authorization",
			wantValue:  "Basic " + encodedBasic,
			secrets:    []string{authWiringPassword, authWiringUser + ":" + authWiringPassword, encodedBasic},
		},
		{
			name:       "header",
			block:      "      scheme: header\n      header: X-Api-Key\n      token_env: AUTH_WIRING_TOKEN\n",
			envName:    "AUTH_WIRING_TOKEN",
			envValue:   authWiringToken,
			wantHeader: "X-Api-Key",
			wantValue:  authWiringToken,
			secrets:    []string{authWiringToken},
		},
		{
			name:       "pve_api_token",
			block:      "      scheme: pve_api_token\n      token_id: monitoring@pve!readonly\n      secret_env: AUTH_WIRING_SECRET\n",
			envName:    "AUTH_WIRING_SECRET",
			envValue:   authWiringSecret,
			wantHeader: "Authorization",
			wantValue:  "PVEAPIToken=monitoring@pve!readonly=" + authWiringSecret,
			secrets:    []string{authWiringSecret, "monitoring@pve!readonly=" + authWiringSecret},
		},
		{
			name:       "pbs_api_token",
			block:      "      scheme: pbs_api_token\n      token_id: backup@pbs!client1\n      secret_env: AUTH_WIRING_SECRET\n",
			envName:    "AUTH_WIRING_SECRET",
			envValue:   authWiringSecret,
			wantHeader: "Authorization",
			wantValue:  "PBSAPIToken backup@pbs!client1:" + authWiringSecret,
			secrets:    []string{authWiringSecret, "backup@pbs!client1:" + authWiringSecret},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.envName, tc.envValue)
			server, probe := newAuthProbe(t, `{"ok":true}`)
			raw := fmt.Sprintf(`version: 1
sources:
  src:
    kind: gatus
    base_url: %s
    auth:
%s`, server.URL, tc.block)
			cfg, err := config.Parse([]byte(raw))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			headers, secrets, err := config.SourceAuth(cfg.Sources["src"])
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.secrets {
				found := false
				for _, got := range secrets {
					if got == want {
						found = true
					}
				}
				if !found {
					t.Fatalf("secret form %q is not registered: %v", want, secrets)
				}
			}
			client := httpx.NewLockedClient(httpx.Options{Timeout: 60 * time.Second})
			if err := client.RegisterDestination("src", server.URL); err != nil {
				t.Fatal(err)
			}
			resp, _, err := client.Get(context.Background(), "src", "/probe", headers)
			if err != nil {
				if strings.Contains(err.Error(), tc.envValue) {
					t.Fatalf("error disclosed the credential: %v", err)
				}
				t.Fatal(err)
			}
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			probe.mu.Lock()
			defer probe.mu.Unlock()
			if got := probe.headers[0].Get(tc.wantHeader); got != tc.wantValue {
				t.Fatalf("%s=%q, want %q", tc.wantHeader, got, tc.wantValue)
			}
			if probe.paths[0] != "/probe" || probe.queries[0] != "" {
				t.Fatalf("request path=%q query=%q", probe.paths[0], probe.queries[0])
			}
		})
	}
}
