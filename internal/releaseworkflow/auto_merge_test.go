package releaseworkflow

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	updateMajor = "version-update:semver-major"
	updateMinor = "version-update:semver-minor"
	updatePatch = "version-update:semver-patch"
)

// metadataOutput matches a step env value that reads one output of the
// Dependabot metadata step.
var metadataOutput = regexp.MustCompile(`^\$\{\{ steps\.metadata\.outputs\.([a-z-]+) \}\}$`)

// update is one entry of the updated-dependencies-json output.
type update struct {
	Name     string `json:"dependencyName"`
	Type     string `json:"updateType"`
	Previous string `json:"prevVersion"`
	New      string `json:"newVersion"`
}

// metadataOutputs gives the outputs that dependabot/fetch-metadata sets for a
// pull request. The action takes update-type from the highest level of the
// group, but it takes the two versions from the first entry only.
func metadataOutputs(t *testing.T, updates []update) map[string]string {
	t.Helper()
	encoded, err := json.Marshal(updates)
	if err != nil {
		t.Fatalf("encode the updates: %v", err)
	}
	outputs := map[string]string{
		"updated-dependencies-json": string(encoded),
		"update-type":               "",
		"previous-version":          "",
		"new-version":               "",
	}
	if len(updates) == 0 {
		return outputs
	}
	outputs["previous-version"] = updates[0].Previous
	outputs["new-version"] = updates[0].New
	for _, level := range []string{updatePatch, updateMinor, updateMajor} {
		for _, entry := range updates {
			if entry.Type == level {
				outputs["update-type"] = level
			}
		}
	}
	return outputs
}

// classifyStep returns the classification step of the auto-merge workflow.
func classifyStep(t *testing.T) Step {
	t.Helper()
	workflow, err := Load(filepath.Join(workflowDir, "dependabot-auto-merge.yml"))
	if err != nil {
		t.Fatalf("load the auto-merge workflow: %v", err)
	}
	for _, step := range job(t, workflow, "enable-auto-merge").Steps {
		if step.ID == "update_class" {
			return step
		}
	}
	t.Fatal("step update_class is absent")
	return Step{}
}

// classify runs the script of the workflow file and returns its auto_merge
// output. The shell options are those of the GitHub "shell: bash" setting.
func classify(t *testing.T, step Step, outputs map[string]string) string {
	t.Helper()
	outputFile := filepath.Join(t.TempDir(), "output")
	environment := []string{"PATH=" + os.Getenv("PATH"), "GITHUB_OUTPUT=" + outputFile}
	for _, key := range SortedKeys(step.Env) {
		match := metadataOutput.FindStringSubmatch(step.Env[key])
		if match == nil {
			t.Fatalf("env %s does not read a metadata output: %q", key, step.Env[key])
		}
		value, ok := outputs[match[1]]
		if !ok {
			t.Fatalf("env %s reads the unknown output %q", key, match[1])
		}
		environment = append(environment, key+"="+value)
	}
	command := exec.Command("bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", step.Run)
	command.Env = environment
	if log, err := command.CombinedOutput(); err != nil {
		t.Fatalf("run the classify script: %v\n%s", err, log)
	}
	written, err := os.ReadFile(outputFile)
	if err != nil {
		t.Fatalf("read the step output: %v", err)
	}
	value, ok := strings.CutPrefix(strings.TrimSpace(string(written)), "auto_merge=")
	if !ok || (value != "true" && value != "false") {
		t.Fatalf("unexpected step output: %q", written)
	}
	return value
}

// TestAutoMergeClassifiesEveryUpdate runs the real classify script. The stdio
// E2E suite cannot detect this failure: a grouped pull request can merge a 0.x
// minor or a pre-release without a human decision when only its first entry is
// checked. A missing tool fails the test, because a skip would hide the check.
func TestAutoMergeClassifiesEveryUpdate(t *testing.T) {
	for _, tool := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("this test needs %s on PATH: %v", tool, err)
		}
	}
	step := classifyStep(t)
	if strings.Contains(step.Run, "${{") {
		t.Fatal("the classify script contains an expression; pass data through env")
	}

	stablePatch := update{"example.com/a", updatePatch, "1.9.0", "1.9.1"}
	stableMinor := update{"example.com/b", updateMinor, "v1.8.0", "v1.9.1"}
	zeroPatch := update{"example.com/c", updatePatch, "0.4.3", "0.4.4"}
	zeroMinor := update{"example.com/d", updateMinor, "0.50.0", "0.51.0"}
	major := update{"example.com/e", updateMajor, "1.9.1", "2.0.0"}
	betaPatch := update{"example.com/f", updatePatch, "1.0.0-beta.1", "1.0.0-beta.2"}
	betaMinor := update{"example.com/g", updateMinor, "1.1.0", "1.2.0-rc.1"}

	groups := []struct {
		name    string
		updates []update
		want    string
	}{
		{"single patch", []update{stablePatch}, "true"},
		{"single 0.x patch", []update{zeroPatch}, "true"},
		{"stable minor", []update{stableMinor}, "true"},
		{"0.x minor", []update{zeroMinor}, "false"},
		{"0.x to 1.x marked minor", []update{{"a", updateMinor, "0.9.0", "1.0.0"}}, "false"},
		{"major", []update{major}, "false"},
		{"pre-release patch", []update{betaPatch}, "false"},
		{"pre-release minor", []update{betaMinor}, "false"},
		{"all-stable group", []update{stableMinor, stablePatch, zeroPatch}, "true"},
		{"all-stable group, 0.x patch first", []update{zeroPatch, stableMinor}, "true"},
		{"group, stable then 0.x minor", []update{stableMinor, zeroMinor}, "false"},
		{"group, stable patch then beta patch", []update{stablePatch, betaPatch}, "false"},
		{"group, stable then major", []update{stableMinor, major}, "false"},
		{"pinned action patch without versions", []update{{"a", updatePatch, "", ""}}, "true"},
		{"minor without versions", []update{{"a", updateMinor, "", ""}}, "false"},
		{"group, stable then minor without versions", []update{stableMinor, {"a", updateMinor, "", ""}}, "false"},
		{"unknown update type", []update{{"a", "version-update:other", "1.0.0", "1.0.1"}}, "false"},
		{"group, stable then no update type", []update{stablePatch, {"a", "", "1.0.0", "1.0.0"}}, "false"},
		{"version that is not a number", []update{{"a", updatePatch, "1.0.0", "main"}}, "false"},
		{"empty list", []update{}, "false"},
	}
	for _, test := range groups {
		t.Run(test.name, func(t *testing.T) {
			if got := classify(t, step, metadataOutputs(t, test.updates)); got != test.want {
				t.Fatalf("auto_merge=%s, want %s", got, test.want)
			}
		})
	}

	// The other outputs describe a stable patch here, so only the list can
	// refuse the update.
	documents := []struct{ name, document string }{
		{"malformed JSON", `[{"updateType":`},
		{"empty document", ``},
		{"null", `null`},
		{"object in place of a list", `{"a":{"updateType":"version-update:semver-patch","prevVersion":"1.0.0","newVersion":"1.0.1"}}`},
		{"entry that is not an object", `["version-update:semver-patch"]`},
		{"missing update type", `[{"prevVersion":"1.0.0","newVersion":"1.0.1"}]`},
		{"missing previous version", `[{"updateType":"version-update:semver-patch","newVersion":"1.0.1"}]`},
		{"missing new version", `[{"updateType":"version-update:semver-patch","prevVersion":"1.0.0"}]`},
		{"null version", `[{"updateType":"version-update:semver-patch","prevVersion":null,"newVersion":"1.0.1"}]`},
		{"two documents", `[{"updateType":"version-update:semver-patch","prevVersion":"1.0.0","newVersion":"1.0.1"}] []`},
	}
	for _, test := range documents {
		t.Run(test.name, func(t *testing.T) {
			outputs := metadataOutputs(t, []update{stablePatch})
			outputs["updated-dependencies-json"] = test.document
			if got := classify(t, step, outputs); got != "false" {
				t.Fatalf("auto_merge=%s, want false", got)
			}
		})
	}
}

// TestAutoMergeStepsReadTheClassification keeps the approval and the merge
// behind the classification. A step without the condition ignores its result.
func TestAutoMergeStepsReadTheClassification(t *testing.T) {
	workflow, err := Load(filepath.Join(workflowDir, "dependabot-auto-merge.yml"))
	if err != nil {
		t.Fatalf("load the auto-merge workflow: %v", err)
	}
	guarded := 0
	for _, step := range job(t, workflow, "enable-auto-merge").Steps {
		if !strings.Contains(step.Run, "/reviews") &&
			!strings.Contains(step.Run, "enablePullRequestAutoMerge") {
			continue
		}
		guarded++
		if !strings.Contains(step.If, "steps.update_class.outputs.auto_merge == 'true'") ||
			strings.Contains(step.If, "||") {
			t.Errorf("step %q can run without an accepted update: if %q", step.Name, step.If)
		}
	}
	if guarded != 2 {
		t.Fatalf("found %d approval and merge steps, want 2", guarded)
	}
}
