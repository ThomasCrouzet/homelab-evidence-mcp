package config

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

const scrutinyConfigHeader = `version: 1
sources:
  scr:
    kind: scrutiny
    base_url: http://scrutiny.example.internal:8080
services:
  - id: nas
    sources:
      scrutiny:
`

func parseScrutiny(t *testing.T, body string) (*Config, error) {
	t.Helper()
	return Parse([]byte(scrutinyConfigHeader + body))
}

func scrutinyUUID(index int) string {
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", index)
}

func TestScrutinyBindingParsesAndDefaults(t *testing.T) {
	cfg, err := parseScrutiny(t, `        source: scr
        disks:
          - scrutiny_uuid: `+scrutinyUUID(1)+`
            label: disk-a
          - scrutiny_uuid: `+scrutinyUUID(2)+`
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ref, ok := cfg.Services[0].Sources.Binding("scrutiny").(ScrutinyRef)
	if !ok {
		t.Fatalf("binding type %T", cfg.Services[0].Sources.Binding("scrutiny"))
	}
	if ref.Source != "scr" || len(ref.Disks) != 2 {
		t.Fatalf("binding %+v", ref)
	}
	if ref.StaleAfter != 24*time.Hour {
		t.Fatalf("stale after %s", ref.StaleAfter)
	}
	if ref.Disks[0].ScrutinyUUID != scrutinyUUID(1) || ref.Disks[0].Label != "disk-a" {
		t.Fatalf("disk %+v", ref.Disks[0])
	}
	if ref.Disks[1].Label != "" {
		t.Fatalf("disk label %q", ref.Disks[1].Label)
	}
}

func TestScrutinyBindingStaleAfter(t *testing.T) {
	cfg, err := parseScrutiny(t, `        source: scr
        stale_after: 48h
        disks:
          - scrutiny_uuid: `+scrutinyUUID(1)+`
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ref := cfg.Services[0].Sources.Binding("scrutiny").(ScrutinyRef)
	if ref.StaleAfter != 48*time.Hour {
		t.Fatalf("stale after %s", ref.StaleAfter)
	}
	for _, bad := range []string{"1s", "0s", "1000h", "-1h", "soon"} {
		if _, err := parseScrutiny(t, `        source: scr
        stale_after: `+bad+`
        disks:
          - scrutiny_uuid: `+scrutinyUUID(1)+`
`); err == nil || !strings.Contains(err.Error(), "stale_after") {
			t.Fatalf("stale_after %q: err %v", bad, err)
		}
	}
}

func TestScrutinyBindingBoundsDisks(t *testing.T) {
	build := func(count int) string {
		var body strings.Builder
		body.WriteString("        source: scr\n        disks:\n")
		for index := 1; index <= count; index++ {
			fmt.Fprintf(&body, "          - scrutiny_uuid: %s\n", scrutinyUUID(index))
		}
		return body.String()
	}
	cfg, err := parseScrutiny(t, build(64))
	if err != nil {
		t.Fatalf("64 disks: %v", err)
	}
	if got := len(cfg.Services[0].Sources.Binding("scrutiny").(ScrutinyRef).Disks); got != 64 {
		t.Fatalf("disks %d", got)
	}
	if _, err := parseScrutiny(t, build(65)); err == nil || !strings.Contains(err.Error(), "between 1 and 64") {
		t.Fatalf("65 disks: err %v", err)
	}
	if _, err := parseScrutiny(t, "        source: scr\n        disks: []\n"); err == nil || !strings.Contains(err.Error(), "required") {
		t.Fatalf("no disks: err %v", err)
	}
}

func TestScrutinyBindingRefusesBadDisks(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"not uuid", "          - scrutiny_uuid: not-a-uuid\n", "scrutiny_uuid"},
		{"empty uuid", "          - scrutiny_uuid: \"\"\n", "scrutiny_uuid"},
		{"duplicate uuid", "          - scrutiny_uuid: " + scrutinyUUID(1) + "\n          - scrutiny_uuid: " + scrutinyUUID(1) + "\n", "repeat"},
		{"duplicate label", "          - scrutiny_uuid: " + scrutinyUUID(1) + "\n            label: disk-a\n          - scrutiny_uuid: " + scrutinyUUID(2) + "\n            label: disk-a\n", "repeat a label"},
		{"bad label", "          - scrutiny_uuid: " + scrutinyUUID(1) + "\n            label: \"bad label\"\n", "label"},
		{"missing source", "", "source"},
		{"unknown key", "          - scrutiny_uuid: " + scrutinyUUID(1) + "\n            wwn: value\n", "unknown key"},
	}
	for _, tc := range cases {
		sourceLine := "        source: scr\n"
		body := sourceLine + "        disks:\n" + tc.body
		if tc.name == "missing source" {
			body = "        disks:\n" + "          - scrutiny_uuid: " + scrutinyUUID(1) + "\n"
		}
		_, err := parseScrutiny(t, body)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.want)) {
			t.Fatalf("%s: err %v", tc.name, err)
		}
	}
}
