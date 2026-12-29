package metrics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// The profile allowlists live in profiles.go as the single source of truth.
// A test in internal/docscheck compares the documented examples of
// docs/sources/metrics.md with them and checks that each documented family
// occurs in a fixture. The fixtures follow katbyte/zfs-exporter v0.1.2 and
// DRuggeri/nut_exporter v3.3.0. Neither exporter sends a sample timestamp, so
// every item states the collection time and source_time_known false.

// requestLog records the method and the path of each request of one read.
type requestLog struct {
	mu       sync.Mutex
	requests []string
}

func (l *requestLog) add(r *http.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.requests = append(l.requests, r.Method+" "+r.URL.Path)
}

func (l *requestLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.requests...)
}

// profileServer answers one response and records every request.
func profileServer(t *testing.T, status int, contentType, body string) (*httpx.LockedClient, *redaction.Engine, *requestLog) {
	t.Helper()
	log := &requestLog{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	client := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second, MaxBody: 1 << 20})
	if err := client.RegisterDestination("upstream", server.URL); err != nil {
		t.Fatal(err)
	}
	engine, err := redaction.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return client, engine, log
}

// profileClient builds a client without a credential. The profile examples
// state that the exporter route holds no credential of its own.
func profileClient(http *httpx.LockedClient, engine *redaction.Engine) *Client {
	return &Client{
		HTTP:       http,
		DestName:   "upstream",
		Redact:     engine,
		MaxSamples: 100,
	}
}

// readProfileFixture loads one committed profile fixture.
func readProfileFixture(t *testing.T, name string) string {
	t.Helper()
	body, err := os.ReadFile("../upstream/testdata/metrics/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// readProfile reads one fixture with the given allowlists.
func readProfile(t *testing.T, fixture, contentType string, status int, families, labels []string) (Result, *requestLog) {
	t.Helper()
	body := readProfileFixture(t, fixture)
	http, engine, log := profileServer(t, status, contentType, body)
	result, err := profileClient(http, engine).Read(context.Background(), Request{
		ServiceID: "profile",
		Families:  families,
		Labels:    labels,
	})
	if err != nil {
		t.Fatal(err)
	}
	return result, log
}

// assertProfileRead checks the contract that every profile read keeps: one
// fixed GET request, no family outside the allowlist, and no claimed source
// time, because these exporters send no sample timestamp.
func assertProfileRead(t *testing.T, result Result, log *requestLog, families []string) {
	t.Helper()
	requests := log.all()
	if len(requests) == 0 {
		t.Fatal("the read sent no request")
	}
	for _, request := range requests {
		if request != "GET "+Path {
			t.Fatalf("the read sent %q, want only GET %s", request, Path)
		}
	}
	allowed := make(map[string]bool, len(families))
	for _, family := range families {
		allowed[family] = true
	}
	for _, item := range result.Items {
		family, _ := item.Attributes["family"].(string)
		if !allowed[family] {
			t.Fatalf("the evidence carries the family %q outside the allowlist", family)
		}
		if known, _ := item.Attributes["source_time_known"].(bool); known {
			t.Fatalf("the item %s claims a source time", item.SourceID)
		}
	}
}

// assertEvidenceOmits proves that the given strings never reach the evidence.
func assertEvidenceOmits(t *testing.T, items []evidence.Item, banned ...string) {
	t.Helper()
	raw, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range banned {
		if strings.Contains(string(raw), text) {
			t.Fatalf("the evidence carries %q: %s", text, raw)
		}
	}
}

// findSample gives the one item of a family with exactly the wanted labels.
func findSample(t *testing.T, items []evidence.Item, family string, labels map[string]string) evidence.Item {
	t.Helper()
	for _, item := range items {
		if item.Attributes["family"] != family {
			continue
		}
		got, _ := item.Attributes["labels"].(map[string]string)
		if len(got) != len(labels) {
			continue
		}
		match := true
		for name, value := range labels {
			if got[name] != value {
				match = false
				break
			}
		}
		if match {
			return item
		}
	}
	t.Fatalf("no %s sample with labels %v in %d items", family, labels, len(items))
	return evidence.Item{}
}

// sampleValue gives the numeric value of one item.
func sampleValue(t *testing.T, item evidence.Item) float64 {
	t.Helper()
	value, ok := item.Attributes["value"].(float64)
	if !ok {
		t.Fatalf("the item %s has no numeric value: %v", item.SourceID, item.Attributes)
	}
	return value
}

// TestZFSProfileFixtures replays the ZFS storage profile fixtures through the
// adapter with the profile allowlists. The fixtures cover a healthy, a
// degraded, an offline, and a scrubbing pool, and a malformed page.
func TestZFSProfileFixtures(t *testing.T) {
	const text = "text/plain; version=0.0.4"

	t.Run("healthy", func(t *testing.T) {
		result, log := readProfile(t, "zfs/zfs-pools-healthy-v0.1.2.txt", text, http.StatusOK, ZFSProfileFamilies, ZFSProfileLabels)
		assertProfileRead(t, result, log, ZFSProfileFamilies)
		if !result.Complete() {
			t.Fatalf("a healthy pool reads incomplete: discarded=%d truncated=%v", result.Discarded, result.Truncated)
		}
		if got := sampleValue(t, findSample(t, result.Items, "zfs_up", map[string]string{})); got != 1 {
			t.Fatalf("zfs_up = %v, want 1", got)
		}
		if got := sampleValue(t, findSample(t, result.Items, "zfs_pool_state", map[string]string{"pool": "tank", "state": "ONLINE"})); got != 1 {
			t.Fatalf("ONLINE = %v, want 1", got)
		}
		if got := sampleValue(t, findSample(t, result.Items, "zfs_pool_state", map[string]string{"pool": "tank", "state": "DEGRADED"})); got != 0 {
			t.Fatalf("DEGRADED = %v, want 0", got)
		}
		if got := sampleValue(t, findSample(t, result.Items, "zfs_pool_scrub_state", map[string]string{"pool": "tank", "state": "FINISHED"})); got != 1 {
			t.Fatalf("scrub FINISHED = %v, want 1", got)
		}
		if got := sampleValue(t, findSample(t, result.Items, "zfs_pool_errors_total", map[string]string{"pool": "tank", "error": "checksum"})); got != 0 {
			t.Fatalf("checksum errors = %v, want 0", got)
		}
		if got := sampleValue(t, findSample(t, result.Items, "zfs_pool_size_bytes", map[string]string{"pool": "tank"})); got != 8000000000000 {
			t.Fatalf("size = %v, want 8000000000000", got)
		}
		// The disk identity readings and the build information stay out.
		assertEvidenceOmits(t, result.Items, "ZFSYNTH001", "ExampleDisk", "zfs_disk_info", "zfs_exporter_build_info")
	})

	t.Run("degraded", func(t *testing.T) {
		result, log := readProfile(t, "zfs/zfs-pools-degraded-v0.1.2.txt", text, http.StatusOK, ZFSProfileFamilies, ZFSProfileLabels)
		assertProfileRead(t, result, log, ZFSProfileFamilies)
		if !result.Complete() {
			t.Fatalf("a degraded pool reads incomplete: discarded=%d truncated=%v", result.Discarded, result.Truncated)
		}
		if got := sampleValue(t, findSample(t, result.Items, "zfs_pool_state", map[string]string{"pool": "tank", "state": "DEGRADED"})); got != 1 {
			t.Fatalf("DEGRADED = %v, want 1", got)
		}
		if got := sampleValue(t, findSample(t, result.Items, "zfs_pool_state", map[string]string{"pool": "tank", "state": "ONLINE"})); got != 0 {
			t.Fatalf("ONLINE = %v, want 0", got)
		}
		if got := sampleValue(t, findSample(t, result.Items, "zfs_pool_errors_total", map[string]string{"pool": "tank", "error": "checksum"})); got != 7 {
			t.Fatalf("checksum errors = %v, want 7", got)
		}
		if got := sampleValue(t, findSample(t, result.Items, "zfs_pool_data_errors", map[string]string{"pool": "tank"})); got != 2 {
			t.Fatalf("data errors = %v, want 2", got)
		}
		vdev := map[string]string{"pool": "tank", "class": "data", "vdev": "raidz2-0", "state": "DEGRADED"}
		if got := sampleValue(t, findSample(t, result.Items, "zfs_vdev_state", vdev)); got != 1 {
			t.Fatalf("vdev DEGRADED = %v, want 1", got)
		}
		vdevErrors := map[string]string{"pool": "tank", "class": "data", "vdev": "raidz2-0", "error": "checksum"}
		if got := sampleValue(t, findSample(t, result.Items, "zfs_vdev_errors_total", vdevErrors)); got != 7 {
			t.Fatalf("vdev checksum errors = %v, want 7", got)
		}
		assertEvidenceOmits(t, result.Items, "ZFSYNTH001", "zfs_disk_state")
	})

	t.Run("offline", func(t *testing.T) {
		result, log := readProfile(t, "zfs/zfs-pools-offline-v0.1.2.txt", text, http.StatusOK, ZFSProfileFamilies, ZFSProfileLabels)
		assertProfileRead(t, result, log, ZFSProfileFamilies)
		if !result.Complete() {
			t.Fatalf("an offline pool reads incomplete: discarded=%d truncated=%v", result.Discarded, result.Truncated)
		}
		if got := sampleValue(t, findSample(t, result.Items, "zfs_up", map[string]string{})); got != 0 {
			t.Fatalf("zfs_up = %v, want 0", got)
		}
		if got := sampleValue(t, findSample(t, result.Items, "zfs_pool_state", map[string]string{"pool": "tank", "state": "OFFLINE"})); got != 1 {
			t.Fatalf("OFFLINE = %v, want 1", got)
		}
		// The pool never scrubbed, so no scrub sample may appear. Missing
		// data stays missing.
		for _, item := range result.Items {
			family, _ := item.Attributes["family"].(string)
			if strings.HasPrefix(family, "zfs_pool_scrub") {
				t.Fatalf("a pool that never scrubbed carries the family %q", family)
			}
		}
		assertEvidenceOmits(t, result.Items, "ZFSYNTH001", "ExampleDisk")
	})

	t.Run("scrubbing", func(t *testing.T) {
		result, log := readProfile(t, "zfs/zfs-pools-scrubbing-v0.1.2.txt", text, http.StatusOK, ZFSProfileFamilies, ZFSProfileLabels)
		assertProfileRead(t, result, log, ZFSProfileFamilies)
		if !result.Complete() {
			t.Fatalf("a scrubbing pool reads incomplete: discarded=%d truncated=%v", result.Discarded, result.Truncated)
		}
		if got := sampleValue(t, findSample(t, result.Items, "zfs_pool_scrub_state", map[string]string{"pool": "tank", "state": "SCANNING"})); got != 1 {
			t.Fatalf("SCANNING = %v, want 1", got)
		}
		if got := sampleValue(t, findSample(t, result.Items, "zfs_pool_scrub_state", map[string]string{"pool": "tank", "state": "FINISHED"})); got != 0 {
			t.Fatalf("FINISHED = %v, want 0", got)
		}
		if got := sampleValue(t, findSample(t, result.Items, "zfs_pool_scrub_done_ratio", map[string]string{"pool": "tank"})); got != 0.42 {
			t.Fatalf("done ratio = %v, want 0.42", got)
		}
		if got := sampleValue(t, findSample(t, result.Items, "zfs_pool_scrub_examined_bytes", map[string]string{"pool": "tank"})); got != 2520000000000 {
			t.Fatalf("examined = %v, want 2520000000000", got)
		}
		// The scrub start reading is a value in Unix seconds, not a sample
		// timestamp. The item still states the collection time.
		start := findSample(t, result.Items, "zfs_pool_scrub_start_timestamp_seconds", map[string]string{"pool": "tank"})
		if got := sampleValue(t, start); got != 1767225600 {
			t.Fatalf("scrub start = %v, want 1767225600", got)
		}
		// The rate and the remaining time stay outside the profile
		// allowlist, and the running scrub has no end reading.
		assertEvidenceOmits(t, result.Items, "zfs_pool_scrub_rate_bytes_per_second", "zfs_pool_scrub_remaining_seconds", "zfs_pool_scrub_end_timestamp_seconds")
	})

	t.Run("malformed", func(t *testing.T) {
		result, log := readProfile(t, "zfs/zfs-pools-malformed-v0.1.2.txt", text, http.StatusOK, ZFSProfileFamilies, ZFSProfileLabels)
		assertProfileRead(t, result, log, ZFSProfileFamilies)
		if result.Complete() {
			t.Fatal("a malformed page reads complete")
		}
		if result.Discarded != 4 {
			t.Fatalf("discarded = %d, want 4", result.Discarded)
		}
		// The valid samples of the same page stay evidence.
		if got := sampleValue(t, findSample(t, result.Items, "zfs_up", map[string]string{})); got != 1 {
			t.Fatalf("zfs_up = %v, want 1", got)
		}
		if got := sampleValue(t, findSample(t, result.Items, "zfs_pool_state", map[string]string{"pool": "tank", "state": "ONLINE"})); got != 1 {
			t.Fatalf("ONLINE = %v, want 1", got)
		}
		if got := sampleValue(t, findSample(t, result.Items, "zfs_pool_data_errors", map[string]string{"pool": "tank"})); got != 0 {
			t.Fatalf("data errors = %v, want 0", got)
		}
	})
}

// TestNUTProfileFixtures replays the NUT UPS profile fixtures through the
// adapter with the profile allowlists. The fixtures cover a normal, a
// low-battery, an unavailable, and a malformed UPS page.
func TestNUTProfileFixtures(t *testing.T) {
	const text = "text/plain; version=0.0.4"

	t.Run("normal", func(t *testing.T) {
		result, log := readProfile(t, "nut/nut-ups-normal-v3.3.0.txt", text, http.StatusOK, NUTProfileFamilies, NUTProfileLabels)
		assertProfileRead(t, result, log, NUTProfileFamilies)
		if !result.Complete() {
			t.Fatalf("a normal UPS reads incomplete: discarded=%d truncated=%v", result.Discarded, result.Truncated)
		}
		status := func(flag string) float64 {
			return sampleValue(t, findSample(t, result.Items, "network_ups_tools_ups_status", map[string]string{"flag": flag}))
		}
		if got := status("OL"); got != 1 {
			t.Fatalf("OL = %v, want 1", got)
		}
		if got := status("CHRG"); got != 1 {
			t.Fatalf("CHRG = %v, want 1", got)
		}
		if got := status("OB"); got != 0 {
			t.Fatalf("OB = %v, want 0", got)
		}
		if got := status("LB"); got != 0 {
			t.Fatalf("LB = %v, want 0", got)
		}
		if got := sampleValue(t, findSample(t, result.Items, "network_ups_tools_battery_charge", map[string]string{})); got != 100 {
			t.Fatalf("battery charge = %v, want 100", got)
		}
		if got := sampleValue(t, findSample(t, result.Items, "network_ups_tools_battery_runtime", map[string]string{})); got != 3600 {
			t.Fatalf("battery runtime = %v, want 3600", got)
		}
		if got := sampleValue(t, findSample(t, result.Items, "network_ups_tools_ups_load", map[string]string{})); got != 25 {
			t.Fatalf("load = %v, want 25", got)
		}
		// The device information and the input voltage stay outside the
		// profile allowlist, and no identity label reaches the evidence.
		// The input voltage family is network_ups_tools_input_voltage, because
		// the exporter replaces the dot of input.voltage with an underscore.
		assertEvidenceOmits(t, result.Items, "NUTSYNTH001", "ExampleUPS 1500", "Synthetic rack 7", "network_ups_tools_device_info", "network_ups_tools_input_voltage")
	})

	// Every documented family must occur in the normal fixture. The exporter
	// filters the variables through --nut.vars_enable, whose default list omits
	// battery.charge.low, battery.runtime, and battery.runtime.low. A family
	// the exporter does not export stays absent with no warning, so the fixture
	// must prove that the documented setup yields every documented family.
	t.Run("documented-families-present", func(t *testing.T) {
		body := readProfileFixture(t, "nut/nut-ups-normal-v3.3.0.txt")
		for _, family := range NUTProfileFamilies {
			if !strings.Contains(body, family+"{") && !strings.Contains(body, family+" ") {
				t.Fatalf("the normal fixture has no sample of the documented family %q", family)
			}
		}
	})

	t.Run("low-battery", func(t *testing.T) {
		result, log := readProfile(t, "nut/nut-ups-low-battery-v3.3.0.txt", text, http.StatusOK, NUTProfileFamilies, NUTProfileLabels)
		assertProfileRead(t, result, log, NUTProfileFamilies)
		if !result.Complete() {
			t.Fatalf("a low-battery UPS reads incomplete: discarded=%d truncated=%v", result.Discarded, result.Truncated)
		}
		status := func(flag string) float64 {
			return sampleValue(t, findSample(t, result.Items, "network_ups_tools_ups_status", map[string]string{"flag": flag}))
		}
		if got := status("OB"); got != 1 {
			t.Fatalf("OB = %v, want 1", got)
		}
		if got := status("LB"); got != 1 {
			t.Fatalf("LB = %v, want 1", got)
		}
		if got := status("OL"); got != 0 {
			t.Fatalf("OL = %v, want 0", got)
		}
		if got := sampleValue(t, findSample(t, result.Items, "network_ups_tools_battery_charge", map[string]string{})); got != 12 {
			t.Fatalf("battery charge = %v, want 12", got)
		}
		if got := sampleValue(t, findSample(t, result.Items, "network_ups_tools_battery_runtime", map[string]string{})); got != 300 {
			t.Fatalf("battery runtime = %v, want 300", got)
		}
		assertEvidenceOmits(t, result.Items, "NUTSYNTH001", "network_ups_tools_device_info")
	})

	t.Run("unavailable", func(t *testing.T) {
		// The exporter answers HTTP 500 with a plain text body when the NUT
		// server is unreachable. The read reports the error and keeps no
		// item, so the missing data stays visible.
		body := readProfileFixture(t, "nut/nut-ups-unavailable-v3.3.0.txt")
		http, engine, log := profileServer(t, http.StatusInternalServerError, "text/plain; charset=utf-8", body)
		result, err := profileClient(http, engine).Read(context.Background(), Request{
			ServiceID: "ups",
			Families:  NUTProfileFamilies,
			Labels:    NUTProfileLabels,
		})
		if err == nil {
			t.Fatal("an unavailable exporter reads without an error")
		}
		if !strings.Contains(err.Error(), "HTTP 500") {
			t.Fatalf("error %q does not name the status", err.Error())
		}
		if len(result.Items) != 0 {
			t.Fatalf("an unavailable exporter gives %d items", len(result.Items))
		}
		for _, request := range log.all() {
			if request != "GET "+Path {
				t.Fatalf("the read sent %q, want only GET %s", request, Path)
			}
		}
	})

	t.Run("malformed", func(t *testing.T) {
		result, log := readProfile(t, "nut/nut-ups-malformed-v3.3.0.txt", text, http.StatusOK, NUTProfileFamilies, NUTProfileLabels)
		assertProfileRead(t, result, log, NUTProfileFamilies)
		if result.Complete() {
			t.Fatal("a malformed page reads complete")
		}
		if result.Discarded != 4 {
			t.Fatalf("discarded = %d, want 4", result.Discarded)
		}
		// The valid samples of the same page stay evidence.
		if got := sampleValue(t, findSample(t, result.Items, "network_ups_tools_ups_status", map[string]string{"flag": "OL"})); got != 1 {
			t.Fatalf("OL = %v, want 1", got)
		}
		if got := sampleValue(t, findSample(t, result.Items, "network_ups_tools_battery_runtime", map[string]string{})); got != 3600 {
			t.Fatalf("battery runtime = %v, want 3600", got)
		}
	})
}
