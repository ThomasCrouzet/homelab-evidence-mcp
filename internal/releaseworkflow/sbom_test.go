package releaseworkflow

import (
	"os/exec"
	"strings"
	"testing"
)

// stepIndex returns the index of the named step of a job, or -1.
func stepIndex(job Job, name string) int {
	for index, step := range job.Steps {
		if step.Name == name {
			return index
		}
	}
	return -1
}

// TestVerifyJobChecksReproducibilityAndGeneratesSBOM proves that the build job
// gates the release on a clean rebuild and on an SBOM that names the candidate.
// The SBOM is written outside dist/, so the signing job receives the same
// inputs as before.
func TestVerifyJobChecksReproducibilityAndGeneratesSBOM(t *testing.T) {
	workflow := loadRelease(t)
	verify := job(t, workflow, "verify")
	text := workflow.Text("verify")

	for _, want := range []string{
		"./scripts/check-reproducible-build.sh",
		"cmd/sbom",
		"sbom.spdx.json",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the verify job does not contain %q", want)
		}
	}

	build := stepIndex(verify, "Build matrix")
	repro := stepIndex(verify, "Reproducible build check")
	if build < 0 || repro < 0 {
		t.Fatalf("the verify job lacks the build step or the reproducible build check")
	}
	if repro < build {
		t.Error("the reproducible build check runs before the build matrix")
	}

	// The secret scan can leave its report in the checkout, and Go then stamps
	// the binaries as modified.
	scan := stepIndex(verify, "Secret scan")
	clean := stepIndex(verify, "Clean source tree")
	if scan < 0 || clean < 0 {
		t.Fatalf("the verify job lacks the secret scan or the clean tree step")
	}
	if clean < scan || clean != build-1 {
		t.Error("the clean tree step does not run after the secret scan and directly before the build matrix")
	}
	for _, want := range []string{"rm -f results.sarif", "git status --porcelain", "exit 1"} {
		if !strings.Contains(verify.Steps[clean].Run, want) {
			t.Errorf("the clean tree step does not contain %q", want)
		}
	}
	if !strings.Contains(verify.Steps[repro].Run, "set -euo pipefail") {
		t.Error("the reproducible build check does not stop on the first failure")
	}

	licenses := stepIndex(verify, "Third-party licenses")
	generate := stepIndex(verify, "Generate SBOM")
	if licenses < 0 || generate < 0 {
		t.Fatalf("the verify job lacks the license step or the SBOM step")
	}
	if generate < licenses {
		t.Error("the SBOM step runs before the license files exist")
	}
	if !strings.Contains(verify.Steps[generate].Run, "$RUNNER_TEMP/sbom.spdx.json") {
		t.Error("the SBOM step does not write the document outside dist/")
	}

	uploaded := false
	for _, step := range verify.Steps {
		if step.Uses != "" && step.With["name"] == "release-sbom" {
			uploaded = true
		}
	}
	if !uploaded {
		t.Error("the verify job uploads no release-sbom artifact")
	}
}

// TestChecksumsJobCoversTheSBOM proves that the checksum job adds the SBOM to
// the final set before it writes SHA256SUMS, so the published checksum file
// covers the document too.
func TestChecksumsJobCoversTheSBOM(t *testing.T) {
	workflow := loadRelease(t)
	checksums := job(t, workflow, "checksums")
	if !checksums.HasNeed("verify") {
		t.Errorf("the checksum job needs %v, want verify for the SBOM artifact", checksums.NeedNames())
	}

	download := -1
	for index, step := range checksums.Steps {
		if step.Uses != "" && step.With["name"] == "release-sbom" {
			download = index
		}
	}
	write := stepIndex(checksums, "Write SHA256SUMS")
	if download < 0 {
		t.Fatal("the checksum job downloads no release-sbom artifact")
	}
	if write < 0 {
		t.Fatal("the checksum job has no Write SHA256SUMS step")
	}
	if download > write {
		t.Error("the checksum job writes SHA256SUMS before it downloads the SBOM")
	}

	body := checksums.Steps[write].Run
	if count := strings.Count(body, "sbom.spdx.json"); count < 2 {
		t.Errorf("the Write SHA256SUMS step names sbom.spdx.json %d times, want the hash line and the expected list", count)
	}
	if !strings.Contains(body, "sha256sum -c SHA256SUMS") {
		t.Error("the checksum job no longer verifies its own output")
	}
}

// TestReproducibleBuildScriptSelfTest runs the self-test of the reproducible
// build script. The self-test proves that the comparison detects a byte
// difference, a missing file, and an extra file.
func TestReproducibleBuildScriptSelfTest(t *testing.T) {
	cmd := exec.Command("bash", "../../scripts/check-reproducible-build.sh", "--self-test")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the script self-test failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "self-test ok") {
		t.Errorf("the self-test printed %q, want the ok line", out)
	}
}
