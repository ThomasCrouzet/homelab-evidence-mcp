// Command schema-bundle writes the versioned schema bundle of the public
// schemas into schemas/v<SchemaVersion>/. It regenerates the bundle from the
// current code, so a release tag carries the bundle that matches its
// schemas. It removes the files that the new bundle no longer holds. It
// writes released.sha256 only in a version directory that holds no other
// file, it refuses a non-empty directory without the file, and it never
// rewrites or removes an existing released.sha256, so the recorded digests
// of a schema version stay immutable. It stops with the version-bump message
// before any write when a recorded schema file changed, so it never writes a
// version directory that disagrees with released.sha256.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/schemabundle"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/version"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "schema-bundle:", err)
		os.Exit(1)
	}
}

func run() error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	root, err := findRoot(cwd)
	if err != nil {
		return err
	}
	configSchema, err := os.ReadFile(filepath.Join(root, "config.schema.json"))
	if err != nil {
		return err
	}
	files, err := schemabundle.Files(configSchema)
	if err != nil {
		return err
	}
	dir := filepath.Join(root, "schemas", "v"+version.SchemaVersion)
	// Stop before any write when the generated bundle would disagree with
	// the recorded digests. The version directory stays immutable under an
	// unchanged schema version, so the correction is a bump of
	// version.SchemaVersion or a restore of the file.
	if problems := schemabundle.RecordedDigestProblems(dir, files); len(problems) > 0 {
		return errors.New(strings.Join(problems, "\n"))
	}
	// Record the digests before any write. The call refuses a non-empty
	// directory without released.sha256, so a deletion cannot trigger a
	// regeneration, and it never rewrites an existing file.
	digestsWritten, err := schemabundle.WriteReleasedDigests(dir, files)
	if err != nil {
		return err
	}
	if digestsWritten {
		fmt.Println("wrote", filepath.Join("schemas", "v"+version.SchemaVersion, "released.sha256"))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// Remove the committed files that the new bundle does not hold, then the
	// directories that stay empty. The recorded digests are not part of the
	// generated bundle, so the walk keeps them.
	var dirs []string
	err = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if path != dir {
				dirs = append(dirs, path)
			}
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if filepath.ToSlash(rel) == "released.sha256" {
			return nil
		}
		if _, ok := files[filepath.ToSlash(rel)]; !ok {
			if err := os.Remove(path); err != nil {
				return err
			}
			fmt.Println("removed", filepath.Join("schemas", "v"+version.SchemaVersion, rel))
		}
		return nil
	})
	if err != nil {
		return err
	}
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, dir := range dirs {
		_ = os.Remove(dir)
	}
	var written []string
	for path, content := range files {
		target := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		existing, err := os.ReadFile(target)
		if err == nil && string(existing) == string(content) {
			continue
		}
		if err := os.WriteFile(target, content, 0o644); err != nil {
			return err
		}
		written = append(written, path)
	}
	sort.Strings(written)
	for _, path := range written {
		fmt.Println("wrote", filepath.Join("schemas", "v"+version.SchemaVersion, filepath.FromSlash(path)))
	}
	fmt.Printf("schema bundle v%s: %d files, %d written\n", version.SchemaVersion, len(files), len(written))
	return nil
}

// findRoot walks up from dir to the directory that holds both go.mod and
// config.schema.json. The walk works under -trimpath, where runtime.Caller
// returns a module-relative path that names no directory on disk. Run the
// command from the repository, so the walk starts inside it.
func findRoot(dir string) (string, error) {
	start := dir
	for {
		if fileExists(filepath.Join(dir, "go.mod")) && fileExists(filepath.Join(dir, "config.schema.json")) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no parent directory of %s holds go.mod and config.schema.json; run the command from the repository", start)
		}
		dir = parent
	}
}

// fileExists reports whether path names an existing regular file.
func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
