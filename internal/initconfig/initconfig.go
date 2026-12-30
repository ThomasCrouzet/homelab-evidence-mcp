// Package initconfig embeds validated stack templates and writes them to a
// local configuration file. It makes no network request.
package initconfig

import (
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// fileMode is the mode at creation. The umask can only remove bits from it, so
// the later Chmod restores the owner bits and never opens a wider file.
const fileMode os.FileMode = 0o600

//go:embed templates/*.yaml
var templateFS embed.FS

// Template is one embedded stack template.
type Template struct {
	// Name is the template name that the command line accepts.
	Name string
	// Description is one line of plain text for --list-templates.
	Description string
	// Content is the YAML configuration template.
	Content string
}

// BaseURL names one source base_url value of a template.
type BaseURL struct {
	Source string
	URL    string
}

var (
	// ErrExists means the output path names an existing file and force is false.
	ErrExists = errors.New("output file already exists; use --force to replace it")
	// ErrSymlink means the output path is a symbolic link.
	ErrSymlink = errors.New("output path must not be a symlink")
	// ErrDirectory means the output path is a directory.
	ErrDirectory = errors.New("output path is a directory")
	// ErrNotRegular means the output path is neither a regular file nor absent.
	ErrNotRegular = errors.New("output path is not a regular file")
	// ErrMissingParent means the parent directory of the output path is absent.
	ErrMissingParent = errors.New("output directory does not exist")
)

var descriptions = map[string]string{
	"containers": "Gatus, Docker through a GET-only proxy, and Loki for container hosts.",
	"metrics":    "Gatus, Prometheus, and Alertmanager for metric and alert sources.",
	"proxmox":    "Gatus, Proxmox VE, and Proxmox Backup Server for cluster and backup state.",
}

var embeddedTemplates = mustTemplates()

// mustTemplates loads the embedded YAML files at startup. A missing file is a
// build defect, so the package does not start with an incomplete list.
func mustTemplates() []Template {
	entries, err := templateFS.ReadDir("templates")
	if err != nil {
		panic("initconfig: read embedded templates: " + err.Error())
	}
	var templates []Template
	for _, entry := range entries {
		name := strings.TrimSuffix(entry.Name(), ".yaml")
		content, err := templateFS.ReadFile("templates/" + entry.Name())
		if err != nil {
			panic("initconfig: read embedded template " + entry.Name() + ": " + err.Error())
		}
		templates = append(templates, Template{
			Name:        name,
			Description: descriptions[name],
			Content:     string(content),
		})
	}
	sort.Slice(templates, func(i, j int) bool { return templates[i].Name < templates[j].Name })
	return templates
}

// Templates gives the embedded stack templates sorted by name.
func Templates() []Template {
	out := make([]Template, len(embeddedTemplates))
	copy(out, embeddedTemplates)
	return out
}

// Lookup finds one template by name.
func Lookup(name string) (Template, bool) {
	for _, template := range embeddedTemplates {
		if template.Name == name {
			return template, true
		}
	}
	return Template{}, false
}

// templateData holds the fields that the next-step output needs.
type templateData struct {
	Sources map[string]struct {
		BaseURL  string `yaml:"base_url"`
		TokenEnv string `yaml:"token_env"`
		Auth     struct {
			TokenEnv    string `yaml:"token_env"`
			PasswordEnv string `yaml:"password_env"`
			SecretEnv   string `yaml:"secret_env"`
		} `yaml:"auth"`
	} `yaml:"sources"`
}

func decodeTemplate(t Template) templateData {
	var data templateData
	_ = yaml.Unmarshal([]byte(t.Content), &data)
	return data
}

// EnvVars lists the environment variables that a template requires, sorted.
func EnvVars(t Template) []string {
	data := decodeTemplate(t)
	seen := map[string]bool{}
	var out []string
	add := func(name string) {
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	for _, source := range data.Sources {
		add(source.TokenEnv)
		add(source.Auth.TokenEnv)
		add(source.Auth.PasswordEnv)
		add(source.Auth.SecretEnv)
	}
	sort.Strings(out)
	return out
}

// BaseURLs lists the source base_url values of a template, sorted by source.
func BaseURLs(t Template) []BaseURL {
	data := decodeTemplate(t)
	out := make([]BaseURL, 0, len(data.Sources))
	for name, source := range data.Sources {
		if source.BaseURL != "" {
			out = append(out, BaseURL{Source: name, URL: source.BaseURL})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Source < out[j].Source })
	return out
}

// Write creates the configuration file with mode 0600. On Windows it sets a
// protected access control list for the current user. Without force it
// refuses an existing file. With force it replaces a regular file by an
// atomic rename. It does not make a parent directory.
func Write(t Template, path string, force bool) error {
	parent := filepath.Dir(path)
	parentInfo, err := os.Stat(parent)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrMissingParent
		}
		return fmt.Errorf("inspect output directory: %s", pathErrorText(err))
	}
	if !parentInfo.IsDir() {
		return errors.New("output parent is not a directory")
	}

	info, lstatErr := os.Lstat(path)
	exists := lstatErr == nil
	if lstatErr != nil && !errors.Is(lstatErr, os.ErrNotExist) {
		return fmt.Errorf("inspect output file: %s", pathErrorText(lstatErr))
	}
	if exists {
		if err := classifyExisting(info); err != nil {
			return err
		}
		if !force {
			return ErrExists
		}
	}
	if force {
		return writeReplace(t, path)
	}
	return writeExclusive(t, path)
}

// WriteFile writes content to path as a configuration file with mode 0600. On
// Windows it sets a protected access control list for the current user. It
// follows the same rules as Write: without force it refuses an existing file,
// with force it replaces a regular file by an atomic rename, and an
// interrupted write leaves no partial file at the output path. It does not
// make a parent directory.
func WriteFile(content, path string, force bool) error {
	return Write(Template{Content: content}, path, force)
}

// classifyExisting refuses a path that Write must not touch.
func classifyExisting(info os.FileInfo) error {
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		return ErrSymlink
	case info.IsDir():
		return ErrDirectory
	case !info.Mode().IsRegular():
		return ErrNotRegular
	default:
		return nil
	}
}

// tempPattern names the temporary file of a write. The file stays in the
// output directory, so a rename or a link stays on one file system.
const tempPattern = ".homelab-evidence-mcp-*.tmp"

// publishExclusive makes one new name for an existing file. The operation
// refuses a name that exists, so it never replaces a file and never follows a
// symbolic link at the new name.
func publishExclusive(temp, path string, link func(old, new string) error) error {
	if err := link(temp, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			if info, lstatErr := os.Lstat(path); lstatErr == nil {
				if classifyErr := classifyExisting(info); classifyErr != nil {
					return classifyErr
				}
			}
			return ErrExists
		}
		return err
	}
	return nil
}

// writeExclusive is writeExclusiveWith with the operating system link call.
func writeExclusive(t Template, path string) error {
	return writeExclusiveWith(t, path, os.Link, os.Remove)
}

// writeExclusiveWith creates a new file and never replaces an existing path.
// It writes a temporary file with mode 0600 in the same directory, syncs it,
// and publishes it with a hard link, which fails if the target exists. An
// interrupted write therefore leaves no partial file at the output path. A
// file system without hard links gets the exclusive create instead. When the
// publish succeeds, a temporary file that the removal cannot delete stays
// behind and the write still reports success.
func writeExclusiveWith(t Template, path string, link func(old, new string) error, remove func(string) error) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, tempPattern)
	if err != nil {
		return fmt.Errorf("create temporary output file: %s", pathErrorText(err))
	}
	temp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = f.Close()
			_ = os.Remove(temp)
		}
	}()
	if err := f.Chmod(fileMode); err != nil {
		return fmt.Errorf("set output file mode: %s", pathErrorText(err))
	}
	if err := restrictFileAccess(temp); err != nil {
		return err
	}
	if _, err := f.WriteString(t.Content); err != nil {
		return fmt.Errorf("write output file: %s", pathErrorText(err))
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("sync output file: %s", pathErrorText(err))
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close output file: %s", pathErrorText(err))
	}
	if err := publishExclusive(temp, path, link); err != nil {
		if errors.Is(err, ErrExists) || errors.Is(err, ErrSymlink) ||
			errors.Is(err, ErrDirectory) || errors.Is(err, ErrNotRegular) {
			return err
		}
		if !hardLinkUnsupported(err) {
			return fmt.Errorf("publish output file: %s", pathErrorText(err))
		}
		if removeErr := remove(temp); removeErr != nil {
			return fmt.Errorf("remove temporary output file: %s", pathErrorText(removeErr))
		}
		cleanup = false
		return writeExclusiveCreate(t, path)
	}
	cleanup = false
	// The output file is complete. A temporary file that stays has mode 0600,
	// so it cannot weaken the output. A failure to remove it does not fail the
	// write, because an error would send the operator to --force for a file
	// that needs no repair.
	_ = remove(temp)
	return nil
}

// writeExclusiveCreate creates the file with an exclusive create. It is the
// fallback for a file system that cannot make a hard link.
func writeExclusiveCreate(t Template, path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			if info, lstatErr := os.Lstat(path); lstatErr == nil {
				if classifyErr := classifyExisting(info); classifyErr != nil {
					return classifyErr
				}
			}
			return ErrExists
		}
		return fmt.Errorf("create output file: %s", pathErrorText(err))
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = f.Close()
			_ = os.Remove(path)
		}
	}()
	if err := f.Chmod(fileMode); err != nil {
		return fmt.Errorf("set output file mode: %s", pathErrorText(err))
	}
	if err := restrictFileAccess(path); err != nil {
		return err
	}
	if _, err := f.WriteString(t.Content); err != nil {
		return fmt.Errorf("write output file: %s", pathErrorText(err))
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("sync output file: %s", pathErrorText(err))
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close output file: %s", pathErrorText(err))
	}
	cleanup = false
	return nil
}

// writeReplace writes a temporary file in the target directory and renames it
// over the target. A failure leaves the old file and removes the temporary file.
func writeReplace(t Template, path string) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, tempPattern)
	if err != nil {
		return fmt.Errorf("create temporary output file: %s", pathErrorText(err))
	}
	temp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = f.Close()
			_ = os.Remove(temp)
		}
	}()
	if err := f.Chmod(fileMode); err != nil {
		return fmt.Errorf("set temporary output file mode: %s", pathErrorText(err))
	}
	if err := restrictFileAccess(temp); err != nil {
		return err
	}
	if _, err := f.WriteString(t.Content); err != nil {
		return fmt.Errorf("write temporary output file: %s", pathErrorText(err))
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("sync temporary output file: %s", pathErrorText(err))
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close temporary output file: %s", pathErrorText(err))
	}
	if err := os.Rename(temp, path); err != nil {
		return fmt.Errorf("replace output file: %s", pathErrorText(err))
	}
	cleanup = false
	return nil
}

// pathErrorText gives the operating system reason without a local path.
func pathErrorText(err error) string {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err.Error()
	}
	var linkErr *os.LinkError
	if errors.As(err, &linkErr) {
		return linkErr.Err.Error()
	}
	return err.Error()
}
