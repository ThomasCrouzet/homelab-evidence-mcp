package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/initconfig"
)

func TestRun_ListTemplates(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"--list-templates"}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
	if errb.Len() != 0 {
		t.Fatalf("stderr=%s", errb.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	var names []string
	for _, line := range lines {
		name, description, ok := strings.Cut(line, ": ")
		if !ok || strings.TrimSpace(description) == "" {
			t.Fatalf("line %q has no one-line description", line)
		}
		names = append(names, name)
	}
	want := []string{"containers", "metrics", "proxmox"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("names=%v, want %v", names, want)
	}
}

func TestRun_InitWritesTemplateAndNextSteps(t *testing.T) {
	for _, template := range initconfig.Templates() {
		t.Run(template.Name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			var out, errb bytes.Buffer
			code := run([]string{"--init", template.Name, "--output", path}, strings.NewReader(""), &out, &errb)
			if code != 0 {
				t.Fatalf("code=%d err=%s", code, errb.String())
			}
			if errb.Len() != 0 {
				t.Fatalf("stderr=%s", errb.String())
			}
			info, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o600 || !info.Mode().IsRegular() {
				t.Fatalf("mode=%v", info.Mode())
			}
			content, err := os.ReadFile(path)
			if err != nil || string(content) != template.Content {
				t.Fatalf("content differs: %v", err)
			}
			stdout := out.String()
			for _, name := range initconfig.EnvVars(template) {
				if !strings.Contains(stdout, name) {
					t.Errorf("next steps do not name environment variable %s: %s", name, stdout)
				}
			}
			for _, entry := range initconfig.BaseURLs(template) {
				if !strings.Contains(stdout, entry.Source) || !strings.Contains(stdout, entry.URL) {
					t.Errorf("next steps do not name %s %s: %s", entry.Source, entry.URL, stdout)
				}
			}
			if !strings.Contains(stdout, "--validate") {
				t.Errorf("next steps do not give the --validate command: %s", stdout)
			}
			if !strings.Contains(stdout, path) {
				t.Errorf("next steps do not name the written file: %s", stdout)
			}
			if !strings.Contains(stdout, "under services") {
				t.Errorf("next steps do not tell the user to change the service bindings: %s", stdout)
			}
		})
	}
}

func TestRun_InitRefusesExistingFileAndForceReplaces(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("old content\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code := run([]string{"--init", "containers", "--output", path}, strings.NewReader(""), &out, &errb)
	if code != 2 {
		t.Fatalf("code=%d out=%s err=%s", code, out.String(), errb.String())
	}
	message := strings.TrimSpace(errb.String())
	if message == "" || strings.Contains(message, "\n") {
		t.Fatalf("stderr is not one clear line: %q", errb.String())
	}
	if strings.Contains(message, dir) {
		t.Fatalf("error prints an absolute path: %s", message)
	}
	if !strings.Contains(message, "already exists") || !strings.Contains(message, "--force") {
		t.Fatalf("error is not clear: %s", message)
	}
	content, err := os.ReadFile(path)
	if err != nil || string(content) != "old content\n" {
		t.Fatalf("existing file changed: %q %v", content, err)
	}

	out.Reset()
	errb.Reset()
	code = run([]string{"--init", "containers", "--output", path, "--force"}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
	template, ok := initconfig.Lookup("containers")
	if !ok {
		t.Fatal("containers template is absent")
	}
	content, err = os.ReadFile(path)
	if err != nil || string(content) != template.Content {
		t.Fatalf("forced write did not replace the file: %v", err)
	}
}

func TestRun_InitUsageErrors(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	tests := []struct {
		name string
		args []string
	}{
		{"missing output", []string{"--init", "containers"}},
		{"unknown template", []string{"--init", "absent", "--output", path}},
		{"with config", []string{"--init", "containers", "--output", path, "--config", "config.yaml"}},
		{"with validate", []string{"--init", "containers", "--output", path, "--validate"}},
		{"with doctor", []string{"--init", "containers", "--output", path, "--doctor"}},
		{"with redact test", []string{"--init", "containers", "--output", path, "--redact-test"}},
		{"with json", []string{"--init", "containers", "--output", path, "--json"}},
		{"with list", []string{"--init", "containers", "--output", path, "--list-templates"}},
		{"output without init", []string{"--output", path}},
		{"force without init", []string{"--force"}},
		{"list with config", []string{"--list-templates", "--config", "config.yaml"}},
		{"list with validate", []string{"--list-templates", "--validate"}},
		{"list with doctor", []string{"--list-templates", "--doctor"}},
		{"list with redact test", []string{"--list-templates", "--redact-test"}},
		{"list with init", []string{"--list-templates", "--init", "containers", "--output", path}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			code := run(tc.args, strings.NewReader(""), &out, &errb)
			if code != 2 {
				t.Fatalf("args=%v code=%d out=%s err=%s", tc.args, code, out.String(), errb.String())
			}
			message := strings.TrimSpace(errb.String())
			if message == "" || strings.Contains(message, "\n") {
				t.Fatalf("stderr is not one clear line: %q", errb.String())
			}
			if strings.Contains(message, dir) {
				t.Fatalf("error prints an absolute path: %s", message)
			}
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Fatalf("usage error created an output file: %v", err)
			}
			if tc.name == "unknown template" {
				for _, name := range []string{"containers", "metrics", "proxmox"} {
					if !strings.Contains(message, name) {
						t.Fatalf("unknown template error does not list %s: %s", name, message)
					}
				}
			}
		})
	}
}

func TestRun_InitOutputFaults(t *testing.T) {
	t.Run("missing parent", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "missing", "config.yaml")
		var out, errb bytes.Buffer
		code := run([]string{"--init", "containers", "--output", path}, strings.NewReader(""), &out, &errb)
		if code != 1 {
			t.Fatalf("code=%d out=%s err=%s", code, out.String(), errb.String())
		}
		message := strings.TrimSpace(errb.String())
		if message == "" || strings.Contains(message, "\n") {
			t.Fatalf("stderr is not one clear line: %q", errb.String())
		}
		if strings.Contains(message, dir) {
			t.Fatalf("error prints an absolute path: %s", message)
		}
		if !strings.Contains(message, "output directory does not exist") {
			t.Fatalf("error is not clear: %s", message)
		}
		if _, err := os.Stat(filepath.Join(dir, "missing")); !os.IsNotExist(err) {
			t.Fatalf("parent directory was created: %v", err)
		}
	})
	t.Run("symlink", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "target.yaml")
		if err := os.WriteFile(target, []byte("target content\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "link.yaml")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		var out, errb bytes.Buffer
		code := run([]string{"--init", "containers", "--output", link, "--force"}, strings.NewReader(""), &out, &errb)
		if code != 1 {
			t.Fatalf("code=%d out=%s err=%s", code, out.String(), errb.String())
		}
		message := strings.TrimSpace(errb.String())
		if strings.Contains(message, dir) || !strings.Contains(message, "symlink") {
			t.Fatalf("error is not clear: %s", message)
		}
		content, err := os.ReadFile(target)
		if err != nil || string(content) != "target content\n" {
			t.Fatalf("symlink target changed: %q %v", content, err)
		}
	})
}

func TestRun_InitQuotesAPathWithASpace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "my config.yaml")
	var out, errb bytes.Buffer
	if code := run([]string{"--init", "containers", "--output", path}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
	if !strings.Contains(out.String(), `--config "`+path+`" --validate`) {
		t.Errorf("the --validate command does not quote the path: %s", out.String())
	}
}
