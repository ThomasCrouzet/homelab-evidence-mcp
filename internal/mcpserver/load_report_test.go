package mcpserver

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/version"
)

// loadReportTestConfig gives a minimal configuration with one source and one
// service. The report tests build an app from it without a network request.
const loadReportTestConfig = `version: 1
limits:
  source_cache_ttl: 5m
  max_incident_response_bytes: 4194304
sources:
  loki:
    kind: loki
    base_url: http://127.0.0.1:9
services:
  - id: svc-probe
    sources:
      loki: { source: loki, selector: '{app="probe"}', retention: 24h }
`

// loadReportJournalConfig enables the transition journal with fixed bounds.
// The journal retains entries in the process memory that the load scenarios
// measure, so the report records its bounds.
const loadReportJournalConfig = `version: 1
limits:
  source_cache_ttl: 5m
  max_incident_response_bytes: 4194304
  journal_max_entries: 5
  journal_max_bytes: 65536
sources:
  loki:
    kind: loki
    base_url: http://127.0.0.1:9
services:
  - id: svc-probe
    sources:
      loki: { source: loki, selector: '{app="probe"}', retention: 24h }
`

// probeLoadReportInput builds a synthetic scenario input for the report
// tests. The sample holds fixed values, so the assertions can check them.
func probeLoadReportInput(t *testing.T) loadReportInput {
	t.Helper()
	app := limitsApp(t, loadReportTestConfig)
	return loadReportInput{
		scenario: "report-probe",
		app:      app,
		sample: loadSample{
			baselineHeapAllocBytes: 512,
			baselineHeapSysBytes:   1024,
			baselineRSSBytes:       0,
			baselineRSSAvailable:   false,
			baselineGoroutines:     3,
			peakHeapAllocBytes:     1024,
			peakHeapSysBytes:       2048,
			peakRSSBytes:           4096,
			rssAvailable:           false,
			peakGoroutines:         7,
			numGCStart:             3,
			numGCEnd:               5,
			pauseStartNS:           1000000000,
			pauseEndNS:             3500000000,
			gcCPUFraction:          0.01,
		},
		members:  2,
		calls:    1,
		requests: 2,
		bundle: evidence.Bundle{
			Items:              []evidence.Item{{ID: "item-probe", Summary: "synthetic"}},
			ByteSize:           100,
			ByteBudget:         4194304,
			SelectionTruncated: true,
			OmittedItems:       3,
			Sources: []evidence.SourceOutcome{
				{SourceName: "loki-a", Kind: evidence.SourceLoki, Status: "ok"},
				{SourceName: "loki-b", Kind: evidence.SourceLoki, Status: "ok"},
			},
		},
		cacheState:     "disabled",
		linesPerSource: 3,
		lineBytes:      8,
	}
}

// runLoadReport writes one report with writeLoadReport into the given
// external directory and returns its JSON content as a map.
func runLoadReport(t *testing.T, dir string, in loadReportInput) map[string]any {
	t.Helper()
	t.Setenv(loadReportDirEnv, dir)
	writeLoadReport(t, in)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("report files in %s: %d, want 1", dir, len(entries))
	}
	data, err := os.ReadFile(filepath.Join(dir, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]any
	if err := json.Unmarshal(data, &top); err != nil {
		t.Fatal(err)
	}
	return top
}

// reportObject returns one nested object of a report map.
func reportObject(t *testing.T, top map[string]any, key string) map[string]any {
	t.Helper()
	obj, ok := top[key].(map[string]any)
	if !ok {
		t.Fatalf("report misses the object %q", key)
	}
	return obj
}

// probeLoadReportIdentity is a fixed identity for the report tests that
// check no identity field. It lets those tests run without git.
func probeLoadReportIdentity() loadReportIdentity {
	return loadReportIdentity{
		sourceRevision:            "probe-revision",
		vcsModified:               false,
		trackedDiffSHA256:         "probe-tracked-diff",
		workingTreeIdentitySHA256: "probe-working-tree",
	}
}

// probeReportMap builds one report with the probe identity and returns its
// JSON content as a map. It writes no file and reads no git state, so the
// field checks run in a sandbox without git. The leak check runs on the same
// bytes that a written report would hold.
func probeReportMap(t *testing.T, in loadReportInput) map[string]any {
	t.Helper()
	data, err := json.MarshalIndent(newLoadReport(in, probeLoadReportIdentity()), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	checkLoadReportLeaks(t, "probe", data)
	var top map[string]any
	if err := json.Unmarshal(data, &top); err != nil {
		t.Fatal(err)
	}
	return top
}

// skipWithoutGitAndNoReport skips the test when git is unavailable and the
// operator requested no load report. A requested report keeps the hard
// failure, because an artifact without a revision identity cannot be tied to
// code.
func skipWithoutGitAndNoReport(t *testing.T) {
	t.Helper()
	if os.Getenv(loadReportDirEnv) != "" {
		return
	}
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = repoRoot(t)
	if err := cmd.Run(); err != nil {
		t.Skipf("git rev-parse HEAD failed and no load report was requested: %v", err)
	}
}

// TestLoadReportFields proves that the load report identifies its own
// measurement. It checks every field that the documentation names, with its
// value, so a removed or renamed field fails the suite. It checks the race
// build flag, the runtime memory target, the fixture shape, the configuration
// keys of the limits, the GC field bases, and the baseline and delta memory
// fields. The identity values come from a fixed probe identity, so the test
// runs without git. TestLoadReportIdentityMatchesGit checks the identity
// values against git.
func TestLoadReportFields(t *testing.T) {
	top := probeReportMap(t, probeLoadReportInput(t))

	// Every top-level field that the documentation names must be present.
	for _, key := range []string{
		"scenario", "generated_at", "go_version", "platform",
		"source_version", "source_revision", "vcs_modified",
		"tracked_diff_sha256", "working_tree_identity_sha256",
		"race", "gomemlimit_bytes", "gomaxprocs",
		"configuration", "memory", "outcome",
	} {
		if _, ok := top[key]; !ok {
			t.Errorf("report misses the key %q", key)
		}
	}
	if got := top["scenario"]; got != "report-probe" {
		t.Errorf("scenario=%v, want report-probe", got)
	}
	if got, _ := top["generated_at"].(string); got == "" {
		t.Error("report misses generated_at")
	}
	if got, want := top["go_version"], runtime.Version(); got != want {
		t.Errorf("go_version=%v, want %v", got, want)
	}
	if got, want := top["platform"], runtime.GOOS+"/"+runtime.GOARCH; got != want {
		t.Errorf("platform=%v, want %v", got, want)
	}
	if got, want := top["source_version"], version.Version; got != want {
		t.Errorf("source_version=%v, want %v", got, want)
	}
	if _, ok := top["vcs_modified"].(bool); !ok {
		t.Errorf("vcs_modified=%v, want a boolean", top["vcs_modified"])
	}
	if top["race"] != loadRaceBuild {
		t.Errorf("race=%v, want %v", top["race"], loadRaceBuild)
	}
	if got, want := top["gomemlimit_bytes"], float64(debug.SetMemoryLimit(-1)); got != want {
		t.Errorf("gomemlimit_bytes=%v, want the limit in force %v", got, want)
	}
	if got, want := top["gomaxprocs"], float64(runtime.GOMAXPROCS(0)); got != want {
		t.Errorf("gomaxprocs=%v, want %v", got, want)
	}
	if revision, _ := top["source_revision"].(string); revision == "" {
		t.Error("report misses source_revision")
	}

	configuration := reportObject(t, top, "configuration")
	for _, key := range []string{
		"limits", "source_names", "source_count", "service_count",
		"scope_members", "lines_per_source", "line_bytes", "source_cache_ttl",
	} {
		if _, ok := configuration[key]; !ok {
			t.Errorf("configuration misses the key %q", key)
		}
	}
	if got := configuration["source_count"]; got != float64(1) {
		t.Errorf("source_count=%v, want 1", got)
	}
	if got := configuration["service_count"]; got != float64(1) {
		t.Errorf("service_count=%v, want 1", got)
	}
	names, ok := configuration["source_names"].([]any)
	if !ok || len(names) != 1 || names[0] != "loki" {
		t.Errorf("source_names=%v, want [loki]", configuration["source_names"])
	}
	limits := reportObject(t, configuration, "limits")
	if _, ok := limits["max_incident_response_bytes"]; !ok {
		t.Errorf("limits miss the configuration key max_incident_response_bytes: %v", limits)
	}
	for _, key := range []string{"MaxIncidentBytes", "SourceCacheTTL", "DefaultWindow"} {
		if _, ok := limits[key]; ok {
			t.Errorf("limits hold the Go field name %q", key)
		}
	}
	// The freshness threshold fields are effective values that
	// limits.freshness_profile derives, named as in evidence_capabilities.
	for _, key := range []string{"freshness_profile", "freshness_live_max_age", "freshness_recent_max_age", "freshness_future_tolerance"} {
		if _, ok := limits[key]; !ok {
			t.Errorf("limits miss the effective freshness key %q", key)
		}
	}
	if got := limits["freshness_profile"]; got != "normal" {
		t.Errorf("freshness_profile=%v, want the default profile normal", got)
	}
	if got := limits["freshness_live_max_age"]; got != "2m0s" {
		t.Errorf("freshness_live_max_age=%v, want the normal profile bound 2m0s", got)
	}
	if got := limits["freshness_recent_max_age"]; got != "15m0s" {
		t.Errorf("freshness_recent_max_age=%v, want the normal profile bound 15m0s", got)
	}
	if got := limits["freshness_future_tolerance"]; got != "2m0s" {
		t.Errorf("freshness_future_tolerance=%v, want the normal profile bound 2m0s", got)
	}
	// The journal bounds are effective limits too. The probe configuration
	// disables the journal, so both bounds are zero.
	for _, key := range []string{"journal_max_entries", "journal_max_bytes"} {
		if _, ok := limits[key]; !ok {
			t.Errorf("limits miss the journal key %q", key)
		}
	}
	if got := limits["journal_max_entries"]; got != float64(0) {
		t.Errorf("journal_max_entries=%v, want 0 while the journal is disabled", got)
	}
	if got := limits["journal_max_bytes"]; got != float64(0) {
		t.Errorf("journal_max_bytes=%v, want 0 while the journal is disabled", got)
	}

	memory := reportObject(t, top, "memory")
	for _, key := range []string{
		"baseline_heap_alloc_bytes", "baseline_heap_sys_bytes", "baseline_rss_bytes", "baseline_goroutines",
		"peak_heap_alloc_bytes", "peak_heap_sys_bytes", "peak_rss_bytes",
		"heap_alloc_delta_bytes", "heap_sys_delta_bytes", "rss_delta_bytes", "rss_source",
		"heap_sample_interval_ms", "rss_sample_interval_ms",
		"num_gc_delta", "gc_pause_total_delta_ms", "gc_cpu_fraction_since_start",
		"peak_goroutines", "goroutines_delta",
	} {
		if _, ok := memory[key]; !ok {
			t.Errorf("memory misses the key %q", key)
		}
	}
	for _, key := range []string{"num_gc", "gc_pause_total_ms", "gc_cpu_fraction"} {
		if _, ok := memory[key]; ok {
			t.Errorf("memory holds the ambiguous key %q", key)
		}
	}
	// The probe sample holds no successful RSS read. A platform with an RSS
	// read method reports "failed". A platform without one reports "none".
	wantRSSSource := "failed"
	if rssSourceName == loadRSSSourceNone {
		wantRSSSource = "none"
	}
	if memory["rss_source"] != wantRSSSource {
		t.Errorf("rss_source=%v, want %q when no RSS read succeeded", memory["rss_source"], wantRSSSource)
	}
	if memory["peak_rss_bytes"] != nil {
		t.Errorf("peak_rss_bytes=%v, want null when the RSS read failed", memory["peak_rss_bytes"])
	}
	if memory["baseline_rss_bytes"] != nil {
		t.Errorf("baseline_rss_bytes=%v, want null when the RSS read failed", memory["baseline_rss_bytes"])
	}
	if memory["rss_delta_bytes"] != nil {
		t.Errorf("rss_delta_bytes=%v, want null when the RSS read failed", memory["rss_delta_bytes"])
	}

	// The fixture shape and the limits carry the values of the input.
	if got := configuration["lines_per_source"]; got != float64(3) {
		t.Errorf("lines_per_source=%v, want 3", got)
	}
	if got := configuration["line_bytes"]; got != float64(8) {
		t.Errorf("line_bytes=%v, want 8", got)
	}
	if got := configuration["scope_members"]; got != float64(2) {
		t.Errorf("scope_members=%v, want 2", got)
	}
	if got := configuration["source_cache_ttl"]; got != "5m0s" {
		t.Errorf("source_cache_ttl=%v, want 5m0s", got)
	}
	if got := limits["max_incident_response_bytes"]; got != float64(4194304) {
		t.Errorf("max_incident_response_bytes=%v, want 4194304", got)
	}
	if got := limits["source_cache_ttl"]; got != "5m0s" {
		t.Errorf("limits source_cache_ttl=%v, want the duration string 5m0s", got)
	}

	// The memory fields carry the sample values with their stated bases.
	// The probe sample holds baseline heap 512 and peak heap 1024, so the
	// delta is 512. The heap sys baseline is 1024 and its peak is 2048, so
	// its delta is 1024. The RSS read failed in the probe, so the RSS fields
	// are null.
	if got := memory["baseline_heap_alloc_bytes"]; got != float64(512) {
		t.Errorf("baseline_heap_alloc_bytes=%v, want 512", got)
	}
	if got := memory["peak_heap_alloc_bytes"]; got != float64(1024) {
		t.Errorf("peak_heap_alloc_bytes=%v, want 1024", got)
	}
	if got := memory["peak_heap_sys_bytes"]; got != float64(2048) {
		t.Errorf("peak_heap_sys_bytes=%v, want 2048", got)
	}
	if got := memory["heap_alloc_delta_bytes"]; got != float64(512) {
		t.Errorf("heap_alloc_delta_bytes=%v, want 512 (1024-512)", got)
	}
	if got := memory["baseline_heap_sys_bytes"]; got != float64(1024) {
		t.Errorf("baseline_heap_sys_bytes=%v, want 1024", got)
	}
	if got := memory["heap_sys_delta_bytes"]; got != float64(1024) {
		t.Errorf("heap_sys_delta_bytes=%v, want 1024 (2048-1024)", got)
	}
	if got := memory["peak_goroutines"]; got != float64(7) {
		t.Errorf("peak_goroutines=%v, want 7", got)
	}
	if got := memory["baseline_goroutines"]; got != float64(3) {
		t.Errorf("baseline_goroutines=%v, want 3", got)
	}
	if got := memory["goroutines_delta"]; got != float64(4) {
		t.Errorf("goroutines_delta=%v, want 4 (7-3)", got)
	}
	if got := memory["num_gc_delta"]; got != float64(2) {
		t.Errorf("num_gc_delta=%v, want the scenario delta 2", got)
	}
	if got := memory["gc_pause_total_delta_ms"]; got != float64(2500) {
		t.Errorf("gc_pause_total_delta_ms=%v, want the scenario delta 2500", got)
	}
	if got := memory["gc_cpu_fraction_since_start"]; got != 0.01 {
		t.Errorf("gc_cpu_fraction_since_start=%v, want 0.01", got)
	}
	if got := memory["heap_sample_interval_ms"]; got != float64(10) {
		t.Errorf("heap_sample_interval_ms=%v, want 10", got)
	}
	if got := memory["rss_sample_interval_ms"]; got != float64(100) {
		t.Errorf("rss_sample_interval_ms=%v, want 100", got)
	}

	outcome := reportObject(t, top, "outcome")
	for _, key := range []string{
		"result", "calls", "fixture_requests", "readings", "items_returned",
		"byte_size", "byte_budget", "selection_truncated", "byte_budget_truncated",
		"delivery_complete", "omitted_items", "cache_state",
	} {
		if _, ok := outcome[key]; !ok {
			t.Errorf("outcome misses the key %q", key)
		}
	}
	if got := outcome["result"]; got != "pass" {
		t.Errorf("result=%v, want pass", got)
	}
	if got := outcome["calls"]; got != float64(1) {
		t.Errorf("calls=%v, want 1", got)
	}
	if got := outcome["fixture_requests"]; got != float64(2) {
		t.Errorf("fixture_requests=%v, want 2", got)
	}
	if got := outcome["readings"]; got != float64(2) {
		t.Errorf("readings=%v, want 2", got)
	}
	if got := outcome["items_returned"]; got != float64(1) {
		t.Errorf("items_returned=%v, want 1", got)
	}
	if got := outcome["byte_size"]; got != float64(100) {
		t.Errorf("byte_size=%v, want 100", got)
	}
	if got := outcome["byte_budget"]; got != float64(4194304) {
		t.Errorf("byte_budget=%v, want 4194304", got)
	}
	if got := outcome["selection_truncated"]; got != true {
		t.Errorf("selection_truncated=%v, want true", got)
	}
	if got := outcome["byte_budget_truncated"]; got != false {
		t.Errorf("byte_budget_truncated=%v, want false", got)
	}
	if got := outcome["delivery_complete"]; got != false {
		t.Errorf("delivery_complete=%v, want false", got)
	}
	if got := outcome["omitted_items"]; got != float64(3) {
		t.Errorf("omitted_items=%v, want 3", got)
	}
	if got := outcome["cache_state"]; got != "disabled" {
		t.Errorf("cache_state=%v, want disabled", got)
	}
}

// TestLoadReportJournalLimits proves that the report records the journal
// bounds of an enabled journal. The journal retains entries in the process
// memory that the scenarios measure, so a report without these bounds cannot
// tie a memory result to its configuration.
func TestLoadReportJournalLimits(t *testing.T) {
	in := probeLoadReportInput(t)
	in.app = limitsApp(t, loadReportJournalConfig)
	top := probeReportMap(t, in)
	limits := reportObject(t, reportObject(t, top, "configuration"), "limits")
	if got := limits["journal_max_entries"]; got != float64(5) {
		t.Errorf("journal_max_entries=%v, want the configured 5", got)
	}
	if got := limits["journal_max_bytes"]; got != float64(65536) {
		t.Errorf("journal_max_bytes=%v, want the configured 65536", got)
	}
}

// TestLoadReportIdentityMatchesGit proves that a written report carries the
// source identity that git reads at the module root. The identity hashes
// match an independent recomputation with the same Git commands. These
// assertions need git, so the test skips when git is unavailable and no
// report was requested.
func TestLoadReportIdentityMatchesGit(t *testing.T) {
	skipWithoutGitAndNoReport(t)
	top := runLoadReport(t, t.TempDir(), probeLoadReportInput(t))
	if revision, _ := top["source_revision"].(string); revision == "" {
		t.Error("report misses source_revision")
	}
	root, err := filepath.EvalSymlinks(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := top["tracked_diff_sha256"], expectedTrackedDiffSHA256(t, root); got != want {
		t.Errorf("tracked_diff_sha256=%v, want %v", got, want)
	}
	if got, want := top["working_tree_identity_sha256"], expectedWorkingTreeIdentitySHA256(t, root); got != want {
		t.Errorf("working_tree_identity_sha256=%v, want %v", got, want)
	}
}

// newLoadIdentityRepo builds a synthetic Git repository in a temporary
// directory. The identity hash functions take a root parameter, so the
// discrimination test runs against this repository and writes no file into
// the real working tree.
func newLoadIdentityRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=load-test",
			"GIT_AUTHOR_EMAIL=load-test@example.invalid",
			"GIT_COMMITTER_NAME=load-test",
			"GIT_COMMITTER_EMAIL=load-test@example.invalid",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "tracked.txt")
	git("-c", "commit.gpgsign=false", "commit", "-q", "-m", "initial")
	return root
}

// TestLoadReportIdentityDiscriminates proves that two different working trees
// produce two different identity hashes. It runs against a synthetic
// repository in a temporary directory, so a killed test binary leaves no file
// in the real working tree. An untracked file changes the working tree
// identity hash and leaves the tracked diff hash unchanged. A tracked edit
// changes both hashes.
func TestLoadReportIdentityDiscriminates(t *testing.T) {
	skipWithoutGitAndNoReport(t)
	root := newLoadIdentityRepo(t)

	cleanTracked := trackedDiffSHA256(t, root)
	cleanIdentity := workingTreeIdentitySHA256(t, root)

	if err := os.WriteFile(filepath.Join(root, "untracked.txt"), []byte("probe\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := trackedDiffSHA256(t, root); got != cleanTracked {
		t.Errorf("an untracked file changed tracked_diff_sha256: %s vs %s", got, cleanTracked)
	}
	if got := workingTreeIdentitySHA256(t, root); got == cleanIdentity {
		t.Errorf("an untracked file left working_tree_identity_sha256 unchanged: %s", got)
	}

	if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := trackedDiffSHA256(t, root); got == cleanTracked {
		t.Errorf("a tracked edit left tracked_diff_sha256 unchanged: %s", got)
	}
	if got := workingTreeIdentitySHA256(t, root); got == cleanIdentity {
		t.Errorf("a tracked edit left working_tree_identity_sha256 unchanged: %s", got)
	}
}

// TestLoadReportIdentityQuotedPath proves that the identity hash functions
// handle an untracked path that git would quote without -z: a non-ASCII name,
// a name with a newline, and a name with a double quote. The ls-files call
// uses -z, so each path reaches the hash as its raw bytes instead of a quoted
// form that would break the hash-object call.
func TestLoadReportIdentityQuotedPath(t *testing.T) {
	skipWithoutGitAndNoReport(t)
	root := newLoadIdentityRepo(t)

	cleanIdentity := workingTreeIdentitySHA256(t, root)

	for _, name := range []string{"nonascii-é.txt", "with\nnewline.txt", `with"quote.txt`} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("probe\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := workingTreeIdentitySHA256(t, root)
	if got == cleanIdentity {
		t.Error("quoted untracked paths left working_tree_identity_sha256 unchanged")
	}
	// The independent recomputation must agree, so the implementation and
	// the probe read the same raw paths.
	if want := expectedWorkingTreeIdentitySHA256(t, root); got != want {
		t.Errorf("working_tree_identity_sha256=%s, want %s", got, want)
	}
}

// gitProbeOutput runs one git command at the given root for the independent
// recomputation of the report identity hashes.
func gitProbeOutput(t *testing.T, root string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return out
}

// expectedTrackedDiffSHA256 recomputes the tracked diff hash from the Git
// commands of scripts/test-e2e.sh, independent of the implementation.
func expectedTrackedDiffSHA256(t *testing.T, root string) string {
	t.Helper()
	sum := sha256.Sum256(gitProbeOutput(t, root, "diff", "--binary", "HEAD"))
	return hex.EncodeToString(sum[:])
}

// expectedWorkingTreeIdentitySHA256 recomputes the working tree identity hash
// with the same Git commands as the implementation, through a separate code
// path. The ls-files call uses -z, so a path that git would quote reaches the
// hash as its raw bytes.
func expectedWorkingTreeIdentitySHA256(t *testing.T, root string) string {
	t.Helper()
	h := sha256.New()
	h.Write(gitProbeOutput(t, root, "diff", "--binary", "HEAD"))
	out := gitProbeOutput(t, root, "ls-files", "-z", "--others", "--exclude-standard")
	var files []string
	for _, file := range strings.Split(string(out), "\x00") {
		if file != "" {
			files = append(files, file)
		}
	}
	slices.Sort(files)
	for _, file := range files {
		hash := strings.TrimSpace(string(gitProbeOutput(t, root, "hash-object", file)))
		_, _ = fmt.Fprintf(h, "%s  %s\n", hash, file)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// TestLoadReportRSSAvailable proves that the report names the platform RSS
// method and carries the peak and the baseline when the RSS read succeeded.
func TestLoadReportRSSAvailable(t *testing.T) {
	in := probeLoadReportInput(t)
	in.sample.rssAvailable = true
	in.sample.baselineRSSAvailable = true
	in.sample.baselineRSSBytes = 2048
	top := probeReportMap(t, in)
	memory := reportObject(t, top, "memory")
	if memory["rss_source"] != rssSourceName {
		t.Errorf("rss_source=%v, want %q", memory["rss_source"], rssSourceName)
	}
	if got := memory["peak_rss_bytes"]; got != float64(4096) {
		t.Errorf("peak_rss_bytes=%v, want 4096", got)
	}
	if got := memory["baseline_rss_bytes"]; got != float64(2048) {
		t.Errorf("baseline_rss_bytes=%v, want 2048", got)
	}
	if got := memory["rss_delta_bytes"]; got != float64(2048) {
		t.Errorf("rss_delta_bytes=%v, want 2048 (4096-2048)", got)
	}
}

// TestLoadReportMemoryTargetFollowsRuntime proves that the report records the
// soft memory limit and the GC parallelism in force when it writes, so two
// runs with different runtime targets stay distinguishable. The runtime reads
// GOMEMLIMIT only at the process start, so the test sets the limit through the
// runtime API, which is what the report records.
func TestLoadReportMemoryTargetFollowsRuntime(t *testing.T) {
	previousLimit := debug.SetMemoryLimit(512 << 20)
	t.Cleanup(func() { debug.SetMemoryLimit(previousLimit) })
	previousProcs := runtime.GOMAXPROCS(2)
	t.Cleanup(func() { runtime.GOMAXPROCS(previousProcs) })

	top := probeReportMap(t, probeLoadReportInput(t))
	if got := top["gomemlimit_bytes"]; got != float64(512<<20) {
		t.Errorf("gomemlimit_bytes=%v, want %d", got, 512<<20)
	}
	if got := top["gomaxprocs"]; got != float64(2) {
		t.Errorf("gomaxprocs=%v, want 2", got)
	}
}

// TestLoadReportResultFollowsOutcome proves that the report result follows the
// observed source outcomes, not a fixed literal. A failed reading changes the
// result. A structural row stays outside the result. A bundle with no reading
// at all reports "no_readings", because an empty list must not look healthy.
func TestLoadReportResultFollowsOutcome(t *testing.T) {
	in := probeLoadReportInput(t)
	in.bundle.Sources[0].Status = "error"
	top := probeReportMap(t, in)
	outcome := reportObject(t, top, "outcome")
	if got := outcome["result"]; got != "fail" {
		t.Errorf("result=%v, want fail when a reading is not ok", got)
	}

	in = probeLoadReportInput(t)
	in.bundle.Sources[0].Status = "skipped"
	top = probeReportMap(t, in)
	outcome = reportObject(t, top, "outcome")
	if got := outcome["result"]; got != "pass" {
		t.Errorf("result=%v, want pass when only a structural row is not ok", got)
	}
	if got := outcome["readings"]; got != float64(1) {
		t.Errorf("readings=%v, want 1 when one row is structural", got)
	}

	// A bundle whose rows are all structural has no reading. The result must
	// not claim pass.
	in = probeLoadReportInput(t)
	in.bundle.Sources[0].Status = "absent"
	in.bundle.Sources[1].Status = "skipped"
	top = probeReportMap(t, in)
	outcome = reportObject(t, top, "outcome")
	if got := outcome["result"]; got != "no_readings" {
		t.Errorf("result=%v, want no_readings when every row is structural", got)
	}
	if got := outcome["readings"]; got != float64(0) {
		t.Errorf("readings=%v, want 0 when every row is structural", got)
	}
}

// TestLoadReportOutcomeFollowsBundle proves that the omission fields of the
// report outcome follow the bundle, so the report names the limit that
// omitted items. A byte budget trim and a complete bundle map to different
// fields.
func TestLoadReportOutcomeFollowsBundle(t *testing.T) {
	in := probeLoadReportInput(t)
	in.bundle.SelectionTruncated = false
	in.bundle.ByteBudgetTruncated = true
	in.bundle.DeliveryComplete = false
	in.bundle.OmittedItems = 5
	outcome := reportObject(t, probeReportMap(t, in), "outcome")
	if got := outcome["selection_truncated"]; got != false {
		t.Errorf("selection_truncated=%v, want false", got)
	}
	if got := outcome["byte_budget_truncated"]; got != true {
		t.Errorf("byte_budget_truncated=%v, want true", got)
	}
	if got := outcome["delivery_complete"]; got != false {
		t.Errorf("delivery_complete=%v, want false", got)
	}
	if got := outcome["omitted_items"]; got != float64(5) {
		t.Errorf("omitted_items=%v, want 5", got)
	}

	in = probeLoadReportInput(t)
	in.bundle.SelectionTruncated = false
	in.bundle.DeliveryComplete = true
	in.bundle.OmittedItems = 0
	outcome = reportObject(t, probeReportMap(t, in), "outcome")
	if got := outcome["selection_truncated"]; got != false {
		t.Errorf("selection_truncated=%v, want false", got)
	}
	if got := outcome["byte_budget_truncated"]; got != false {
		t.Errorf("byte_budget_truncated=%v, want false", got)
	}
	if got := outcome["delivery_complete"]; got != true {
		t.Errorf("delivery_complete=%v, want true for a complete bundle", got)
	}
	if got := outcome["omitted_items"]; got != float64(0) {
		t.Errorf("omitted_items=%v, want 0", got)
	}
}

// TestLoadReportDirRefusal proves that the report directory check refuses an
// in-tree path before it creates anything. It refuses a path that reaches the
// repository through a symbolic link before it creates anything. On a
// case-insensitive filesystem, it refuses a case-varied path that names the
// repository. It creates an external directory. It accepts an external
// case-varied path.
func TestLoadReportDirRefusal(t *testing.T) {
	root, err := filepath.EvalSymlinks(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	inTree := filepath.Join(root, "zz-load-in-tree-probe")
	if _, err := resolveLoadReportDir(root, inTree); err == nil {
		t.Fatal("an in-tree report directory was accepted")
	}
	if _, err := os.Stat(inTree); !os.IsNotExist(err) {
		t.Fatalf("the in-tree refusal created the directory: %v", err)
	}

	link := filepath.Join(t.TempDir(), "zz-load-link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	throughLink := filepath.Join(link, "zz-load-symlink-probe")
	if _, err := resolveLoadReportDir(root, throughLink); err == nil {
		t.Fatal("a report directory that reaches the repository through a symbolic link was accepted")
	}
	if _, err := os.Stat(filepath.Join(root, "zz-load-symlink-probe")); !os.IsNotExist(err) {
		t.Fatalf("the symlinked refusal created the directory: %v", err)
	}

	outside := filepath.Join(t.TempDir(), "reports")
	resolved, err := resolveLoadReportDir(root, outside)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		t.Fatalf("the external directory was not created: %v", err)
	}

	t.Run("case-varied path", func(t *testing.T) {
		// A case-insensitive filesystem resolves a case-varied path to the
		// same directory. The refusal must compare file identity, not path
		// text, so this path is refused before it creates anything.
		rootInfo, err := os.Stat(root)
		if err != nil {
			t.Fatal(err)
		}
		varied := swapPathCase(root)
		variedInfo, err := os.Stat(varied)
		if err != nil || !os.SameFile(variedInfo, rootInfo) {
			t.Skip("the filesystem resolves this path case sensitively")
		}
		probe := filepath.Join(varied, "zz-load-case-probe")
		t.Cleanup(func() {
			if err := os.RemoveAll(probe); err != nil {
				t.Errorf("cleanup of the case probe failed: %v", err)
			}
		})
		if _, err := resolveLoadReportDir(root, probe); err == nil {
			t.Fatal("a case-varied in-tree report directory was accepted")
		}
		if _, err := os.Stat(filepath.Join(root, "zz-load-case-probe")); !os.IsNotExist(err) {
			t.Fatalf("the case-varied refusal created the directory: %v", err)
		}

		// An external case-varied path stays accepted, so the identity
		// comparison refuses only the repository and nothing else.
		outsideBase := t.TempDir()
		variedOutside := filepath.Join(swapPathCase(outsideBase), "reports")
		if _, err := resolveLoadReportDir(root, variedOutside); err != nil {
			t.Fatalf("an external case-varied path was refused: %v", err)
		}
		if _, err := os.Stat(filepath.Join(outsideBase, "reports")); err != nil {
			t.Fatalf("the external case-varied directory was not created: %v", err)
		}
	})
}

// swapPathCase swaps the letter case of every character of path. On a
// case-insensitive filesystem the result names the same location as path. On
// a case-sensitive filesystem it names no existing location, so a probe can
// tell the two filesystems apart.
func swapPathCase(path string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.IsUpper(r):
			return unicode.ToLower(r)
		case unicode.IsLower(r):
			return unicode.ToUpper(r)
		}
		return r
	}, path)
}
