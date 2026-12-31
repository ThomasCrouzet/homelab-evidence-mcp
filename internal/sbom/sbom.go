// Package sbom writes the SPDX document of a release candidate. The document
// names the exact source revision, the release file set, and every Go module
// of the build, read from the build information that the binaries themselves
// carry. It holds no content hash: the signing job changes the macOS bytes
// after the document is generated, so SHA256SUMS, written later over the final
// set, is the hash manifest of the release.
//
// The generator refuses a candidate it cannot name exactly: a dist directory
// that holds any file outside the release set, a release file that names no
// SPDX identifier, a binary whose embedded target disagrees with its file
// name, binaries that disagree on their toolchain or on their module list,
// and a build stamped from a dirty tree or from a revision other than the one
// the document names. It copies only whitelisted fields into the document, so
// no local path, no credential, and no build server identity can enter the
// published metadata.
package sbom

import (
	"debug/buildinfo"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// repositoryURL is the public location of the source that the document names.
const repositoryURL = "https://github.com/ThomasCrouzet/homelab-evidence-mcp"

// expectedBinaries maps each release binary name to its target. The list
// mirrors the TARGETS of the Makefile: a target that the Makefile adds must
// join this list in the same change, or the generator refuses the build.
var expectedBinaries = map[string][2]string{
	"homelab-evidence-mcp_darwin_amd64":      {"darwin", "amd64"},
	"homelab-evidence-mcp_darwin_arm64":      {"darwin", "arm64"},
	"homelab-evidence-mcp_linux_amd64":       {"linux", "amd64"},
	"homelab-evidence-mcp_linux_arm64":       {"linux", "arm64"},
	"homelab-evidence-mcp_windows_amd64.exe": {"windows", "amd64"},
}

// expectedTextFiles lists the non-binary files of the release set.
var expectedTextFiles = []string{"LICENSE.txt", "THIRD_PARTY_LICENSES.txt"}

// filePackageIDs gives the SPDX identifier of each non-binary release file.
var filePackageIDs = map[string]string{
	"LICENSE.txt":              "SPDXRef-Package-file-license",
	"THIRD_PARTY_LICENSES.txt": "SPDXRef-Package-file-third-party-licenses",
}

var (
	versionPattern  = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._-]*$`)
	revisionPattern = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
)

// Options names the candidate that the document describes.
type Options struct {
	Version  string    // the project version of the candidate
	Revision string    // the full git commit hash of the source
	Created  time.Time // the commit time of the revision
	DistDir  string    // the directory that holds the release set
}

// module is one Go module of the build, with its effective path and version.
type module struct {
	path    string
	version string
}

// binaryInfo is the part of one release binary that the document names.
type binaryInfo struct {
	name        string
	goos        string
	goarch      string
	goVersion   string
	modules     []module
	vcsRevision string
	vcsModified bool
	hasVCS      bool
}

// releaseSet is the parsed content of a dist directory.
type releaseSet struct {
	binaries []binaryInfo
	files    []string
}

// document is the SPDX 2.3 JSON document, in the field order that the
// serialization writes.
type document struct {
	SPDXVersion       string         `json:"spdxVersion"`
	DataLicense       string         `json:"dataLicense"`
	SPDXID            string         `json:"SPDXID"`
	Name              string         `json:"name"`
	DocumentNamespace string         `json:"documentNamespace"`
	CreationInfo      creationInfo   `json:"creationInfo"`
	Packages          []pkg          `json:"packages"`
	Relationships     []relationship `json:"relationships"`
}

// creationInfo is the SPDX creation info block.
type creationInfo struct {
	Created  string   `json:"created"`
	Creators []string `json:"creators"`
	Comment  string   `json:"comment,omitempty"`
}

// pkg is one SPDX package.
type pkg struct {
	SPDXID                string        `json:"SPDXID"`
	Name                  string        `json:"name"`
	VersionInfo           string        `json:"versionInfo,omitempty"`
	PackageFileName       string        `json:"packageFileName,omitempty"`
	PrimaryPackagePurpose string        `json:"primaryPackagePurpose,omitempty"`
	DownloadLocation      string        `json:"downloadLocation"`
	FilesAnalyzed         bool          `json:"filesAnalyzed"`
	Comment               string        `json:"comment,omitempty"`
	ExternalRefs          []externalRef `json:"externalRefs,omitempty"`
}

// externalRef is one SPDX external reference.
type externalRef struct {
	ReferenceCategory string `json:"referenceCategory"`
	ReferenceType     string `json:"referenceType"`
	ReferenceLocator  string `json:"referenceLocator"`
}

// relationship is one SPDX relationship.
type relationship struct {
	SPDXElementID      string `json:"spdxElementId"`
	RelationshipType   string `json:"relationshipType"`
	RelatedSPDXElement string `json:"relatedSpdxElement"`
}

// Generate writes the SPDX document of the candidate that opts names.
func Generate(opts Options) ([]byte, error) {
	if err := validateOptions(opts); err != nil {
		return nil, err
	}
	set, err := readRelease(opts.DistDir)
	if err != nil {
		return nil, err
	}
	if err := checkConsistency(set); err != nil {
		return nil, err
	}
	if err := checkRevision(opts, set); err != nil {
		return nil, err
	}
	doc, err := buildDocument(opts, set)
	if err != nil {
		return nil, err
	}
	return marshalDocument(doc)
}

// validateOptions refuses the options that cannot name a candidate.
func validateOptions(opts Options) error {
	if !versionPattern.MatchString(opts.Version) {
		return fmt.Errorf("invalid version %q", opts.Version)
	}
	if !revisionPattern.MatchString(opts.Revision) {
		return fmt.Errorf("invalid revision %q, want a full git commit hash", opts.Revision)
	}
	if opts.Created.IsZero() {
		return fmt.Errorf("the creation time is zero")
	}
	if opts.DistDir == "" {
		return fmt.Errorf("the dist directory is empty")
	}
	return nil
}

// readRelease reads the release set of a dist directory. The directory must
// hold exactly the release set: every expected file, and no other entry.
func readRelease(dir string) (releaseSet, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return releaseSet{}, fmt.Errorf("read the dist directory: %w", err)
	}
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			return releaseSet{}, fmt.Errorf("unexpected directory in the release set: %s", name)
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return releaseSet{}, fmt.Errorf("unexpected symlink in the release set: %s", name)
		}
		info, err := entry.Info()
		if err != nil {
			return releaseSet{}, fmt.Errorf("stat %s: %w", name, err)
		}
		if !info.Mode().IsRegular() {
			return releaseSet{}, fmt.Errorf("unexpected non-regular file in the release set: %s", name)
		}
		names = append(names, name)
	}
	sort.Strings(names)

	var want []string
	for name := range expectedBinaries {
		want = append(want, name)
	}
	want = append(want, expectedTextFiles...)
	sort.Strings(want)
	if strings.Join(names, "\n") != strings.Join(want, "\n") {
		return releaseSet{}, fmt.Errorf("the release set differs from the expected files:\n%s",
			strings.Join(difference(want, names), "\n"))
	}

	binaries := make([]binaryInfo, 0, len(expectedBinaries))
	for _, name := range want {
		if _, ok := expectedBinaries[name]; !ok {
			continue
		}
		info, err := buildinfo.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return releaseSet{}, fmt.Errorf("read the build information of %s: %w", name, err)
		}
		binary, err := parseBinary(name, info)
		if err != nil {
			return releaseSet{}, err
		}
		binaries = append(binaries, binary)
	}
	return releaseSet{binaries: binaries, files: append([]string(nil), expectedTextFiles...)}, nil
}

// difference returns the lines that name what the two sorted lists disagree
// on, prefixed with the side that holds the line.
func difference(want, got []string) []string {
	var lines []string
	for _, name := range want {
		if !contains(got, name) {
			lines = append(lines, "missing: "+name)
		}
	}
	for _, name := range got {
		if !contains(want, name) {
			lines = append(lines, "unexpected: "+name)
		}
	}
	return lines
}

// contains reports that the sorted list holds the name.
func contains(list []string, name string) bool {
	i := sort.SearchStrings(list, name)
	return i < len(list) && list[i] == name
}

// parseBinary reads the target, the toolchain, the module list, and the VCS
// stamp from the build information of one release binary. The embedded target
// must agree with the file name, so a mislabeled artifact cannot enter the
// document.
func parseBinary(name string, info *buildinfo.BuildInfo) (binaryInfo, error) {
	want, ok := expectedBinaries[name]
	if !ok {
		return binaryInfo{}, fmt.Errorf("unexpected binary in the release set: %s", name)
	}
	settings := make(map[string]string, len(info.Settings))
	for _, setting := range info.Settings {
		settings[setting.Key] = setting.Value
	}
	goos, goarch := settings["GOOS"], settings["GOARCH"]
	if goos == "" || goarch == "" {
		return binaryInfo{}, fmt.Errorf("%s: the build information names no target", name)
	}
	if goos != want[0] || goarch != want[1] {
		return binaryInfo{}, fmt.Errorf("%s: the file name names %s/%s, the build information names %s/%s",
			name, want[0], want[1], goos, goarch)
	}
	if info.GoVersion == "" {
		return binaryInfo{}, fmt.Errorf("%s: the build information names no Go version", name)
	}
	modules := make([]module, 0, len(info.Deps))
	for _, dep := range info.Deps {
		path, version := dep.Path, dep.Version
		if dep.Replace != nil {
			path, version = dep.Replace.Path, dep.Replace.Version
		}
		if path == "" || version == "" {
			return binaryInfo{}, fmt.Errorf("%s: a dependency has no path or no version", name)
		}
		modules = append(modules, module{path: path, version: version})
	}
	sort.Slice(modules, func(i, j int) bool { return modules[i].path < modules[j].path })
	revision := settings["vcs.revision"]
	return binaryInfo{
		name:        name,
		goos:        goos,
		goarch:      goarch,
		goVersion:   info.GoVersion,
		modules:     modules,
		vcsRevision: revision,
		vcsModified: settings["vcs.modified"] == "true",
		hasVCS:      revision != "",
	}, nil
}

// checkConsistency refuses a binary set whose members disagree, because one
// document cannot name two different builds.
func checkConsistency(set releaseSet) error {
	if len(set.binaries) == 0 {
		return fmt.Errorf("the release set holds no binary")
	}
	first := set.binaries[0]
	for _, binary := range set.binaries[1:] {
		if binary.goVersion != first.goVersion {
			return fmt.Errorf("%s was built with %s, %s with %s",
				binary.name, binary.goVersion, first.name, first.goVersion)
		}
		if !sameModules(binary.modules, first.modules) {
			return fmt.Errorf("%s and %s carry different module lists", binary.name, first.name)
		}
	}
	return nil
}

// sameModules reports that two sorted module lists are equal.
func sameModules(a, b []module) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// checkRevision refuses a binary set whose VCS stamp names another revision
// than the document, or a dirty tree. A set without any stamp, which a build
// with -buildvcs=false produces, passes: there is no stamp to check.
func checkRevision(opts Options, set releaseSet) error {
	stamped := 0
	for _, binary := range set.binaries {
		if binary.hasVCS {
			stamped++
		}
		if binary.vcsModified {
			return fmt.Errorf("%s was built from a dirty tree, so the named revision does not match its content", binary.name)
		}
	}
	if stamped == 0 {
		return nil
	}
	if stamped != len(set.binaries) {
		return fmt.Errorf("only %d of %d binaries carry a VCS stamp", stamped, len(set.binaries))
	}
	for _, binary := range set.binaries {
		if binary.vcsRevision != opts.Revision {
			return fmt.Errorf("%s was built from revision %s, the document names %s",
				binary.name, binary.vcsRevision, opts.Revision)
		}
	}
	return nil
}

// buildDocument assembles the SPDX document of the candidate.
func buildDocument(opts Options, set releaseSet) (document, error) {
	if len(set.binaries) == 0 {
		return document{}, fmt.Errorf("the release set holds no binary")
	}
	created := opts.Created.UTC().Format(time.RFC3339)
	doc := document{
		SPDXVersion:       "SPDX-2.3",
		DataLicense:       "CC0-1.0",
		SPDXID:            "SPDXRef-DOCUMENT",
		Name:              "homelab-evidence-mcp " + opts.Version,
		DocumentNamespace: repositoryURL + "/spdx/" + opts.Version + "-" + opts.Revision,
		CreationInfo: creationInfo{
			Created:  created,
			Creators: []string{"Tool: homelab-evidence-mcp-sbom-" + opts.Version},
			Comment: "This document names the source revision and the release file set of the candidate build. " +
				"It holds no content hash. The release workflow signs the two macOS binaries after it generates " +
				"this document, so their published bytes differ from the candidate bytes. SHA256SUMS, written " +
				"after signing, holds the SHA-256 of every published file except itself. The created time is the " +
				"commit time of the named revision.",
		},
	}

	sourceID := "SPDXRef-Package-source"
	doc.Packages = append(doc.Packages, pkg{
		SPDXID:                sourceID,
		Name:                  "homelab-evidence-mcp",
		VersionInfo:           opts.Version,
		PrimaryPackagePurpose: "SOURCE",
		DownloadLocation:      "NOASSERTION",
		FilesAnalyzed:         false,
		ExternalRefs: []externalRef{
			{
				ReferenceCategory: "PACKAGE-MANAGER",
				ReferenceType:     "purl",
				ReferenceLocator:  "pkg:github/ThomasCrouzet/homelab-evidence-mcp@" + opts.Version,
			},
			{
				ReferenceCategory: "OTHER",
				ReferenceType:     "vcs",
				ReferenceLocator:  "git+" + repositoryURL + "@" + opts.Revision,
			},
		},
	})
	doc.Relationships = append(doc.Relationships, relationship{
		SPDXElementID:      "SPDXRef-DOCUMENT",
		RelationshipType:   "DESCRIBES",
		RelatedSPDXElement: sourceID,
	})

	// The release file set: one package per binary and per license file, each
	// generated from the named source revision by the release build.
	for _, binary := range set.binaries {
		id := "SPDXRef-Package-binary-" + binary.goos + "-" + binary.goarch
		doc.Packages = append(doc.Packages, pkg{
			SPDXID:                id,
			Name:                  binary.name,
			VersionInfo:           opts.Version,
			PackageFileName:       binary.name,
			PrimaryPackagePurpose: "APPLICATION",
			DownloadLocation:      "NOASSERTION",
			FilesAnalyzed:         false,
			Comment:               fmt.Sprintf("Target %s/%s, built with %s.", binary.goos, binary.goarch, binary.goVersion),
		})
		doc.Relationships = append(doc.Relationships, relationship{
			SPDXElementID:      id,
			RelationshipType:   "GENERATED_FROM",
			RelatedSPDXElement: sourceID,
		})
	}
	files := append([]string(nil), set.files...)
	sort.Strings(files)
	for _, name := range files {
		id, ok := filePackageIDs[name]
		if !ok || id == "" {
			return document{}, fmt.Errorf("the release file %s names no SPDX identifier", name)
		}
		doc.Packages = append(doc.Packages, pkg{
			SPDXID:                id,
			Name:                  name,
			PackageFileName:       name,
			PrimaryPackagePurpose: "FILE",
			DownloadLocation:      "NOASSERTION",
			FilesAnalyzed:         false,
		})
		doc.Relationships = append(doc.Relationships, relationship{
			SPDXElementID:      id,
			RelationshipType:   "GENERATED_FROM",
			RelatedSPDXElement: sourceID,
		})
	}

	// The module set of the build. checkConsistency proved that every binary
	// carries the same list, so the first binary names them all.
	for index, mod := range set.binaries[0].modules {
		id := fmt.Sprintf("SPDXRef-Package-module-%03d", index+1)
		doc.Packages = append(doc.Packages, pkg{
			SPDXID:                id,
			Name:                  mod.path,
			VersionInfo:           mod.version,
			PrimaryPackagePurpose: "LIBRARY",
			DownloadLocation:      "NOASSERTION",
			FilesAnalyzed:         false,
			ExternalRefs: []externalRef{
				{
					ReferenceCategory: "PACKAGE-MANAGER",
					ReferenceType:     "purl",
					ReferenceLocator:  "pkg:golang/" + mod.path + "@" + mod.version,
				},
			},
		})
		doc.Relationships = append(doc.Relationships, relationship{
			SPDXElementID:      sourceID,
			RelationshipType:   "DEPENDS_ON",
			RelatedSPDXElement: id,
		})
	}
	return doc, nil
}

// marshalDocument serializes the document. The struct field order and the
// sorted slices make the output deterministic, so two runs on the same
// candidate produce the same bytes.
func marshalDocument(doc document) ([]byte, error) {
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("serialize the document: %w", err)
	}
	return append(data, '\n'), nil
}
