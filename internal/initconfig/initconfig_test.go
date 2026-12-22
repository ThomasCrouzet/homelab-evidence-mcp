package initconfig_test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/initconfig"
)

func templateNames(t *testing.T) []string {
	t.Helper()
	var names []string
	for _, template := range initconfig.Templates() {
		names = append(names, template.Name)
	}
	return names
}

func TestTemplatesListIsSortedAndComplete(t *testing.T) {
	got := templateNames(t)
	want := []string{"containers", "metrics", "proxmox"}
	if !slices.Equal(got, want) {
		t.Fatalf("templates=%v, want %v", got, want)
	}
	for _, template := range initconfig.Templates() {
		if strings.TrimSpace(template.Description) == "" {
			t.Errorf("template %s has no description", template.Name)
		}
		if strings.ContainsAny(template.Description, "\r\n") {
			t.Errorf("template %s description is not one line", template.Name)
		}
		if template.Content == "" {
			t.Errorf("template %s has no content", template.Name)
		}
		if _, ok := initconfig.Lookup(template.Name); !ok {
			t.Errorf("Lookup(%q) failed", template.Name)
		}
	}
	if _, ok := initconfig.Lookup("absent"); ok {
		t.Error("Lookup accepted an unknown template")
	}
}

// TestPackageDependenciesStayOffline proves on the complete dependency list,
// not only on the direct imports, that the package has no network code.
func TestPackageDependenciesStayOffline(t *testing.T) {
	output, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	dependencies := strings.Fields(string(output))
	if !slices.Contains(dependencies, "gopkg.in/yaml.v3") {
		t.Fatalf("the dependency list is not complete: %v", dependencies)
	}
	for _, name := range dependencies {
		if name == "net" || strings.HasPrefix(name, "net/http") || strings.HasSuffix(name, "/internal/httpx") {
			t.Errorf("the package depends on %s", name)
		}
	}
}

// TestTemplatesValidateAndResolve covers every template in the embedded list.
func TestTemplatesValidateAndResolve(t *testing.T) {
	templates := initconfig.Templates()
	if len(templates) == 0 {
		t.Fatal("the embedded list is empty")
	}
	for _, template := range templates {
		t.Run(template.Name, func(t *testing.T) {
			cfg, err := config.Parse([]byte(template.Content))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if cfg.Version != 1 {
				t.Fatalf("version=%d", cfg.Version)
			}
			if len(cfg.Sources) == 0 {
				t.Fatal("template has no sources")
			}
			if len(cfg.Services) == 0 {
				t.Fatal("template has no example service")
			}
			envVars := initconfig.EnvVars(template)
			if len(envVars) == 0 {
				t.Fatal("template has no environment variable")
			}
			for index, name := range envVars {
				value := strings.Repeat("f", 8) + fmt.Sprintf("%d", index)
				t.Setenv(name, value)
			}
			for name, source := range cfg.Sources {
				if _, _, err := config.SourceAuth(source); err != nil {
					t.Fatalf("source %s auth: %v", name, err)
				}
			}
			for _, entry := range initconfig.BaseURLs(template) {
				if !strings.HasPrefix(entry.URL, "https://") || !strings.Contains(entry.URL, ".example.invalid") {
					t.Errorf("source %s base_url %q is not a placeholder HTTPS url", entry.Source, entry.URL)
				}
			}
		})
	}
}

// TestTemplateScalarValuesPassTheSecretCheck checks every scalar value of every
// template against the static header secret rule of the configuration parser.
func TestTemplateScalarValuesPassTheSecretCheck(t *testing.T) {
	for _, template := range initconfig.Templates() {
		t.Run(template.Name, func(t *testing.T) {
			var document yaml.Node
			if err := yaml.Unmarshal([]byte(template.Content), &document); err != nil {
				t.Fatalf("decode YAML: %v", err)
			}
			var values []string
			var walk func(node *yaml.Node)
			walk = func(node *yaml.Node) {
				switch node.Kind {
				case yaml.MappingNode:
					for index := 1; index < len(node.Content); index += 2 {
						// An environment variable name is not a secret, but a long
						// name has the shape of one.
						if !strings.HasSuffix(node.Content[index-1].Value, "_env") {
							walk(node.Content[index])
						}
					}
				case yaml.DocumentNode, yaml.SequenceNode:
					for _, child := range node.Content {
						walk(child)
					}
				case yaml.ScalarNode:
					if node.Tag == "!!str" && node.Value != "" {
						values = append(values, node.Value)
					}
				}
			}
			walk(&document)
			if len(values) == 0 {
				t.Fatal("the check found no value")
			}
			for _, value := range values {
				raw := "version: 1\nsources:\n  gatus:\n    kind: gatus\n    base_url: https://gatus.example.invalid\n    headers:\n      X-Note: " + fmt.Sprintf("%q", value) + "\n"
				if _, err := config.Parse([]byte(raw)); err != nil {
					t.Errorf("value %q is refused by the parser: %v", value, err)
				}
			}
		})
	}
}

// TestTemplatePlaceholderFailsClearly proves that each placeholder of an
// embedded template fails and names the credential path, not the value. The
// test derives the placeholder list from the templates, so a new template
// cannot add a placeholder that the check misses.
func TestTemplatePlaceholderFailsClearly(t *testing.T) {
	for _, template := range initconfig.Templates() {
		t.Run(template.Name, func(t *testing.T) {
			cfg, err := config.Parse([]byte(template.Content))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			envVars := initconfig.EnvVars(template)
			if len(envVars) == 0 {
				t.Fatal("template has no environment variable")
			}
			for _, name := range envVars {
				t.Setenv(name, name)
			}
			for name, source := range cfg.Sources {
				if source.Auth == nil || source.Auth.Secret.Env == "" {
					continue
				}
				envName := source.Auth.Secret.Env
				for _, placeholder := range []string{
					envName,
					"<" + envName + ">",
					"Bearer " + envName,
					"Bearer <" + envName + ">",
				} {
					t.Setenv(envName, placeholder)
					if _, _, err := config.SourceAuth(source); err == nil {
						t.Fatalf("source %s accepted placeholder %q", name, placeholder)
					} else if !strings.Contains(err.Error(), "template placeholder") || !strings.Contains(err.Error(), "_env") {
						t.Fatalf("source %s error %q is not clear", name, err)
					} else if strings.Contains(err.Error(), placeholder) {
						t.Fatalf("error disclosed the placeholder: %v", err)
					}
				}
				t.Setenv(envName, envName)
			}
		})
	}
}

// TestTemplateExistingRefusalsWithTemplate proves that existing checks already
// refuse an empty variable, a short secret, an unknown key, and an inline
// secret on generated template text.
func TestTemplateExistingRefusalsWithTemplate(t *testing.T) {
	template, ok := initconfig.Lookup("containers")
	if !ok {
		t.Fatal("containers template is absent")
	}
	cfg, err := config.Parse([]byte(template.Content))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	source := cfg.Sources["loki"]
	envName := ""
	if source.Auth != nil {
		envName = source.Auth.Secret.Env
	}
	if envName == "" {
		t.Fatal("containers template has no loki environment variable")
	}

	t.Run("empty variable", func(t *testing.T) {
		t.Setenv(envName, "")
		if _, _, err := config.SourceAuth(source); err == nil || !strings.Contains(err.Error(), "is empty") {
			t.Fatalf("error=%v", err)
		}
	})
	t.Run("short secret", func(t *testing.T) {
		t.Setenv(envName, strings.Repeat("s", 7))
		if _, _, err := config.SourceAuth(source); err == nil || !strings.Contains(err.Error(), "at least 8") {
			t.Fatalf("error=%v", err)
		}
	})
	t.Run("unknown key", func(t *testing.T) {
		raw := strings.Replace(template.Content, "  gatus:\n    kind: gatus\n", "  gatus:\n    kind: gatus\n    unexpected_key: true\n", 1)
		if raw == template.Content {
			t.Fatal("unknown key was not added")
		}
		_, err := config.Parse([]byte(raw))
		if err == nil {
			t.Fatal("unknown key accepted")
		}
		if !strings.Contains(err.Error(), "unknown key") || !strings.Contains(err.Error(), "sources.gatus") ||
			!strings.Contains(err.Error(), "permitted keys") {
			t.Fatalf("error %q does not name the block and the permitted keys", err)
		}
		if strings.Contains(err.Error(), "unexpected_key") {
			t.Fatalf("error repeats an unknown key: %v", err)
		}
	})
	t.Run("inline secret", func(t *testing.T) {
		raw := strings.Replace(template.Content, "      token_env: LOKI_TOKEN\n", "      token: inline-value\n", 1)
		if raw == template.Content {
			t.Fatal("inline secret was not added")
		}
		_, err := config.Parse([]byte(raw))
		if err == nil || !strings.Contains(err.Error(), "literal secrets are not allowed") {
			t.Fatalf("error=%v", err)
		}
	})
}

func TestWriteCreatesOwnerOnlyFile(t *testing.T) {
	template, ok := initconfig.Lookup("containers")
	if !ok {
		t.Fatal("containers template is absent")
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := initconfig.Write(template, path, false); err != nil {
		t.Fatalf("Write: %v", err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode=%v", info.Mode())
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != template.Content {
		t.Fatal("content differs")
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "config.yaml" {
		t.Fatalf("unexpected directory entries: %v", entries)
	}
}

func TestWriteRefusesExistingWithoutForce(t *testing.T) {
	template, ok := initconfig.Lookup("containers")
	if !ok {
		t.Fatal("containers template is absent")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("old content\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := initconfig.Write(template, path, false)
	if !errors.Is(err, initconfig.ErrExists) {
		t.Fatalf("error=%v", err)
	}
	content, err := os.ReadFile(path)
	if err != nil || string(content) != "old content\n" {
		t.Fatalf("existing file changed: %q %v", content, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("unexpected directory entries: %v %v", entries, err)
	}
}

// Two writers can both see an absent file. Only the exclusive creation keeps the
// file of the first writer.
func TestWriteWithoutForceHasOneWinner(t *testing.T) {
	template, ok := initconfig.Lookup("containers")
	if !ok {
		t.Fatal("containers template is absent")
	}
	dir := t.TempDir()
	for round := range 50 {
		path := filepath.Join(dir, fmt.Sprintf("config-%d.yaml", round))
		var written atomic.Int64
		var group sync.WaitGroup
		start := make(chan struct{})
		for range 8 {
			group.Go(func() {
				<-start
				if err := initconfig.Write(template, path, false); err == nil {
					written.Add(1)
				} else if !errors.Is(err, initconfig.ErrExists) {
					t.Errorf("error=%v", err)
				}
			})
		}
		close(start)
		group.Wait()
		if written.Load() != 1 {
			t.Fatalf("%d writers created the same file", written.Load())
		}
	}
}

func TestWriteForceReplacesRegularFile(t *testing.T) {
	template, ok := initconfig.Lookup("containers")
	if !ok {
		t.Fatal("containers template is absent")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("old content\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := initconfig.Write(template, path, true); err != nil {
		t.Fatalf("Write: %v", err)
	}
	content, err := os.ReadFile(path)
	if err != nil || string(content) != template.Content {
		t.Fatalf("content not replaced: %v", err)
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode=%v err=%v", info, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "config.yaml" {
		t.Fatalf("temporary file left behind: %v %v", entries, err)
	}
}

func TestWriteRefusesSymlinkDirectoryAndNonRegular(t *testing.T) {
	template, ok := initconfig.Lookup("containers")
	if !ok {
		t.Fatal("containers template is absent")
	}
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
		for _, force := range []bool{false, true} {
			err := initconfig.Write(template, link, force)
			if !errors.Is(err, initconfig.ErrSymlink) {
				t.Fatalf("force=%v error=%v", force, err)
			}
		}
		content, err := os.ReadFile(target)
		if err != nil || string(content) != "target content\n" {
			t.Fatalf("symlink target changed: %q %v", content, err)
		}
		info, err := os.Lstat(link)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("symlink replaced: %v %v", info, err)
		}
	})
	t.Run("directory", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, force := range []bool{false, true} {
			if err := initconfig.Write(template, path, force); !errors.Is(err, initconfig.ErrDirectory) {
				t.Fatalf("force=%v error=%v", force, err)
			}
		}
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() {
			t.Fatalf("directory changed: %v %v", info, err)
		}
	})
}

func TestWriteMissingParentIsAnError(t *testing.T) {
	template, ok := initconfig.Lookup("containers")
	if !ok {
		t.Fatal("containers template is absent")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "missing", "config.yaml")
	err := initconfig.Write(template, path, false)
	if !errors.Is(err, initconfig.ErrMissingParent) {
		t.Fatalf("error=%v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "missing")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("parent directory was created: %v", statErr)
	}
}

// The adapter reads nodes, storages, tasks, and guests. A role on /vms only
// gives no node state and no storage row.
func TestProxmoxTemplateNamesEachACLPath(t *testing.T) {
	template, ok := initconfig.Lookup("proxmox")
	if !ok {
		t.Fatal("proxmox template is absent")
	}
	document, err := os.ReadFile(filepath.Join("..", "..", "docs", "configuration-templates.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/nodes/{node}", "/vms/{vmid}", "/storage/{storage}"} {
		if !strings.Contains(template.Content, path) {
			t.Errorf("the template does not name the ACL path %s", path)
		}
		if !strings.Contains(string(document), "`"+path+"`") {
			t.Errorf("the document does not name the ACL path %s", path)
		}
	}
}

func TestEachTemplateRefusesAnUnknownKey(t *testing.T) {
	for _, template := range initconfig.Templates() {
		for _, block := range []string{"limits:\n", "    kind: gatus\n"} {
			indent := block[:len(block)-len(strings.TrimLeft(block, " "))]
			if indent == "" {
				indent = "  "
			}
			raw := strings.Replace(template.Content, block, block+indent+"unexpected_key: true\n", 1)
			if raw == template.Content {
				t.Fatalf("%s: no block %q", template.Name, block)
			}
			if _, err := config.Parse([]byte(raw)); err == nil || !strings.Contains(err.Error(), "unknown key") {
				t.Errorf("%s: block %q: error=%v", template.Name, block, err)
			}
		}
	}
}
