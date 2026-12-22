package config

import (
	"strings"
	"testing"
	"time"
)

const gotifyConfigHeader = `version: 1
sources:
  got:
    kind: gotify
    base_url: http://127.0.0.1:8080
services:
  - id: app
    sources:
      gotify:
`

func parseGotify(t *testing.T, body string) (*Config, error) {
	t.Helper()
	return Parse([]byte(gotifyConfigHeader + body))
}

func TestGotifyBindingParses(t *testing.T) {
	cfg, err := parseGotify(t, `        source: got
        application_id: 7
        include_title: true
        include_message: true
        retention: 168h
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ref, ok := cfg.Services[0].Sources.Binding("gotify").(GotifyRef)
	if !ok {
		t.Fatalf("binding type %T", cfg.Services[0].Sources.Binding("gotify"))
	}
	if ref.Source != "got" || ref.ApplicationID != 7 || !ref.IncludeTitle || !ref.IncludeMessage {
		t.Fatalf("ref %+v", ref)
	}
	if ref.Retention != 168*time.Hour {
		t.Fatalf("retention %s", ref.Retention)
	}
}

func TestGotifyBindingDefaults(t *testing.T) {
	cfg, err := parseGotify(t, `        source: got
        application_id: 7
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ref := cfg.Services[0].Sources.Binding("gotify").(GotifyRef)
	if ref.IncludeTitle || ref.IncludeMessage || ref.Retention != 0 {
		t.Fatalf("defaults %+v", ref)
	}
}

func TestGotifyBindingRequiresApplicationID(t *testing.T) {
	_, err := parseGotify(t, `        source: got
`)
	if err == nil || !strings.Contains(err.Error(), "application_id") {
		t.Fatalf("err %v", err)
	}
	for _, value := range []string{"0", "-1", "4294967296"} {
		_, err := parseGotify(t, `        source: got
        application_id: `+value+`
`)
		if err == nil || !strings.Contains(err.Error(), "application_id") {
			t.Fatalf("application_id %s: err %v", value, err)
		}
	}
}

func TestGotifyBindingRetentionBounds(t *testing.T) {
	_, err := parseGotify(t, `        source: got
        application_id: 7
        retention: 30m
`)
	if err == nil || !strings.Contains(err.Error(), "retention") {
		t.Fatalf("below minimum: err %v", err)
	}
	_, err = parseGotify(t, `        source: got
        application_id: 7
        retention: 8761h
`)
	if err == nil || !strings.Contains(err.Error(), "retention") {
		t.Fatalf("above maximum: err %v", err)
	}
	if _, err := parseGotify(t, `        source: got
        application_id: 7
        retention: 1h
`); err != nil {
		t.Fatalf("minimum: %v", err)
	}
	if _, err := parseGotify(t, `        source: got
        application_id: 7
        retention: 8760h
`); err != nil {
		t.Fatalf("maximum: %v", err)
	}
}

func TestGotifyBindingRefusesUnknownKey(t *testing.T) {
	_, err := parseGotify(t, `        source: got
        application_id: 7
        topic: alerts
`)
	if err == nil {
		t.Fatal("an unknown key is accepted")
	}
}
