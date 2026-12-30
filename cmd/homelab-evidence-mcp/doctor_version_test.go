package main

import (
	"strings"
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/mcpserver"
)

// TestWriteDoctorHumanReportsUpstreamVersion proves that the human doctor
// output reports the opt-in version check of a source, both when it succeeds
// and when it fails.
func TestWriteDoctorHumanReportsUpstreamVersion(t *testing.T) {
	report := mcpserver.DoctorReport{
		Version:       "0.0.0-test",
		Transport:     "stdio",
		ReadOnly:      true,
		ServicesCount: 1,
		Complete:      true,
		Sources: []mcpserver.DoctorSource{
			{
				Name:         "gatus",
				Kind:         "gatus",
				Status:       "ok",
				Complete:     true,
				Capabilities: []string{"service_status"},
				Bindings:     []mcpserver.DoctorBinding{},
				UpstreamVersion: &mcpserver.DoctorVersion{
					Status:  "ok",
					Version: "1.2.3",
				},
			},
			{
				Name:         "loki",
				Kind:         "loki",
				Status:       "ok",
				Complete:     true,
				Capabilities: []string{"search_logs"},
				Bindings:     []mcpserver.DoctorBinding{},
				UpstreamVersion: &mcpserver.DoctorVersion{
					Status: "error",
					Reason: "upstream_error",
					Error:  "version route returned HTTP 404",
				},
			},
			{
				Name:         "docker",
				Kind:         "docker",
				Status:       "unbound",
				Complete:     true,
				Capabilities: []string{"service_status"},
				Bindings:     []mcpserver.DoctorBinding{},
			},
		},
	}
	var out strings.Builder
	writeDoctorHuman(&out, report)
	text := out.String()
	if !strings.Contains(text, "  upstream version: status=ok version=1.2.3\n") {
		t.Fatalf("no success line in:\n%s", text)
	}
	if !strings.Contains(text, "  upstream version: status=error reason=upstream_error error=version route returned HTTP 404\n") {
		t.Fatalf("no failure line in:\n%s", text)
	}
	// A source without version_route keeps no version line.
	if strings.Count(text, "upstream version:") != 2 {
		t.Fatalf("unexpected version lines in:\n%s", text)
	}
}
