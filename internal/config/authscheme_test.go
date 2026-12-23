package config

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
	"github.com/google/jsonschema-go/jsonschema"
	"gopkg.in/yaml.v3"
)

const (
	authTestGatusURL = "https://gatus.example.internal"
	authTestPassword = "read-only-pass-42"
	authTestToken    = "read-only-token-0123456789"
	authTestSecret   = "11111111-2222-3333-4444-555555555555"
)

func authSourceYAML(name, block string) []byte {
	return []byte(`
version: 1
sources:
  ` + name + `:
    kind: gatus
    base_url: ` + authTestGatusURL + `
    auth:
` + block + `
services: []
`)
}

func mustParseAuth(t *testing.T, raw []byte) Source {
	t.Helper()
	cfg, err := Parse(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return cfg.Sources["main"]
}

func wantHeader(t *testing.T, headers map[string]string, name, value string) {
	t.Helper()
	if got := headers[name]; got != value {
		t.Fatalf("%s=%q, want %q", name, got, value)
	}
}

func TestAuthScheme_BearerHeader(t *testing.T) {
	t.Setenv("AUTH_TEST_TOKEN", authTestToken)
	src := mustParseAuth(t, authSourceYAML("main", "      scheme: bearer\n      token_env: AUTH_TEST_TOKEN\n"))
	if src.Auth == nil || src.Auth.Scheme != AuthSchemeBearer {
		t.Fatalf("auth=%+v", src.Auth)
	}
	headers, secrets, err := SourceAuth(src)
	if err != nil {
		t.Fatal(err)
	}
	wantHeader(t, headers, "Authorization", "Bearer "+authTestToken)
	if !slices.Contains(secrets, authTestToken) {
		t.Fatalf("raw token is not registered for redaction: %v", secrets)
	}
	if !slices.Contains(secrets, "Bearer "+authTestToken) {
		t.Fatalf("derived bearer value is not registered: %v", secrets)
	}
}

func TestAuthScheme_BasicHeader(t *testing.T) {
	t.Setenv("AUTH_TEST_PASSWORD", authTestPassword)
	src := mustParseAuth(t, authSourceYAML("main", "      scheme: basic\n      username: monitoring\n      password_env: AUTH_TEST_PASSWORD\n"))
	headers, secrets, err := SourceAuth(src)
	if err != nil {
		t.Fatal(err)
	}
	pair := "monitoring:" + authTestPassword
	encoded := base64.StdEncoding.EncodeToString([]byte(pair))
	wantHeader(t, headers, "Authorization", "Basic "+encoded)
	for _, want := range []string{authTestPassword, pair, encoded, "Basic " + encoded} {
		if !slices.Contains(secrets, want) {
			t.Fatalf("missing derived form %q in %v", want, secrets)
		}
	}
}

func TestAuthScheme_CustomHeader(t *testing.T) {
	t.Setenv("AUTH_TEST_TOKEN", authTestToken)
	src := mustParseAuth(t, authSourceYAML("main", "      scheme: header\n      header: X-Api-Key\n      token_env: AUTH_TEST_TOKEN\n"))
	headers, secrets, err := SourceAuth(src)
	if err != nil {
		t.Fatal(err)
	}
	wantHeader(t, headers, "X-Api-Key", authTestToken)
	if _, ok := headers["Authorization"]; ok {
		t.Fatalf("custom header scheme set Authorization: %v", headers)
	}
	if !slices.Contains(secrets, authTestToken) {
		t.Fatalf("token is not registered: %v", secrets)
	}
}

// The Proxmox VE documentation gives Authorization: PVEAPIToken=USER@REALM!TOKENID=UUID.
// See https://pve.proxmox.com/wiki/Proxmox_VE_API.
func TestAuthScheme_PVEAPITokenHeader(t *testing.T) {
	t.Setenv("AUTH_TEST_SECRET", authTestSecret)
	src := mustParseAuth(t, authSourceYAML("main", "      scheme: pve_api_token\n      token_id: monitoring@pve!readonly\n      secret_env: AUTH_TEST_SECRET\n"))
	headers, secrets, err := SourceAuth(src)
	if err != nil {
		t.Fatal(err)
	}
	wantHeader(t, headers, "Authorization", "PVEAPIToken=monitoring@pve!readonly="+authTestSecret)
	for _, want := range []string{authTestSecret, "monitoring@pve!readonly=" + authTestSecret} {
		if !slices.Contains(secrets, want) {
			t.Fatalf("missing derived form %q in %v", want, secrets)
		}
	}
}

// The Proxmox Backup Server documentation gives method PBSAPIToken with the
// value TOKENID:TOKENSECRET.
// See https://pbs.proxmox.com/docs/user-management.html.
func TestAuthScheme_PBSAPITokenHeader(t *testing.T) {
	t.Setenv("AUTH_TEST_SECRET", authTestSecret)
	src := mustParseAuth(t, authSourceYAML("main", "      scheme: pbs_api_token\n      token_id: backup@pbs!client1\n      secret_env: AUTH_TEST_SECRET\n"))
	headers, secrets, err := SourceAuth(src)
	if err != nil {
		t.Fatal(err)
	}
	wantHeader(t, headers, "Authorization", "PBSAPIToken backup@pbs!client1:"+authTestSecret)
	if !slices.Contains(secrets, "backup@pbs!client1:"+authTestSecret) {
		t.Fatalf("joined token is not registered: %v", secrets)
	}
}

func TestAuthScheme_SecretFromOwnerOnlyFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte(authTestToken+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	src := mustParseAuth(t, authSourceYAML("main", "      scheme: bearer\n      token_file: "+p+"\n"))
	_, _, err := SourceAuth(src)
	if err == nil || !strings.Contains(err.Error(), "group or world") {
		t.Fatalf("world readable secret file accepted: %v", err)
	}
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	src = mustParseAuth(t, authSourceYAML("main", "      scheme: bearer\n      token_file: "+p+"\n"))
	headers, _, err := SourceAuth(src)
	if err != nil {
		t.Fatal(err)
	}
	wantHeader(t, headers, "Authorization", "Bearer "+authTestToken)
}

func TestAuthScheme_RejectsIncompleteConfiguration(t *testing.T) {
	cases := []struct {
		name  string
		block string
		want  string
	}{
		{"missing scheme", "      token_env: AUTH_TEST_TOKEN\n", "scheme"},
		{"unknown scheme", "      scheme: digest\n      token_env: AUTH_TEST_TOKEN\n", "must be bearer"},
		{"bearer without source", "      scheme: bearer\n", "token_env"},
		{"bearer with two sources", "      scheme: bearer\n      token_env: AUTH_TEST_TOKEN\n      token_file: /run/secrets/token\n", "only one"},
		{"bearer with invalid env name", "      scheme: bearer\n      token_env: not-a-name\n", "invalid environment variable name"},
		{"bearer with blank file", "      scheme: bearer\n      token_file: \"   \"\n", "must not be blank"},
		{"basic without username", "      scheme: basic\n      password_env: AUTH_TEST_PASSWORD\n", "username"},
		{"basic without password", "      scheme: basic\n      username: monitoring\n", "password_env"},
		{"basic with colon in username", "      scheme: basic\n      username: \"mon:itoring\"\n      password_env: AUTH_TEST_PASSWORD\n", "colon"},
		{"header without name", "      scheme: header\n      token_env: AUTH_TEST_TOKEN\n", "header"},
		{"header with reserved name", "      scheme: header\n      header: Host\n      token_env: AUTH_TEST_TOKEN\n", "reserved"},
		{"pve without token id", "      scheme: pve_api_token\n      secret_env: AUTH_TEST_SECRET\n", "token_id"},
		{"pve with bad token id", "      scheme: pve_api_token\n      token_id: readonly\n      secret_env: AUTH_TEST_SECRET\n", "token_id"},
		{"pve with separator in token id", "      scheme: pve_api_token\n      token_id: monitoring@pve!read=only\n      secret_env: AUTH_TEST_SECRET\n", "token_id"},
		{"pbs with colon in token id", "      scheme: pbs_api_token\n      token_id: \"backup@pbs!client:1\"\n      secret_env: AUTH_TEST_SECRET\n", "token_id"},
		{"pbs without secret", "      scheme: pbs_api_token\n      token_id: backup@pbs!client1\n", "secret_env"},
		{"bearer with unused password", "      scheme: bearer\n      token_env: AUTH_TEST_TOKEN\n      password_env: AUTH_TEST_PASSWORD\n", "not used"},
		{"bearer with unused header", "      scheme: bearer\n      token_env: AUTH_TEST_TOKEN\n      header: X-Api-Key\n", "not used"},
		{"bearer with unused username", "      scheme: bearer\n      token_env: AUTH_TEST_TOKEN\n      username: monitoring\n", "not used"},
		{"basic with unused token id", "      scheme: basic\n      username: monitoring\n      password_env: AUTH_TEST_PASSWORD\n      token_id: monitoring@pve!readonly\n", "not used"},
		{"pve with unused username", "      scheme: pve_api_token\n      token_id: monitoring@pve!readonly\n      secret_env: AUTH_TEST_SECRET\n      username: monitoring\n", "not used"},
	}
	t.Setenv("AUTH_TEST_TOKEN", authTestToken)
	t.Setenv("AUTH_TEST_PASSWORD", authTestPassword)
	t.Setenv("AUTH_TEST_SECRET", authTestSecret)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(authSourceYAML("main", tc.block))
			if err == nil {
				t.Fatalf("configuration accepted: %s", tc.block)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

func TestAuthScheme_RejectsLiteralSecret(t *testing.T) {
	literal := "literal-secret-value-9876"
	cases := map[string]string{
		"bearer": "      scheme: bearer\n      token: " + literal + "\n",
		"basic":  "      scheme: basic\n      username: monitoring\n      password: " + literal + "\n",
		"pve":    "      scheme: pve_api_token\n      token_id: monitoring@pve!readonly\n      secret: " + literal + "\n",
	}
	for name, block := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(authSourceYAML("main", block))
			if err == nil {
				t.Fatal("literal secret accepted")
			}
			if !strings.Contains(err.Error(), "literal secrets are not allowed") {
				t.Fatalf("error does not refuse a literal secret: %v", err)
			}
			if strings.Contains(err.Error(), literal) {
				t.Fatalf("error disclosed the literal secret: %v", err)
			}
		})
	}
}

func TestParse_RejectsAuthWithLegacyTokenFields(t *testing.T) {
	t.Setenv("AUTH_TEST_TOKEN", authTestToken)
	for name, legacy := range map[string]string{
		"token_env":    "    token_env: AUTH_TEST_TOKEN\n",
		"token_file":   "    token_file: /run/secrets/legacy\n",
		"token_header": "    token_header: X-Api-Key\n",
	} {
		t.Run(name, func(t *testing.T) {
			raw := []byte(`
version: 1
sources:
  main:
    kind: gatus
    base_url: ` + authTestGatusURL + `
` + legacy + `    auth:
      scheme: bearer
      token_env: AUTH_TEST_TOKEN
services: []
`)
			_, err := Parse(raw)
			if err == nil {
				t.Fatalf("auth with legacy %s accepted", name)
			}
			if !strings.Contains(err.Error(), "mutually exclusive") {
				t.Fatalf("error does not state the conflict: %v", err)
			}
		})
	}
}

func TestParse_RejectsAuthSchemeHeaderCollision(t *testing.T) {
	t.Setenv("AUTH_TEST_TOKEN", authTestToken)
	raw := []byte(`
version: 1
sources:
  main:
    kind: gatus
    base_url: ` + authTestGatusURL + `
    headers:
      x-api-key: static-value
    auth:
      scheme: header
      header: X-Api-Key
      token_env: AUTH_TEST_TOKEN
services: []
`)
	_, err := Parse(raw)
	if err == nil {
		t.Fatal("header collision accepted")
	}
	if !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("error does not state the conflict: %v", err)
	}
	if strings.Contains(err.Error(), "static-value") {
		t.Fatalf("error disclosed the static value: %v", err)
	}
}

func TestSourceAuth_RejectsMissingEnvironmentValue(t *testing.T) {
	src := mustParseAuth(t, authSourceYAML("main", "      scheme: bearer\n      token_env: AUTH_TEST_ABSENT\n"))
	if _, _, err := SourceAuth(src); err == nil {
		t.Fatal("empty environment value accepted")
	}
}

func TestSourceAuth_RefusesUnusableSecretWithoutDisclosure(t *testing.T) {
	bearer := "      scheme: bearer\n      token_env: AUTH_TEST_SECRET\n"
	basic := "      scheme: basic\n      username: monitoring\n      password_env: AUTH_TEST_SECRET\n"
	pbs := "      scheme: pbs_api_token\n      token_id: backup@pbs!client1\n      secret_env: AUTH_TEST_SECRET\n"
	cases := []struct{ name, block, value, want string }{
		{"space in token", bearer, "token with a space", "must not contain spaces"},
		{"control character", pbs, "token\x07value", "control characters"},
		{"too long", basic, strings.Repeat("longpass", 600), "4096"},
		// A short exact redaction rule removes unrelated evidence.
		{"short token", bearer, "abc1234", "at least 8"},
		{"short password", basic, "abc1234", "at least 8"},
		{"short secret", pbs, "abc1234", "at least 8"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AUTH_TEST_SECRET", tc.value)
			_, _, err := SourceAuth(mustParseAuth(t, authSourceYAML("main", tc.block)))
			if err == nil {
				t.Fatal("unusable secret accepted")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not mention %q", err, tc.want)
			}
			if strings.Contains(err.Error(), tc.value) {
				t.Fatalf("error disclosed the secret: %v", err)
			}
		})
	}
}

// The minimum length applies to the auth block only. An existing source with
// the token fields and a short token must continue to start.
func TestSourceAuth_LegacyShortTokenStillAccepted(t *testing.T) {
	t.Setenv("AUTH_TEST_TOKEN", "abc")
	headers, secrets, err := SourceAuth(Source{Kind: "gatus", TokenEnv: "AUTH_TEST_TOKEN"})
	if err != nil {
		t.Fatal(err)
	}
	wantHeader(t, headers, "Authorization", "Bearer abc")
	if !slices.Contains(secrets, "abc") {
		t.Fatal("legacy token is not registered")
	}
}

func TestSourceAuth_LegacyTokenBehaviourUnchanged(t *testing.T) {
	t.Setenv("AUTH_TEST_TOKEN", authTestToken)
	src := mustParseAuth(t, authSourceYAML("main", "      scheme: bearer\n      token_env: AUTH_TEST_TOKEN\n"))
	// Remove the auth block to model an existing adapter configuration.
	legacy := Source{Kind: src.Kind, BaseURL: src.BaseURL, TokenEnv: "AUTH_TEST_TOKEN"}
	headers, secrets, err := SourceAuth(legacy)
	if err != nil {
		t.Fatal(err)
	}
	wantHeader(t, headers, "Authorization", "Bearer "+authTestToken)
	if !slices.Contains(secrets, authTestToken) {
		t.Fatalf("legacy token is not registered: %v", secrets)
	}
	if base := AuthHeaders(Source{Kind: "healthchecks"}, "ro-token"); base["X-Api-Key"] != "ro-token" {
		t.Fatalf("legacy default header changed: %v", base)
	}
}

func TestParse_HealthchecksRequiresCredential(t *testing.T) {
	const source = "version: 1\nsources:\n  hc:\n    kind: healthchecks\n    base_url: https://healthchecks.example.internal\n"
	for name, auth := range map[string]string{
		"no credential": "",
		"null block":    "    auth:\n",
		"empty block":   "    auth: {}\n",
		"scheme only":   "    auth: { scheme: header, header: X-Api-Key }\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(source + auth)); err == nil {
				t.Fatal("healthchecks source without a credential accepted")
			}
		})
	}
	cfg, err := Parse([]byte(source + "    auth: { scheme: header, header: X-Api-Key, token_env: AUTH_TEST_TOKEN }\n"))
	if err != nil {
		t.Fatalf("healthchecks with an auth block refused: %v", err)
	}
	t.Setenv("AUTH_TEST_TOKEN", "")
	if _, _, err := SourceAuth(cfg.Sources["hc"]); err == nil {
		t.Fatal("healthchecks source with an empty credential accepted")
	}
	t.Setenv("AUTH_TEST_TOKEN", authTestToken)
	headers, _, err := SourceAuth(cfg.Sources["hc"])
	if err != nil {
		t.Fatal(err)
	}
	wantHeader(t, headers, "X-Api-Key", authTestToken)
}

// A literal credential in place of the block or of a reference must not reach
// the YAML error text.
func TestParse_YAMLErrorNeverContainsLiteralSecret(t *testing.T) {
	const source = "version: 1\nsources:\n  main:\n    kind: gatus\n    base_url: " + authTestGatusURL + "\n"
	for name, block := range map[string]string{
		"scalar block":     "    auth: hunter2\n",
		"long scalar":      "    auth: hunter2-and-more-text\n",
		"unknown anchor":   "    auth: { scheme: basic, username: u, password: *hunter2 }\n",
		"secret as key":    "    auth: { hunter2 }\n",
		"sequence literal": "    auth: { scheme: bearer, token: [hunter2] }\n",
		"scalar limits":    "limits: hunter2\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(source + block))
			if err == nil {
				t.Fatal("configuration accepted")
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Fatalf("error disclosed the literal secret: %v", err)
			}
		})
	}
}

func TestAuthScheme_RedactionCoversEverySecretForm(t *testing.T) {
	// The value changes in each encoding below, so an exact rule for the plain
	// value cannot match the encoded forms.
	const secret = `p"a<s\s/w+o&rd?>~~1`
	t.Setenv("AUTH_TEST_SECRET", secret)
	pair := "monitoring:" + secret
	cases := []struct {
		name, block string
		joined      []string
	}{
		{"bearer", "      scheme: bearer\n      token_env: AUTH_TEST_SECRET\n", nil},
		{"header", "      scheme: header\n      header: X-Api-Key\n      token_env: AUTH_TEST_SECRET\n", nil},
		{"basic", "      scheme: basic\n      username: monitoring\n      password_env: AUTH_TEST_SECRET\n", []string{
			pair,
			base64.StdEncoding.EncodeToString([]byte(pair)),
			base64.RawStdEncoding.EncodeToString([]byte(pair)),
			base64.URLEncoding.EncodeToString([]byte(pair)),
			base64.RawURLEncoding.EncodeToString([]byte(pair)),
			url.QueryEscape(base64.StdEncoding.EncodeToString([]byte(pair))),
		}},
		{"pve", "      scheme: pve_api_token\n      token_id: monitoring@pve!readonly\n      secret_env: AUTH_TEST_SECRET\n", []string{"monitoring@pve!readonly=" + secret}},
		{"pbs", "      scheme: pbs_api_token\n      token_id: backup@pbs!client1\n      secret_env: AUTH_TEST_SECRET\n", []string{"backup@pbs!client1:" + secret}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, secrets, err := SourceAuth(mustParseAuth(t, authSourceYAML("main", tc.block)))
			if err != nil {
				t.Fatal(err)
			}
			rules := make([]redaction.Rule, 0, len(secrets))
			for _, s := range secrets {
				rules = append(rules, redaction.Rule{Exact: s})
			}
			eng, err := redaction.New(rules)
			if err != nil {
				t.Fatal(err)
			}
			asJSON, err := json.Marshal(secret)
			if err != nil {
				t.Fatal(err)
			}
			forms := append([]string{
				secret,
				url.QueryEscape(secret),
				url.PathEscape(secret),
				strings.Trim(string(asJSON), `"`),
				strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(secret),
			}, tc.joined...)
			for _, form := range forms {
				if out, _ := eng.Apply("upstream said " + form + " end"); out != "upstream said [REDACTED] end" {
					t.Errorf("form %q gives %q", form, out)
				}
			}
		})
	}
}

// resolveAuthSchema loads the shipped schema for editor validation checks.
func resolveAuthSchema(t *testing.T) *jsonschema.Resolved {
	t.Helper()
	raw, err := os.ReadFile("../../config.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("schema JSON: %v", err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatalf("schema does not resolve: %v", err)
	}
	return resolved
}

// validateSchema parses YAML and validates the value against the schema.
func validateSchema(resolved *jsonschema.Resolved, raw []byte) error {
	var doc any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return err
	}
	asJSON, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	var value any
	if err := json.Unmarshal(asJSON, &value); err != nil {
		return err
	}
	return resolved.Validate(value)
}

// The shipped schema and the runtime parser must give the same verdict. The
// schemaGap cases need a comparison that the schema does not express.
func TestAuthScheme_SchemaRuntimeParity(t *testing.T) {
	resolved := resolveAuthSchema(t)
	cases := []struct {
		name, extra, auth string
		ok, schemaGap     bool
	}{
		{name: "bearer", auth: "{ scheme: bearer, token_env: A }", ok: true},
		{name: "basic", auth: "{ scheme: basic, username: monitoring, password_file: /run/secrets/p }", ok: true},
		{name: "header", auth: "{ scheme: header, header: X-Api-Key, token_env: A }", ok: true},
		{name: "pve", auth: "{ scheme: pve_api_token, token_id: monitoring@pve!readonly, secret_env: A }", ok: true},
		{name: "pbs", auth: "{ scheme: pbs_api_token, token_id: backup@pbs!client1, secret_file: /run/secrets/p }", ok: true},
		{name: "directory user", auth: "{ scheme: pve_api_token, token_id: jo@corp.example@ldap!ro, secret_env: A }", ok: true},
		{name: "null block", auth: ""},
		{name: "empty block", auth: "{}"},
		{name: "scalar block", auth: "bearer"},
		{name: "unknown key", auth: "{ scheme: bearer, token_env: A, realm: x }"},
		{name: "duplicate key", auth: "{ scheme: bearer, token_env: A, token_env: B }"},
		{name: "upper-case scheme", auth: "{ scheme: Bearer, token_env: A }"},
		{name: "padded scheme", auth: "{ scheme: ' bearer ', token_env: A }"},
		{name: "literal with reference", auth: "{ scheme: bearer, token_env: A, token: x }"},
		{name: "empty literal", auth: "{ scheme: bearer, token_env: A, token: '' }"},
		{name: "two references", auth: "{ scheme: bearer, token_env: A, token_file: /x }"},
		{name: "empty reference", auth: "{ scheme: bearer, token_env: '', token_file: /x }"},
		{name: "null reference", auth: "{ scheme: bearer, token_env: A, token_file: }"},
		{name: "invalid environment name", auth: "{ scheme: bearer, token_env: not-a-name }"},
		{name: "numeric username", auth: "{ scheme: basic, username: 12, password_env: A }"},
		{name: "blank file", auth: "{ scheme: bearer, token_file: '  ' }"},
		{name: "control character in file", auth: "{ scheme: bearer, token_file: \"/x\\ty\" }"},
		{name: "unused header", auth: "{ scheme: bearer, token_env: A, header: X-A }"},
		{name: "unused empty header", auth: "{ scheme: bearer, token_env: A, header: '' }"},
		{name: "unused username", auth: "{ scheme: pve_api_token, token_id: a@b!c, secret_env: A, username: u }"},
		{name: "unused token id", auth: "{ scheme: basic, username: u, password_env: A, token_id: a@b!c }"},
		{name: "unused password", auth: "{ scheme: header, header: X-A, token_env: A, password_env: B }"},
		{name: "missing username", auth: "{ scheme: basic, password_env: A }"},
		{name: "colon in username", auth: "{ scheme: basic, username: 'a:b', password_env: A }"},
		{name: "control character in username", auth: "{ scheme: basic, username: \"a\\tb\", password_env: A }"},
		{name: "long username", auth: "{ scheme: basic, username: " + strings.Repeat("u", 257) + ", password_env: A }"},
		{name: "padded header", auth: "{ scheme: header, header: ' X-A ', token_env: A }"},
		{name: "token id without realm", auth: "{ scheme: pve_api_token, token_id: x!y, secret_env: A }"},
		{name: "token id with empty parts", auth: "{ scheme: pve_api_token, token_id: '!@', secret_env: A }"},
		{name: "token id with space", auth: "{ scheme: pbs_api_token, token_id: 'a b@pbs!c', secret_env: A }"},
		{name: "token id with equals sign", auth: "{ scheme: pve_api_token, token_id: 'a@b!c=d', secret_env: A }"},
		{name: "token id with colon", auth: "{ scheme: pbs_api_token, token_id: 'a@b!c:d', secret_env: A }"},
		{name: "legacy token_env", extra: "token_env: A", auth: "{ scheme: bearer, token_env: A }"},
		{name: "legacy token_file", extra: "token_file: /x", auth: "{ scheme: bearer, token_env: A }"},
		{name: "legacy token_header", extra: "token_header: X-A", auth: "{ scheme: bearer, token_env: A }"},
		{name: "reserved header", auth: "{ scheme: header, header: Host, token_env: A }", schemaGap: true},
		{name: "static header collision", extra: "headers: { x-a: b }", auth: "{ scheme: header, header: X-A, token_env: A }", schemaGap: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte("version: 1\nsources:\n  main:\n    kind: gatus\n    base_url: " + authTestGatusURL +
				"\n    " + tc.extra + "\n    auth: " + tc.auth + "\n")
			if _, err := Parse(raw); (err == nil) != tc.ok {
				t.Errorf("runtime error=%v, want accepted=%v", err, tc.ok)
			}
			if err := validateSchema(resolved, raw); (err == nil) != (tc.ok || tc.schemaGap) {
				t.Errorf("schema error=%v, want accepted=%v", err, tc.ok || tc.schemaGap)
			}
		})
	}
}

// TestSourceAuth_LegacyTokenRegistersEscapedForms detects a legacy token whose
// encoded copy survives redaction.
func TestSourceAuth_LegacyTokenRegistersEscapedForms(t *testing.T) {
	token := "a/b+c" + "=def"
	t.Setenv("AUTH_TEST_TOKEN", token)
	_, secrets, err := SourceAuth(Source{Kind: "gatus", TokenEnv: "AUTH_TEST_TOKEN"})
	if err != nil {
		t.Fatal(err)
	}
	for _, form := range []string{token, url.QueryEscape(token), url.PathEscape(token)} {
		if !slices.Contains(secrets, form) {
			t.Fatalf("the form %q is not registered: %v", form, secrets)
		}
	}
	rules := make([]redaction.Rule, 0, len(secrets))
	for _, form := range secrets {
		rules = append(rules, redaction.Rule{Exact: form})
	}
	eng, err := redaction.New(rules)
	if err != nil {
		t.Fatal(err)
	}
	line := "GET /api/v1/" + url.QueryEscape(token) + "/x 200"
	if out, _ := eng.Apply(line); strings.Contains(out, url.QueryEscape(token)) {
		t.Fatalf("the encoded form survives redaction: %q", out)
	}
	// A short token must not make an empty form.
	t.Setenv("AUTH_TEST_TOKEN", "abc")
	_, secrets, err = SourceAuth(Source{Kind: "gatus", TokenEnv: "AUTH_TEST_TOKEN"})
	if err != nil {
		t.Fatal(err)
	}
	for _, form := range secrets {
		if form == "" {
			t.Fatalf("a short token made an empty form: %v", secrets)
		}
	}
}
