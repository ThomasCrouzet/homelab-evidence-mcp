package releaseworkflow

import (
	"strings"
	"testing"
)

// TestReleaseNotesNameTheBundleAndTheDocumentation proves that the release
// notes name the immutable schema bundle and the matching documentation of
// the tag, and that the publish job refuses to publish a release whose body
// does not name both links. The verify job writes the links into the notes
// and into a file that travels with them, so the publish job checks the exact
// links that the notes name.
func TestReleaseNotesNameTheBundleAndTheDocumentation(t *testing.T) {
	workflow := loadRelease(t)
	verify := job(t, workflow, "verify")
	publish := job(t, workflow, "publish")

	prepare := stepIndex(verify, "Prepare release notes")
	if prepare < 0 {
		t.Fatal("the verify job has no Prepare release notes step")
	}
	prep := verify.Steps[prepare].Run
	for _, want := range []string{
		"internal/version/version.go",
		"schemas/v",
		"expected-links.txt",
		"Schema bundle",
		"Documentation",
	} {
		if !strings.Contains(prep, want) {
			t.Errorf("the Prepare release notes step does not contain %q", want)
		}
	}

	// The notes and the expected links travel in one artifact.
	uploaded := false
	for _, step := range verify.Steps {
		if step.Uses != "" && step.With["name"] == "release-notes" {
			uploaded = true
			for _, want := range []string{"release-notes.md", "expected-links.txt"} {
				if !strings.Contains(step.With["path"], want) {
					t.Errorf("the release-notes artifact path does not name %s", want)
				}
			}
		}
	}
	if !uploaded {
		t.Error("the verify job uploads no release-notes artifact")
	}

	// The publish job checks the body of the draft after it exists and
	// before it publishes.
	create := stepIndex(publish, "Create draft release")
	check := stepIndex(publish, "Verify release notes links")
	publishRelease := stepIndex(publish, "Publish immutable release")
	if create < 0 || check < 0 || publishRelease < 0 {
		t.Fatalf("the publish job lacks a step: create %d, check %d, publish %d", create, check, publishRelease)
	}
	if create >= check || check >= publishRelease {
		t.Error("the link check does not run after the draft exists and before the release publishes")
	}
	body := publish.Steps[check].Run
	for _, want := range []string{"gh release view", "--json body", "expected-links.txt", "grep -qF"} {
		if !strings.Contains(body, want) {
			t.Errorf("the Verify release notes links step does not contain %q", want)
		}
	}
	if !strings.Contains(publish.Steps[check].Env["GH_TOKEN"], "github.token") {
		t.Error("the Verify release notes links step reads no token")
	}
	if !strings.Contains(body, "set -euo pipefail") {
		t.Error("the Verify release notes links step does not stop on the first failure")
	}
}
