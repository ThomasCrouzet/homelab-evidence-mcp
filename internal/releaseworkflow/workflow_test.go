package releaseworkflow

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// workflowDir is the repository workflow directory, relative to this package.
const workflowDir = "../../.github/workflows"

func loadRelease(t *testing.T) Workflow {
	t.Helper()
	workflow, err := Load(filepath.Join(workflowDir, "release.yml"))
	if err != nil {
		t.Fatalf("load the release workflow: %v", err)
	}
	return workflow
}

func job(t *testing.T, workflow Workflow, name string) Job {
	t.Helper()
	found, ok := workflow.Jobs[name]
	if !ok {
		t.Fatalf("job %q is absent", name)
	}
	return found
}

// TestSecretLeaksReportsShellLinesAndJobEnvironments proves the detector works
// before it guards the real workflows. A reference in a step env or a step with
// is correct and must not report.
func TestSecretLeaksReportsShellLinesAndJobEnvironments(t *testing.T) {
	document := []byte(`
jobs:
  leaky-run:
    env:
      TOKEN: ${{ secrets.JOB_TOKEN }}
    steps:
      - name: shell
        run: echo "${{ secrets.RUN_TOKEN }}"
  leaky-job-only:
    steps:
      - name: inline
        run: 'curl -H "Authorization: Bearer ${{ secrets.INLINE_TOKEN }}" example.invalid'
  clean:
    env:
      LITERAL: plain
    steps:
      - name: shell
        env:
          TOKEN: ${{ secrets.STEP_TOKEN }}
        run: echo "$TOKEN"
      - name: action
        uses: example/action@0123456789abcdef0123456789abcdef01234567
        with:
          token: ${{ secrets.WITH_TOKEN }}
`)
	workflow, err := Parse(document)
	if err != nil {
		t.Fatalf("parse the fixture: %v", err)
	}
	findings := workflow.SecretLeaks()
	want := []string{
		`job "leaky-job-only": step 1 "inline": run body`,
		`job "leaky-run": env "TOKEN"`,
		`job "leaky-run": step 1 "shell": run body`,
	}
	if strings.Join(findings, "\n") != strings.Join(want, "\n") {
		t.Fatalf("findings mismatch\n got: %q\nwant: %q", findings, want)
	}
	names := workflow.SecretNames("clean")
	if strings.Join(names, ",") != "STEP_TOKEN" {
		t.Fatalf("step secrets: %v", names)
	}
}

// TestWorkflowsKeepSecretsOutOfShellLines guards every workflow of the
// repository. A secret belongs on a step env or a step with, where the runner
// substitutes it before the shell starts.
func TestWorkflowsKeepSecretsOutOfShellLines(t *testing.T) {
	workflows, err := LoadDir(workflowDir)
	if err != nil {
		t.Fatalf("load the workflows: %v", err)
	}
	if len(workflows) == 0 {
		t.Fatal("no workflow was loaded")
	}
	for name, workflow := range workflows {
		for _, finding := range workflow.SecretLeaks() {
			t.Errorf("%s: %s", name, finding)
		}
	}
	release := workflows["release.yml"]
	if _, ok := release.Jobs["sign-macos"]; !ok {
		t.Fatal("the release workflow has no signing job")
	}
}

// TestVerifyBuildsWithoutFinalChecksums proves that the build job no longer
// writes the published SHA256SUMS. The checksum must cover the signed bytes.
func TestVerifyBuildsWithoutFinalChecksums(t *testing.T) {
	workflow := loadRelease(t)
	verify := job(t, workflow, "verify")
	text := workflow.Text("verify")
	if strings.Contains(text, "SHA256SUMS") {
		t.Error("the build job writes SHA256SUMS before the binaries are signed")
	}
	if !strings.Contains(text, "transfer.sha256") {
		t.Error("the build job writes no transfer checksum")
	}
	if !strings.Contains(text, "grep -c . \"$RUNNER_TEMP/transfer.sha256\"") {
		t.Error("the transfer checksum has no count gate")
	}

	steps := map[string]Step{}
	for _, step := range verify.Steps {
		steps[step.Name] = step
	}
	if step := steps["Upload unsigned release binaries"]; step.With["name"] != "release-dist-unsigned" {
		t.Errorf("the build job uploads %q", step.With["name"])
	}
}

// TestSigningJobIsolatesTheAppleMaterial checks the design of the signing job:
// an ephemeral keychain, no repository code, a blocking notarization gate, and
// removal of the key material on every path.
func TestSigningJobIsolatesTheAppleMaterial(t *testing.T) {
	workflow := loadRelease(t)
	sign := job(t, workflow, "sign-macos")

	if got := sign.EnvironmentName(); got != "release" {
		t.Errorf("environment = %q, want release", got)
	}
	if labels := sign.RunsOnLabels(); len(labels) != 1 || labels[0] != "macos-15" {
		t.Errorf("runs-on = %v, want the GitHub-hosted arm64 macOS runner", labels)
	}
	if len(sign.Permissions) != 1 || sign.Permissions["contents"] != "read" {
		t.Errorf("permissions = %v, want contents: read only", sign.Permissions)
	}
	if !sign.HasNeed("verify") {
		t.Errorf("needs = %v, want verify", sign.NeedNames())
	}
	if sign.Env != nil {
		t.Error("the signing job declares a job-level env")
	}

	pinnedArtifact := regexp.MustCompile(`^actions/(?:download|upload)-artifact@[0-9a-f]{40}$`)
	forbidden := []string{"actions/checkout", "scripts/", "make ", "go build", "go test",
		"cargo", "npm ", "npx ", "actions/cache",
		// The keychain is open in this job: never run a built binary here.
		"./homelab-evidence-mcp", "arch -x86_64"}
	for index, step := range sign.Steps {
		if step.Uses != "" && !pinnedArtifact.MatchString(step.Uses) {
			t.Errorf("step %d uses %q, want a pinned artifact action", index+1, step.Uses)
		}
		for _, word := range forbidden {
			if strings.Contains(step.Run, word) {
				t.Errorf("step %d runs repository code %q", index+1, word)
			}
		}
		if strings.Contains(step.Run, "set -x") {
			t.Errorf("step %d traces its commands", index+1)
		}
		if strings.Contains(step.Run, "secrets.") {
			t.Errorf("step %d puts a secret in a shell line", index+1)
		}
	}

	wantSecrets := []string{
		"APPLE_API_ISSUER",
		"APPLE_API_KEY",
		"APPLE_API_KEY_P8",
		"APPLE_CERTIFICATE",
		"APPLE_CERTIFICATE_PASSWORD",
		"APPLE_SIGNING_IDENTITY",
		"APPLE_TEAM_ID",
	}
	if got := workflow.SecretNames("sign-macos"); strings.Join(got, ",") != strings.Join(wantSecrets, ",") {
		t.Errorf("secrets = %v, want %v", got, wantSecrets)
	}

	text := workflow.Text("sign-macos")
	for _, required := range []string{
		"umask 077",
		"security create-keychain",
		"security set-keychain-settings",
		"security import",
		"security set-key-partition-list",
		"security find-identity -v -p codesigning",
		"codesign --force --options runtime --timestamp",
		"--identifier io.github.thomascrouzet.homelab-evidence-mcp",
		"codesign --verify --strict",
		"grep -qx \"TeamIdentifier=$APPLE_TEAM_ID\"",
		"lipo -archs",
		"spctl -a -vvv -t install",
		"ditto -c -k",
		"xcrun notarytool submit",
		"--wait --timeout 30m --output-format json",
		"[ \"$status\" != 'Accepted' ]",
		"xcrun notarytool log",
	} {
		if !strings.Contains(text, required) {
			t.Errorf("the signing job lacks %q", required)
		}
	}
	if strings.Contains(text, "stapler") {
		t.Error("a bare Mach-O file cannot hold a stapled ticket")
	}

	cleanup := sign.Steps[len(sign.Steps)-1]
	if cleanup.If != "always()" {
		t.Errorf("the last step condition = %q, want always()", cleanup.If)
	}
	for _, required := range []string{
		"security list-keychains -d user -s",
		"security delete-keychain",
		"rm -f",
		"test ! -e \"$keychain\"",
	} {
		if !strings.Contains(cleanup.Run, required) {
			t.Errorf("the cleanup step lacks %q", required)
		}
	}
	if !strings.Contains(cleanup.Run, "grep -Fq -- \"$keychain\"") {
		t.Error("the cleanup step does not assert the keychain list")
	}
}

// TestReleaseJobGraph checks the order that makes the signature meaningful: the
// checksums and the macOS smoke run read the signed bytes, and only a tag push
// publishes.
func TestReleaseJobGraph(t *testing.T) {
	workflow := loadRelease(t)

	if workflow.On.WorkflowDispatch.Inputs["dry_run"].Type != "boolean" {
		t.Error("the manual trigger has no boolean dry_run input")
	}
	if got := workflow.On.WorkflowDispatch.Inputs["dry_run"].Default; got != true {
		t.Errorf("dry_run default = %v, want true", got)
	}
	if len(workflow.On.Push.Tags) != 1 || workflow.On.Push.Tags[0] != "v*.*.*" {
		t.Errorf("push tags = %v, want v*.*.*", workflow.On.Push.Tags)
	}

	checksums := job(t, workflow, "checksums")
	if !checksums.HasNeed("sign-macos") {
		t.Errorf("checksums needs = %v, want sign-macos", checksums.NeedNames())
	}
	if checksums.EnvironmentName() != "" {
		t.Error("the checksum job declares an environment")
	}
	if secrets := workflow.SecretNames("checksums"); len(secrets) != 0 {
		t.Errorf("the checksum job reads secrets %v", secrets)
	}
	if !strings.Contains(workflow.Text("checksums"), "sha256sum -c SHA256SUMS") {
		t.Error("the checksum job does not verify its own output")
	}

	smoke := job(t, workflow, "native-smoke-darwin")
	if !smoke.HasNeed("checksums") {
		t.Errorf("the macOS smoke job needs = %v, want the signed set", smoke.NeedNames())
	}
	if strings.Contains(workflow.Text("native-smoke"), "darwin") {
		t.Error("the unsigned smoke job still lists a macOS target")
	}
	text := workflow.Text("native-smoke-darwin")
	if !strings.Contains(text, "shasum -a 256 -c -") {
		t.Error("the macOS smoke job does not verify the published checksum")
	}
	if !strings.Contains(text, "TestNativeReleaseSmoke") {
		t.Error("the macOS smoke job does not run the smoke suite")
	}

	publish := job(t, workflow, "publish")
	for _, need := range []string{"checksums", "native-smoke", "native-smoke-darwin"} {
		if !publish.HasNeed(need) {
			t.Errorf("publish needs %v without %s", publish.NeedNames(), need)
		}
	}
	if !strings.Contains(publish.If, "github.event_name == 'push'") {
		t.Errorf("publish condition = %q, want a tag push only", publish.If)
	}
	if got := workflow.Text("publish"); !strings.Contains(got, "sha256sum -c SHA256SUMS") {
		t.Error("publish does not verify the transferred checksums")
	}
	attests := false
	for _, step := range publish.Steps {
		if step.Uses != "" && step.With["subject-path"] == "dist/*" {
			attests = true
		}
	}
	if !attests {
		t.Error("publish does not attest the release set")
	}

	// Only one job may hold the signing material.
	for name, block := range workflow.Jobs {
		if name == "sign-macos" {
			continue
		}
		if names := workflow.SecretNames(name); len(names) != 0 {
			t.Errorf("job %q reads secrets %v, want only sign-macos", name, names)
		}
		if block.EnvironmentName() != "" {
			t.Errorf("job %q declares the %q environment", name, block.EnvironmentName())
		}
	}
}

// TestRepositoryWorkflowsParse makes a broken workflow file fail the build with
// a clear message, not with a silent skip in the checks above.
func TestRepositoryWorkflowsParse(t *testing.T) {
	entries, err := os.ReadDir(workflowDir)
	if err != nil {
		t.Fatalf("read %s: %v", workflowDir, err)
	}
	checked := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if !strings.HasSuffix(entry.Name(), ".yml") && !strings.HasSuffix(entry.Name(), ".yaml") {
			continue
		}
		workflow, err := Load(filepath.Join(workflowDir, entry.Name()))
		if err != nil {
			t.Errorf("%s: %v", entry.Name(), err)
			continue
		}
		if len(workflow.Jobs) == 0 {
			t.Errorf("%s declares no job", entry.Name())
		}
		checked++
	}
	if checked < 3 {
		t.Errorf("checked %d workflows, want at least 3", checked)
	}
}
