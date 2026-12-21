// Package releaseworkflow inspects the GitHub Actions workflows that build,
// sign and publish a release. The checks run as tests, so a workflow change
// that puts a secret in a shell line or in a job environment fails the build
// instead of reaching a release run.
package releaseworkflow

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Workflow is the part of a workflow file that the checks read.
type Workflow struct {
	On   Trigger        `yaml:"on"`
	Jobs map[string]Job `yaml:"jobs"`
}

// Trigger holds the event triggers that these checks read.
type Trigger struct {
	Push struct {
		Tags []string `yaml:"tags"`
	} `yaml:"push"`
	WorkflowDispatch struct {
		Inputs map[string]Input `yaml:"inputs"`
	} `yaml:"workflow_dispatch"`
}

// Input is one workflow_dispatch input.
type Input struct {
	Type    string `yaml:"type"`
	Default any    `yaml:"default"`
}

// Job is the part of one job that the checks read.
type Job struct {
	Name        string            `yaml:"name"`
	RunsOn      any               `yaml:"runs-on"`
	Needs       any               `yaml:"needs"`
	If          string            `yaml:"if"`
	Environment any               `yaml:"environment"`
	Permissions map[string]string `yaml:"permissions"`
	Env         map[string]string `yaml:"env"`
	Steps       []Step            `yaml:"steps"`
}

// Step is one step of a job.
type Step struct {
	ID   string            `yaml:"id"`
	Name string            `yaml:"name"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	If   string            `yaml:"if"`
	Env  map[string]string `yaml:"env"`
	With map[string]string `yaml:"with"`
}

// secretReference matches a reference to a repository, environment or
// organisation secret in an expression.
var secretReference = regexp.MustCompile(`secrets\.([A-Za-z0-9_]+)`)

// Parse decodes a workflow document.
func Parse(data []byte) (Workflow, error) {
	var workflow Workflow
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		return Workflow{}, err
	}
	return workflow, nil
}

// Load decodes one workflow file.
func Load(path string) (Workflow, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Workflow{}, err
	}
	workflow, err := Parse(data)
	if err != nil {
		return Workflow{}, fmt.Errorf("%s: %w", path, err)
	}
	return workflow, nil
}

// LoadDir decodes every workflow file of a directory, keyed by file name.
func LoadDir(dir string) (map[string]Workflow, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.yml"))
	if err != nil {
		return nil, err
	}
	extra, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return nil, err
	}
	paths = append(paths, extra...)
	if len(paths) == 0 {
		return nil, fmt.Errorf("no workflow file in %s", dir)
	}
	sort.Strings(paths)
	workflows := make(map[string]Workflow, len(paths))
	for _, path := range paths {
		workflow, err := Load(path)
		if err != nil {
			return nil, err
		}
		workflows[filepath.Base(path)] = workflow
	}
	return workflows, nil
}

// SecretLeaks lists every secret reference that a shell line or a job
// environment can print. The runner substitutes a step env or a step with
// before the shell starts. A reference in a run body or in a job env reaches
// the process table and the log instead.
func (w Workflow) SecretLeaks() []string {
	var findings []string
	for _, jobName := range SortedKeys(w.Jobs) {
		job := w.Jobs[jobName]
		for _, key := range SortedKeys(job.Env) {
			if secretReference.MatchString(job.Env[key]) {
				findings = append(findings, fmt.Sprintf("job %q: env %q", jobName, key))
			}
		}
		for index, step := range job.Steps {
			if secretReference.MatchString(step.Run) {
				findings = append(findings, fmt.Sprintf("job %q: step %d %q: run body",
					jobName, index+1, step.Name))
			}
		}
	}
	return findings
}

// SecretNames lists the secret names that the steps of a job reference.
func (w Workflow) SecretNames(jobName string) []string {
	job, ok := w.Jobs[jobName]
	if !ok {
		return nil
	}
	seen := make(map[string]bool)
	for _, step := range job.Steps {
		for _, key := range SortedKeys(step.Env) {
			for _, match := range secretReference.FindAllStringSubmatch(step.Env[key], -1) {
				seen[match[1]] = true
			}
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// RunBodies lists the shell scripts of a job in step order.
func (w Workflow) RunBodies(jobName string) []string {
	job, ok := w.Jobs[jobName]
	if !ok {
		return nil
	}
	var bodies []string
	for _, step := range job.Steps {
		if step.Run != "" {
			bodies = append(bodies, step.Run)
		}
	}
	return bodies
}

// Text joins the shell scripts of a job, so a check can search all of them.
func (w Workflow) Text(jobName string) string {
	return strings.Join(w.RunBodies(jobName), "\n---\n")
}

// NeedNames lists the job names of needs, in the order the file states them.
func (j Job) NeedNames() []string {
	switch value := j.Needs.(type) {
	case string:
		return []string{value}
	case []any:
		names := make([]string, 0, len(value))
		for _, item := range value {
			name, ok := item.(string)
			if !ok {
				return nil
			}
			names = append(names, name)
		}
		return names
	default:
		return nil
	}
}

// HasNeed reports whether the job needs the named job.
func (j Job) HasNeed(name string) bool {
	for _, need := range j.NeedNames() {
		if need == name {
			return true
		}
	}
	return false
}

// RunsOnLabels lists the runner labels of the job.
func (j Job) RunsOnLabels() []string {
	switch value := j.RunsOn.(type) {
	case string:
		return []string{value}
	case []any:
		labels := make([]string, 0, len(value))
		for _, item := range value {
			label, ok := item.(string)
			if !ok {
				return nil
			}
			labels = append(labels, label)
		}
		return labels
	default:
		return nil
	}
}

// EnvironmentName returns the environment name, or an empty string when the
// job declares no environment.
func (j Job) EnvironmentName() string {
	switch value := j.Environment.(type) {
	case string:
		return value
	case map[string]any:
		name, _ := value["name"].(string)
		return name
	default:
		return ""
	}
}

// SortedKeys returns the keys of a map in a stable order.
func SortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
