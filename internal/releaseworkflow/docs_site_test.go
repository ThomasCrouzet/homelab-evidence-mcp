package releaseworkflow

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const docsWorkflow = "docs.yml"

func loadDocs(t *testing.T) Workflow {
	t.Helper()
	workflow, err := Load(filepath.Join(workflowDir, docsWorkflow))
	if err != nil {
		t.Fatalf("load the documentation workflow: %v", err)
	}
	return workflow
}

// docsStep returns the index and the content of one named build step.
func docsStep(t *testing.T, workflow Workflow, name string) (int, Step) {
	t.Helper()
	build := job(t, workflow, "build")
	index := stepIndex(build, name)
	if index < 0 {
		t.Fatalf("the build job has no step %q", name)
	}
	return index, build.Steps[index]
}

// TestDocsResolveStepAcceptsOnlyARelease runs the real script with a stub of
// gh. The site build cannot detect this failure: a tag without a published
// release, or a value that is not a version, would become the site root.
func TestDocsResolveStepAcceptsOnlyARelease(t *testing.T) {
	_, step := docsStep(t, loadDocs(t), "Resolve the latest release")
	if step.ID != "release" {
		t.Errorf("step id = %q, want release", step.ID)
	}
	if len(step.Env) != 1 || step.Env["GH_TOKEN"] != "${{ github.token }}" {
		t.Errorf("env = %v, want only the read-only job token", step.Env)
	}
	tests := []struct {
		name string
		stub string
		want string
	}{
		{"release", `echo v0.5.0`, "tag=v0.5.0\n"},
		{"large numbers", `echo v10.20.30`, "tag=v10.20.30\n"},
		{"no release", `echo "HTTP 404" >&2; exit 1`, ""},
		{"output and failure", `echo v0.5.0; exit 1`, ""},
		{"empty answer", `true`, ""},
		{"null answer", `echo null`, ""},
		{"pre-release name", `echo v0.5.0-rc.1`, ""},
		{"no prefix", `echo 0.5.0`, ""},
		{"branch name", `echo main`, ""},
		{"second output", `printf 'v0.5.0\nevil=1\n'`, ""},
		{"shell text", `echo 'v0.5.0;id'`, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			arguments := filepath.Join(dir, "arguments")
			stub := "#!/usr/bin/env bash\nprintf '%s\\n' \"$*\" > \"$STUB_ARGUMENTS\"\n" + test.stub + "\n"
			if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(stub), 0o700); err != nil {
				t.Fatal(err)
			}
			output := filepath.Join(dir, "output")
			if err := os.WriteFile(output, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			command := exec.Command("bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", step.Run)
			command.Env = []string{
				"PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH"),
				"GITHUB_OUTPUT=" + output,
				"GITHUB_REPOSITORY=owner/name",
				"STUB_ARGUMENTS=" + arguments,
			}
			log, err := command.CombinedOutput()
			if (err == nil) != (test.want != "") {
				t.Errorf("script error = %v, want success %t\n%s", err, test.want != "", log)
			}
			written, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			if string(written) != test.want {
				t.Errorf("step output = %q, want %q", written, test.want)
			}
			// This address leaves out a draft, a pre-release, and a tag
			// that has no release.
			called, err := os.ReadFile(arguments)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(string(called), "api repos/owner/name/releases/latest ") {
				t.Errorf("gh arguments = %q", called)
			}
		})
	}
}

// TestDocsBuildJoinsTheReleaseAndThePreview proves that the content of the
// root comes from the resolved tag, that the tooling comes from the checkout
// of the run, and that the check reads the output that the run uploads.
func TestDocsBuildJoinsTheReleaseAndThePreview(t *testing.T) {
	const tag = "${{ steps.release.outputs.tag }}"
	workflow := loadDocs(t)
	previous := -1
	steps := map[string]Step{}
	for _, name := range []string{
		"Checkout",
		"Resolve the latest release",
		"Checkout the release content",
		"Install dependencies",
		"Test the site tooling",
		"Build the release documentation",
		"Build the preview documentation",
		"Check the combined site",
		"Upload the site",
	} {
		index, step := docsStep(t, workflow, name)
		if index <= previous {
			t.Errorf("step %q is not in order", name)
		}
		previous = index
		steps[name] = step
	}

	if with := steps["Checkout"].With; with["ref"] != "" || with["path"] != "" {
		t.Errorf("the tooling checkout is not the commit of the run: %v", with)
	}
	content := steps["Checkout the release content"]
	if content.With["ref"] != "refs/tags/"+tag || content.With["path"] != "release-content" {
		t.Errorf("release content: %v", content.With)
	}
	for _, name := range []string{"Checkout", "Checkout the release content"} {
		if steps[name].With["persist-credentials"] != "false" {
			t.Errorf("step %q keeps the job token for the later steps", name)
		}
	}
	wantEnv := map[string]map[string]string{
		"Build the release documentation": {
			"DOCS_CHANNEL":      "release",
			"DOCS_VERSION":      tag,
			"DOCS_CONTENT_ROOT": "${{ github.workspace }}/release-content",
		},
		"Build the preview documentation": {"DOCS_CHANNEL": "preview"},
		"Check the combined site":         {"DOCS_VERSION": tag},
	}
	for name, want := range wantEnv {
		if got := steps[name].Env; strings.Join(pairs(got), "\n") != strings.Join(pairs(want), "\n") {
			t.Errorf("step %q env = %v, want %v", name, got, want)
		}
		if steps[name].If != "" {
			t.Errorf("step %q does not run for each event: %s", name, steps[name].If)
		}
	}
	if path := steps["Upload the site"].With["path"]; path != "site/dist" {
		t.Errorf("the run uploads %q", path)
	}
}

func pairs(values map[string]string) []string {
	var out []string
	for _, key := range SortedKeys(values) {
		out = append(out, key+"="+values[key])
	}
	return out
}

// TestDocsWorkflowDeploysOnlyFromMain keeps the permissions, the triggers, and
// the runners of the documentation workflow narrow.
func TestDocsWorkflowDeploysOnlyFromMain(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(workflowDir, docsWorkflow))
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		On          map[string]any    `yaml:"on"`
		Permissions map[string]string `yaml:"permissions"`
		Concurrency struct {
			Group  string `yaml:"group"`
			Cancel string `yaml:"cancel-in-progress"`
		} `yaml:"concurrency"`
	}
	if err := yaml.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	// A release that GITHUB_TOKEN publishes starts no workflow. A release
	// trigger would look correct and would never run.
	if got := SortedKeys(document.On); !slices.Equal(got, []string{"pull_request", "push", "workflow_dispatch"}) {
		t.Errorf("triggers = %v", got)
	}
	push, _ := document.On["push"].(map[string]any)
	if branches, _ := push["branches"].([]any); len(branches) != 1 || branches[0] != "main" {
		t.Errorf("push branches = %v, want main only", push["branches"])
	}
	// llms-full.txt holds README.md and SECURITY.md, so their changes count too.
	wantPaths := []any{"docs/**", "site/**", "README.md", "SECURITY.md", ".github/workflows/docs.yml"}
	for _, event := range []string{"push", "pull_request"} {
		trigger, _ := document.On[event].(map[string]any)
		if paths, _ := trigger["paths"].([]any); !slices.Equal(paths, wantPaths) {
			t.Errorf("%s paths = %v, want %v", event, paths, wantPaths)
		}
	}
	// GitHub keeps one pending run for each group. A run that cannot deploy
	// must stay out of the pages group, or it replaces a pending deployment.
	if got := document.Concurrency.Group; got != "${{ github.ref == 'refs/heads/main' && 'pages' || format('docs-{0}', github.ref) }}" {
		t.Errorf("concurrency group = %q", got)
	}
	if got := document.Concurrency.Cancel; got != "${{ github.ref != 'refs/heads/main' }}" {
		t.Errorf("cancel-in-progress = %q", got)
	}
	// A tolerated failure would let a broken site reach the deployment.
	if strings.Contains(string(data), "continue-on-error") {
		t.Error("the workflow tolerates a failed step")
	}
	if got := pairs(document.Permissions); !slices.Equal(got, []string{"contents=read"}) {
		t.Errorf("workflow permissions = %v", got)
	}

	workflow := loadDocs(t)
	if got := SortedKeys(workflow.Jobs); !slices.Equal(got, []string{"build", "deploy"}) {
		t.Fatalf("jobs = %v", got)
	}
	if got := job(t, workflow, "build").Permissions; len(got) != 0 {
		t.Errorf("the build job raises its permissions: %v", got)
	}
	deploy := job(t, workflow, "deploy")
	if got := pairs(deploy.Permissions); !slices.Equal(got, []string{"contents=read", "id-token=write", "pages=write"}) {
		t.Errorf("deploy permissions = %v", got)
	}

	// A manual run can name another branch, so the event alone is not enough.
	const onMain = "github.event_name != 'pull_request' && github.ref == 'refs/heads/main'"
	if deploy.If != onMain {
		t.Errorf("deploy if = %q", deploy.If)
	}
	for _, name := range []string{"Configure Pages", "Upload the site"} {
		if _, step := docsStep(t, workflow, name); step.If != onMain {
			t.Errorf("step %q if = %q", name, step.If)
		}
	}

	pinned := regexp.MustCompile(`^[a-z-]+/[a-z-]+@[0-9a-f]{40}$`)
	for name, job := range workflow.Jobs {
		if labels := job.RunsOnLabels(); !slices.Equal(labels, []string{"ubuntu-latest"}) {
			t.Errorf("job %q runs on %v", name, labels)
		}
		for _, step := range job.Steps {
			if step.Uses != "" && !pinned.MatchString(step.Uses) {
				t.Errorf("job %q uses %q without a commit SHA", name, step.Uses)
			}
			if strings.Contains(step.Run, "${{") {
				t.Errorf("job %q step %q has an expression in its script", name, step.Name)
			}
		}
	}
}
