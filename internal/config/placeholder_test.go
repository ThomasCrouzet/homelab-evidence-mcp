package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSourceAuth_RejectsTemplatePlaceholder proves that a credential value
// left as a placeholder of an embedded template fails clearly. The error gives
// the configuration path of the credential and never its value. The check
// covers the literal environment variable name, the name in angle brackets,
// and a value behind an authentication scheme prefix.
func TestSourceAuth_RejectsTemplatePlaceholder(t *testing.T) {
	placeholders := []string{
		"REPLACE_ME", "replace-me", "Replace-Me", "REPLACE-ME",
		"LOKI_TOKEN", "<LOKI_TOKEN>", "Bearer LOKI_TOKEN", "Bearer <LOKI_TOKEN>",
		"basic PROXMOX_TOKEN_SECRET", "Bearer\tLOKI_TOKEN",
	}
	tests := []struct {
		name, block, field string
	}{
		{"bearer environment", "      scheme: bearer\n      token_env: AUTH_TEST_SECRET\n", "token_env"},
		{"basic environment", "      scheme: basic\n      username: monitoring\n      password_env: AUTH_TEST_SECRET\n", "password_env"},
		{"proxmox environment", "      scheme: pve_api_token\n      token_id: monitoring@pve!reader\n      secret_env: AUTH_TEST_SECRET\n", "secret_env"},
	}
	for _, tc := range tests {
		for _, placeholder := range placeholders {
			t.Run(tc.name+"/"+placeholder, func(t *testing.T) {
				t.Setenv("AUTH_TEST_SECRET", placeholder)
				_, _, err := SourceAuth(mustParseAuth(t, authSourceYAML("main", tc.block)))
				if err == nil {
					t.Fatalf("placeholder %q accepted", placeholder)
				}
				if !strings.Contains(err.Error(), "template placeholder") {
					t.Fatalf("error %q does not state a template placeholder", err)
				}
				if !strings.Contains(err.Error(), tc.field) {
					t.Fatalf("error %q does not name %s", err, tc.field)
				}
				if strings.Contains(err.Error(), placeholder) {
					t.Fatalf("error disclosed the placeholder: %v", err)
				}
			})
		}
	}
}

func TestSourceAuth_RejectsPlaceholderFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("Bearer <PBS_TOKEN_SECRET>\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := mustParseAuth(t, authSourceYAML("main", "      scheme: bearer\n      token_file: "+path+"\n"))
	_, _, err := SourceAuth(src)
	if err == nil {
		t.Fatal("placeholder file accepted")
	}
	if !strings.Contains(err.Error(), "token_file") || !strings.Contains(err.Error(), "template placeholder") {
		t.Fatalf("error %q does not name token_file and the placeholder rule", err)
	}
	if strings.Contains(err.Error(), "PBS_TOKEN_SECRET") {
		t.Fatalf("error disclosed the placeholder: %v", err)
	}
}

func TestResolveToken_RejectsTemplatePlaceholder(t *testing.T) {
	for _, placeholder := range []string{"LOKI_TOKEN", "<LOKI_TOKEN>", "Bearer LOKI_TOKEN", "bearer <LOKI_TOKEN>", "replace_me"} {
		t.Run(placeholder, func(t *testing.T) {
			t.Setenv("AUTH_TEST_SECRET", placeholder)
			_, err := ResolveToken(Source{TokenEnv: "AUTH_TEST_SECRET"})
			if err == nil {
				t.Fatalf("placeholder %q accepted", placeholder)
			}
			if !strings.Contains(err.Error(), "token_env") || !strings.Contains(err.Error(), "template placeholder") {
				t.Fatalf("error %q does not name token_env and the placeholder rule", err)
			}
			if strings.Contains(err.Error(), placeholder) {
				t.Fatalf("error disclosed the placeholder: %v", err)
			}
		})
	}
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("<LOKI_TOKEN>\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := ResolveToken(Source{TokenFile: path})
	if err == nil || !strings.Contains(err.Error(), "token_file") || !strings.Contains(err.Error(), "template placeholder") {
		t.Fatalf("token file error %v does not name token_file and the placeholder rule", err)
	}
}

// TestResolveToken_AcceptsRealCredentialBehindScheme proves that another
// value behind a scheme prefix is a real credential. The prefix is stripped
// for the placeholder check only. The token itself stays unchanged.
func TestResolveToken_AcceptsRealCredentialBehindScheme(t *testing.T) {
	for _, value := range []string{"Bearer <TOKEN>", "Bearer <loki_token>", "basic <abc12345>"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("AUTH_TEST_SECRET", value)
			got, err := ResolveToken(Source{TokenEnv: "AUTH_TEST_SECRET"})
			if err != nil || got != value {
				t.Fatalf("ResolveToken(%q)=%q error=%v", value, got, err)
			}
		})
	}
}

// TestSourceAuth_AcceptsRealCredentialsInAngleBrackets proves that the check
// refuses the exact placeholders of the embedded templates only. Another
// value in angle brackets is a real credential.
func TestSourceAuth_AcceptsRealCredentialsInAngleBrackets(t *testing.T) {
	for _, value := range []string{
		"REPLACE_ME_NOW", "not<wrapped>", "<wrapped", "wrapped>", "ME_REPLACE",
		"<abc12345>", "<AUTH_TOKEN>", "<p@ssw0rd>", "<loki_token>", "loki_token",
		"<LOKI_TOKEN_X>",
	} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("AUTH_TEST_SECRET", value)
			src := mustParseAuth(t, authSourceYAML("main", "      scheme: bearer\n      token_env: AUTH_TEST_SECRET\n"))
			if _, _, err := SourceAuth(src); err != nil {
				t.Fatalf("value %q refused: %v", value, err)
			}
		})
	}
}
