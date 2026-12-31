package sbom

import (
	"debug/buildinfo"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"testing"
	"time"
)

const (
	testVersion  = "1.2.3"
	testRevision = "0123456789abcdef0123456789abcdef01234567"
)

// testOptions returns the options of a candidate build of version 1.2.3 at a
// fixed revision and commit time.
func testOptions(t *testing.T, dir string) Options {
	t.Helper()
	created, err := time.Parse(time.RFC3339, "2026-12-31T10:34:13+02:00")
	if err != nil {
		t.Fatal(err)
	}
	return Options{
		Version:  testVersion,
		Revision: testRevision,
		Created:  created,
		DistDir:  dir,
	}
}

// testModules returns the module list that every synthetic binary carries.
func testModules() []module {
	return []module{
		{path: "example.com/alpha", version: "v1.0.0"},
		{path: "example.com/beta", version: "v2.1.0"},
	}
}

// syntheticSet returns a release set whose five binaries agree on their
// toolchain, their module list, and their VCS stamp.
func syntheticSet() releaseSet {
	binaries := make([]binaryInfo, 0, len(expectedBinaries))
	for name, want := range expectedBinaries {
		binaries = append(binaries, binaryInfo{
			name:        name,
			goos:        want[0],
			goarch:      want[1],
			goVersion:   "go1.26.12",
			modules:     testModules(),
			vcsRevision: testRevision,
			hasVCS:      true,
		})
	}
	sort.Slice(binaries, func(i, j int) bool { return binaries[i].name < binaries[j].name })
	return releaseSet{binaries: binaries, files: append([]string(nil), expectedTextFiles...)}
}

// findPackage returns the package with the given SPDX identifier.
func findPackage(t *testing.T, doc document, id string) pkg {
	t.Helper()
	for _, p := range doc.Packages {
		if p.SPDXID == id {
			return p
		}
	}
	t.Fatalf("no package with SPDXID %q", id)
	return pkg{}
}

// hasRelationship reports that the document holds the given relationship.
func hasRelationship(doc document, from, relType, to string) bool {
	for _, r := range doc.Relationships {
		if r.SPDXElementID == from && r.RelationshipType == relType && r.RelatedSPDXElement == to {
			return true
		}
	}
	return false
}

// TestBuildDocumentNamesRevisionAndReleaseSet proves that the document names
// the exact source revision and the exact release file set, and that it names
// every module of the build.
func TestBuildDocumentNamesRevisionAndReleaseSet(t *testing.T) {
	doc, err := buildDocument(testOptions(t, ""), syntheticSet())
	if err != nil {
		t.Fatalf("build the document: %v", err)
	}
	if doc.SPDXVersion != "SPDX-2.3" {
		t.Errorf("spdxVersion = %q, want SPDX-2.3", doc.SPDXVersion)
	}
	if doc.DataLicense != "CC0-1.0" {
		t.Errorf("dataLicense = %q, want CC0-1.0", doc.DataLicense)
	}
	if !strings.Contains(doc.DocumentNamespace, testVersion) ||
		!strings.Contains(doc.DocumentNamespace, testRevision) {
		t.Errorf("documentNamespace %q names neither the version nor the revision", doc.DocumentNamespace)
	}
	if doc.CreationInfo.Created != "2026-12-31T08:34:13Z" {
		t.Errorf("created = %q, want the commit time in UTC", doc.CreationInfo.Created)
	}
	if len(doc.CreationInfo.Creators) == 0 ||
		!strings.HasPrefix(doc.CreationInfo.Creators[0], "Tool: ") {
		t.Errorf("creators = %v, want a tool creator", doc.CreationInfo.Creators)
	}
	if !strings.Contains(doc.CreationInfo.Comment, "SHA256SUMS") {
		t.Errorf("the creation comment does not point at SHA256SUMS for the content hashes")
	}

	source := findPackage(t, doc, "SPDXRef-Package-source")
	if source.Name != "homelab-evidence-mcp" || source.VersionInfo != testVersion {
		t.Errorf("source package = %q %q", source.Name, source.VersionInfo)
	}
	if source.PrimaryPackagePurpose != "SOURCE" {
		t.Errorf("source purpose = %q, want SOURCE", source.PrimaryPackagePurpose)
	}
	var wantRefs []string
	for _, ref := range source.ExternalRefs {
		wantRefs = append(wantRefs, ref.ReferenceType+"="+ref.ReferenceLocator)
	}
	joined := strings.Join(wantRefs, "\n")
	if !strings.Contains(joined, "purl=pkg:github/ThomasCrouzet/homelab-evidence-mcp@"+testVersion) {
		t.Errorf("the source package has no purl external reference: %v", wantRefs)
	}
	if !strings.Contains(joined, "vcs=git+https://github.com/ThomasCrouzet/homelab-evidence-mcp@"+testRevision) {
		t.Errorf("the source package does not name the exact revision: %v", wantRefs)
	}

	// The binary set: one package per release binary, named by its file name.
	for name, want := range expectedBinaries {
		id := "SPDXRef-Package-binary-" + want[0] + "-" + want[1]
		p := findPackage(t, doc, id)
		if p.Name != name || p.PackageFileName != name {
			t.Errorf("binary package %q names %q, want %q", id, p.Name, name)
		}
		if p.PrimaryPackagePurpose != "APPLICATION" {
			t.Errorf("binary package %q purpose = %q, want APPLICATION", id, p.PrimaryPackagePurpose)
		}
		if !strings.Contains(p.Comment, want[0]+"/"+want[1]) {
			t.Errorf("binary package %q does not name its target in its comment", id)
		}
		if !hasRelationship(doc, id, "GENERATED_FROM", "SPDXRef-Package-source") {
			t.Errorf("binary package %q has no GENERATED_FROM relationship to the source", id)
		}
	}

	// The license files of the release set.
	for name, id := range map[string]string{
		"LICENSE.txt":              "SPDXRef-Package-file-license",
		"THIRD_PARTY_LICENSES.txt": "SPDXRef-Package-file-third-party-licenses",
	} {
		p := findPackage(t, doc, id)
		if p.Name != name || p.PackageFileName != name {
			t.Errorf("file package %q names %q, want %q", id, p.Name, name)
		}
		if p.PrimaryPackagePurpose != "FILE" {
			t.Errorf("file package %q purpose = %q, want FILE", id, p.PrimaryPackagePurpose)
		}
		if !hasRelationship(doc, id, "GENERATED_FROM", "SPDXRef-Package-source") {
			t.Errorf("file package %q has no GENERATED_FROM relationship to the source", id)
		}
	}

	// The module set, sorted by path, each with its golang purl.
	var moduleIDs []string
	for _, p := range doc.Packages {
		if strings.HasPrefix(p.SPDXID, "SPDXRef-Package-module-") {
			moduleIDs = append(moduleIDs, p.SPDXID)
			if p.PrimaryPackagePurpose != "LIBRARY" {
				t.Errorf("module package %q purpose = %q, want LIBRARY", p.SPDXID, p.PrimaryPackagePurpose)
			}
			want := "pkg:golang/" + p.Name + "@" + p.VersionInfo
			if len(p.ExternalRefs) != 1 || p.ExternalRefs[0].ReferenceLocator != want {
				t.Errorf("module package %q external refs = %v, want %q", p.SPDXID, p.ExternalRefs, want)
			}
			if !hasRelationship(doc, "SPDXRef-Package-source", "DEPENDS_ON", p.SPDXID) {
				t.Errorf("module package %q has no DEPENDS_ON relationship from the source", p.SPDXID)
			}
		}
	}
	if len(moduleIDs) != len(testModules()) {
		t.Errorf("the document names %d modules, want %d", len(moduleIDs), len(testModules()))
	}
	if !sort.StringsAreSorted(moduleIDs) {
		t.Errorf("the module packages are not sorted: %v", moduleIDs)
	}

	if !hasRelationship(doc, "SPDXRef-DOCUMENT", "DESCRIBES", "SPDXRef-Package-source") {
		t.Error("the document does not DESCRIBE the source package")
	}

	// Every SPDX identifier is unique, and every relationship endpoint exists.
	seen := map[string]bool{"SPDXRef-DOCUMENT": true}
	for _, p := range doc.Packages {
		if seen[p.SPDXID] {
			t.Errorf("duplicate SPDXID %q", p.SPDXID)
		}
		seen[p.SPDXID] = true
	}
	for _, r := range doc.Relationships {
		if !seen[r.SPDXElementID] {
			t.Errorf("relationship from unknown element %q", r.SPDXElementID)
		}
		if !seen[r.RelatedSPDXElement] {
			t.Errorf("relationship to unknown element %q", r.RelatedSPDXElement)
		}
	}
}

// TestBuildDocumentRefusesAnUnknownReleaseFile proves that the document
// refuses a release file that names no SPDX identifier. expectedTextFiles and
// filePackageIDs cover one set, and a drift between them must stop the
// generator instead of writing a package with an empty identifier, which is
// not valid SPDX.
func TestBuildDocumentRefusesAnUnknownReleaseFile(t *testing.T) {
	set := syntheticSet()
	set.files = append(set.files, "EXTRA.txt")
	if _, err := buildDocument(testOptions(t, ""), set); err == nil {
		t.Error("buildDocument accepted a release file without an SPDX identifier")
	}
}

// TestExpectedTextFilesMatchFilePackageIDs proves that expectedTextFiles and
// filePackageIDs cover the same set of release files, so a file that joins
// one list joins the other in the same change.
func TestExpectedTextFilesMatchFilePackageIDs(t *testing.T) {
	listed := make(map[string]bool, len(expectedTextFiles))
	for _, name := range expectedTextFiles {
		if listed[name] {
			t.Errorf("expectedTextFiles lists %s twice", name)
		}
		listed[name] = true
	}
	ids := map[string]bool{}
	for name, id := range filePackageIDs {
		if !listed[name] {
			t.Errorf("filePackageIDs holds %s, which expectedTextFiles does not list", name)
		}
		if id == "" {
			t.Errorf("filePackageIDs gives %s an empty identifier", name)
		}
		if ids[id] {
			t.Errorf("filePackageIDs gives the identifier %s to two files", id)
		}
		ids[id] = true
	}
	for _, name := range expectedTextFiles {
		if _, ok := filePackageIDs[name]; !ok {
			t.Errorf("expectedTextFiles holds %s, which filePackageIDs does not name", name)
		}
	}
}

// TestMarshalDocumentIsDeterministic proves that the same inputs give the same
// bytes, so two runs of the generator produce one identical document.
func TestMarshalDocumentIsDeterministic(t *testing.T) {
	doc, err := buildDocument(testOptions(t, ""), syntheticSet())
	if err != nil {
		t.Fatalf("build the document: %v", err)
	}
	first, err := marshalDocument(doc)
	if err != nil {
		t.Fatalf("marshal the document: %v", err)
	}
	if !json.Valid(first) {
		t.Fatal("the document is not valid JSON")
	}
	if !strings.HasSuffix(string(first), "\n") {
		t.Error("the document does not end with a newline")
	}
	for i := 0; i < 10; i++ {
		again, err := buildDocument(testOptions(t, ""), syntheticSet())
		if err != nil {
			t.Fatalf("build the document again: %v", err)
		}
		data, err := marshalDocument(again)
		if err != nil {
			t.Fatalf("marshal the document again: %v", err)
		}
		if string(data) != string(first) {
			t.Fatalf("run %d produced different bytes", i+2)
		}
	}
}

// TestGenerateRefusesBadOptions proves that the generator refuses a version, a
// revision, a creation time, or a directory that cannot name a candidate.
func TestGenerateRefusesBadOptions(t *testing.T) {
	good := testOptions(t, t.TempDir())
	tests := []struct {
		name   string
		mutate func(*Options)
	}{
		{"empty version", func(o *Options) { o.Version = "" }},
		{"version with a space", func(o *Options) { o.Version = "1.2 3" }},
		{"empty revision", func(o *Options) { o.Revision = "" }},
		{"short revision", func(o *Options) { o.Revision = "0123456" }},
		{"non-hex revision", func(o *Options) { o.Revision = strings.Repeat("z", 40) }},
		{"zero created", func(o *Options) { o.Created = time.Time{} }},
		{"empty dist", func(o *Options) { o.DistDir = "" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := good
			tt.mutate(&opts)
			if _, err := Generate(opts); err == nil {
				t.Error("Generate accepted the bad options")
			}
		})
	}
}

// TestCheckConsistencyRefusesDisagreeingBinaries proves that the generator
// refuses a binary set whose members disagree on their toolchain or on their
// module list, because one document cannot name two different builds.
func TestCheckConsistencyRefusesDisagreeingBinaries(t *testing.T) {
	base := syntheticSet()
	if err := checkConsistency(base); err != nil {
		t.Fatalf("the synthetic set is consistent: %v", err)
	}

	otherModules := base
	otherModules.binaries = append([]binaryInfo(nil), base.binaries...)
	otherModules.binaries[0].modules = []module{{path: "example.com/alpha", version: "v9.9.9"}}
	if err := checkConsistency(otherModules); err == nil {
		t.Error("binaries with different module lists passed the consistency check")
	}

	otherToolchain := base
	otherToolchain.binaries = append([]binaryInfo(nil), base.binaries...)
	otherToolchain.binaries[0].goVersion = "go1.99.0"
	if err := checkConsistency(otherToolchain); err == nil {
		t.Error("binaries with different toolchains passed the consistency check")
	}
}

// TestCheckRevisionRefusesAWrongStamp proves that the generator refuses a
// binary set stamped from a different revision or from a dirty tree, and that
// it accepts a set without any VCS stamp, which a build with -buildvcs=false
// produces.
func TestCheckRevisionRefusesAWrongStamp(t *testing.T) {
	opts := testOptions(t, "")
	base := syntheticSet()
	if err := checkRevision(opts, base); err != nil {
		t.Fatalf("a matching stamp is refused: %v", err)
	}

	unstamped := base
	unstamped.binaries = append([]binaryInfo(nil), base.binaries...)
	for i := range unstamped.binaries {
		unstamped.binaries[i].hasVCS = false
		unstamped.binaries[i].vcsRevision = ""
	}
	if err := checkRevision(opts, unstamped); err != nil {
		t.Errorf("a set without a VCS stamp is refused: %v", err)
	}

	wrong := base
	wrong.binaries = append([]binaryInfo(nil), base.binaries...)
	wrong.binaries[0].vcsRevision = strings.Repeat("f", 40)
	if err := checkRevision(opts, wrong); err == nil {
		t.Error("a stamp that names another revision passed the check")
	}

	dirty := base
	dirty.binaries = append([]binaryInfo(nil), base.binaries...)
	dirty.binaries[0].vcsModified = true
	if err := checkRevision(opts, dirty); err == nil {
		t.Error("a stamp from a dirty tree passed the check")
	}

	mixed := base
	mixed.binaries = append([]binaryInfo(nil), base.binaries...)
	mixed.binaries[0].hasVCS = false
	mixed.binaries[0].vcsRevision = ""
	if err := checkRevision(opts, mixed); err == nil {
		t.Error("a set where only some binaries carry a stamp passed the check")
	}
}

// TestParseBinaryReadsTheBuildInfo proves that the parser reads the target,
// the toolchain, and the module list from the embedded build information, and
// that it refuses a binary whose target disagrees with its file name.
func TestParseBinaryReadsTheBuildInfo(t *testing.T) {
	info := &buildinfo.BuildInfo{
		GoVersion: "go1.26.12",
		Deps: []*debug.Module{
			{Path: "example.com/alpha", Version: "v1.0.0"},
			{
				Path:    "example.com/original",
				Version: "v1.0.0",
				Replace: &debug.Module{Path: "example.com/fork", Version: "v1.1.0"},
			},
		},
		Settings: []debug.BuildSetting{
			{Key: "GOOS", Value: "linux"},
			{Key: "GOARCH", Value: "amd64"},
			{Key: "vcs.revision", Value: testRevision},
			{Key: "vcs.modified", Value: "false"},
		},
	}
	got, err := parseBinary("homelab-evidence-mcp_linux_amd64", info)
	if err != nil {
		t.Fatalf("parse the build info: %v", err)
	}
	if got.goos != "linux" || got.goarch != "amd64" {
		t.Errorf("target = %s/%s, want linux/amd64", got.goos, got.goarch)
	}
	if got.goVersion != "go1.26.12" {
		t.Errorf("goVersion = %q", got.goVersion)
	}
	wantModules := []module{
		{path: "example.com/alpha", version: "v1.0.0"},
		{path: "example.com/fork", version: "v1.1.0"},
	}
	if len(got.modules) != len(wantModules) {
		t.Fatalf("modules = %v, want %v", got.modules, wantModules)
	}
	for i, want := range wantModules {
		if got.modules[i] != want {
			t.Errorf("module %d = %v, want %v", i, got.modules[i], want)
		}
	}
	if !got.hasVCS || got.vcsRevision != testRevision || got.vcsModified {
		t.Errorf("vcs stamp = %+v", got)
	}

	// The file name and the embedded target must agree.
	if _, err := parseBinary("homelab-evidence-mcp_darwin_arm64", info); err == nil {
		t.Error("a binary whose target disagrees with its file name was accepted")
	}

	// A binary without a target in its build information is refused.
	noTarget := &buildinfo.BuildInfo{GoVersion: "go1.26.12"}
	if _, err := parseBinary("homelab-evidence-mcp_linux_amd64", noTarget); err == nil {
		t.Error("a binary without a target in its build information was accepted")
	}
}

// TestReadReleaseRefusesAnUnexpectedSet proves that the generator reads only a
// directory that holds exactly the release set: no missing file, no stray
// file, no directory, and no symlink.
func TestReadReleaseRefusesAnUnexpectedSet(t *testing.T) {
	write := func(t *testing.T, dir, name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	fullSet := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		for name := range expectedBinaries {
			write(t, dir, name)
		}
		for _, name := range expectedTextFiles {
			write(t, dir, name)
		}
		return dir
	}

	t.Run("stray file", func(t *testing.T) {
		dir := fullSet(t)
		write(t, dir, "notes.txt")
		if _, err := readRelease(dir); err == nil || !strings.Contains(err.Error(), "notes.txt") {
			t.Errorf("a stray file was accepted: %v", err)
		}
	})
	t.Run("missing file", func(t *testing.T) {
		dir := fullSet(t)
		if err := os.Remove(filepath.Join(dir, "LICENSE.txt")); err != nil {
			t.Fatal(err)
		}
		if _, err := readRelease(dir); err == nil || !strings.Contains(err.Error(), "LICENSE.txt") {
			t.Errorf("a missing file was accepted: %v", err)
		}
	})
	t.Run("directory", func(t *testing.T) {
		dir := fullSet(t)
		if err := os.Mkdir(filepath.Join(dir, "extra"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := readRelease(dir); err == nil {
			t.Error("a directory inside the release set was accepted")
		}
	})
	t.Run("symlink", func(t *testing.T) {
		dir := fullSet(t)
		if err := os.Symlink(filepath.Join(dir, "LICENSE.txt"), filepath.Join(dir, "link")); err != nil {
			t.Skipf("cannot create a symlink: %v", err)
		}
		if _, err := readRelease(dir); err == nil {
			t.Error("a symlink inside the release set was accepted")
		}
	})
	t.Run("missing directory", func(t *testing.T) {
		if _, err := readRelease(filepath.Join(t.TempDir(), "absent")); err == nil {
			t.Error("a missing directory was accepted")
		}
	})
}

// readMakefile reads the Makefile of the repository.
func readMakefile(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// makefileTargets parses the TARGETS line of the Makefile into os/arch pairs.
func makefileTargets(t *testing.T) [][2]string {
	t.Helper()
	for _, line := range strings.Split(readMakefile(t), "\n") {
		value, ok := strings.CutPrefix(line, "TARGETS")
		if !ok {
			continue
		}
		fields := strings.Fields(value)
		if len(fields) < 2 || fields[0] != "?=" {
			t.Fatalf("the TARGETS line has an unexpected form: %q", line)
		}
		var pairs [][2]string
		for _, field := range fields[1:] {
			goos, goarch, found := strings.Cut(field, "/")
			if !found || goos == "" || goarch == "" {
				t.Fatalf("the Makefile target %q is not an os/arch pair", field)
			}
			pairs = append(pairs, [2]string{goos, goarch})
		}
		if len(pairs) == 0 {
			t.Fatal("the TARGETS line names no target")
		}
		return pairs
	}
	t.Fatal("the Makefile has no TARGETS line")
	return nil
}

// binaryName gives the release file name of one Makefile target, as the
// build-matrix recipe writes it.
func binaryName(target [2]string) string {
	name := "homelab-evidence-mcp_" + target[0] + "_" + target[1]
	if target[0] == "windows" {
		name += ".exe"
	}
	return name
}

// TestExpectedBinariesMatchMakefileTargets proves that expectedBinaries
// mirrors the TARGETS list of the Makefile, so a target that the build adds
// reaches the generator in the same change instead of failing only at
// release time.
func TestExpectedBinariesMatchMakefileTargets(t *testing.T) {
	want := map[string][2]string{}
	for _, target := range makefileTargets(t) {
		want[binaryName(target)] = target
	}
	if len(want) != len(expectedBinaries) {
		t.Errorf("the Makefile names %d targets, expectedBinaries holds %d", len(want), len(expectedBinaries))
	}
	for name, target := range want {
		got, ok := expectedBinaries[name]
		if !ok {
			t.Errorf("expectedBinaries does not hold the Makefile target %s", name)
			continue
		}
		if got != target {
			t.Errorf("expectedBinaries[%s] = %v, the Makefile names %v", name, got, target)
		}
	}
	for name := range expectedBinaries {
		if _, ok := want[name]; !ok {
			t.Errorf("expectedBinaries holds %s, which the Makefile does not build", name)
		}
	}
}

// TestCleanTargetRemovesTheReleaseSet proves that the clean target of the
// Makefile removes every file that the release flow can leave in dist,
// including the SBOM, so a leftover file cannot make the reproducible build
// check stop on a file set difference.
func TestCleanTargetRemovesTheReleaseSet(t *testing.T) {
	removed := map[string]bool{}
	inClean := false
	for _, line := range strings.Split(readMakefile(t), "\n") {
		if strings.HasPrefix(line, "clean:") {
			inClean = true
			continue
		}
		if !inClean {
			continue
		}
		if !strings.HasPrefix(line, "\t") {
			break
		}
		for _, field := range strings.Fields(line) {
			if name, ok := strings.CutPrefix(field, "dist/"); ok {
				removed[name] = true
			}
		}
	}
	want := []string{"SHA256SUMS", "LICENSE.txt", "THIRD_PARTY_LICENSES.txt", "sbom.spdx.json"}
	for name := range expectedBinaries {
		want = append(want, name)
	}
	for _, name := range want {
		if !removed[name] {
			t.Errorf("the clean target does not remove dist/%s", name)
		}
	}
}

// buildFixtureDist builds the real command for the five release targets into
// a fresh directory, with the VCS stamp disabled so the fixture is the same in
// every checkout, and adds the two license files of the release set.
func buildFixtureDist(t *testing.T) string {
	t.Helper()
	root := "../.."
	dir := t.TempDir()
	dist := filepath.Join(dir, "dist")
	if err := os.Mkdir(dist, 0o755); err != nil {
		t.Fatal(err)
	}
	for name := range expectedBinaries {
		out := filepath.Join(dist, name)
		cmd := exec.Command("go", "build", "-buildvcs=false", "-trimpath", "-o", out, "./cmd/homelab-evidence-mcp")
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if target, ok := expectedBinaries[name]; ok {
			cmd.Env = append(cmd.Env, "GOOS="+target[0], "GOARCH="+target[1])
		}
		if data, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", name, err, data)
		}
	}
	for _, name := range expectedTextFiles {
		if err := os.WriteFile(filepath.Join(dist, name), []byte("fixture "+name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dist
}

// TestGenerateWithRealBinaries proves the whole path on the real release
// binaries: the document names the module list that the binaries carry, it
// names every release file, and it holds no private path, no credential, and
// no build-server identity.
func TestGenerateWithRealBinaries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture build needs a Unix shell environment")
	}
	dist := buildFixtureDist(t)
	opts := testOptions(t, dist)
	// The fixture carries no VCS stamp, so any well-formed revision names it.
	opts.Revision = strings.Repeat("a", 40)

	data, err := Generate(opts)
	if err != nil {
		t.Fatalf("generate the document: %v", err)
	}
	text := string(data)

	// The document parses and names every release file.
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("the document does not parse: %v", err)
	}
	for name := range expectedBinaries {
		if !strings.Contains(text, name) {
			t.Errorf("the document does not name %s", name)
		}
	}
	for _, name := range expectedTextFiles {
		if !strings.Contains(text, name) {
			t.Errorf("the document does not name %s", name)
		}
	}

	// The module packages equal the module list of the built binary.
	info, err := buildinfo.ReadFile(filepath.Join(dist, "homelab-evidence-mcp_linux_amd64"))
	if err != nil {
		t.Fatalf("read the fixture build info: %v", err)
	}
	var wantModules []string
	for _, dep := range info.Deps {
		path, version := dep.Path, dep.Version
		if dep.Replace != nil {
			path, version = dep.Replace.Path, dep.Replace.Version
		}
		wantModules = append(wantModules, "pkg:golang/"+path+"@"+version)
	}
	if len(wantModules) == 0 {
		t.Fatal("the fixture binary carries no module, the test proves nothing")
	}
	for _, want := range wantModules {
		if !strings.Contains(text, want) {
			t.Errorf("the document does not name the module %s", want)
		}
	}

	// No private path, no user identity, and no build stamp enters the text.
	for _, secret := range []string{
		dist,
		filepath.Dir(dist),
		os.Getenv("HOME"),
		os.Getenv("USER"),
		os.Getenv("TMPDIR"),
		"vcs.",
		"/Users/",
	} {
		if secret != "" && strings.Contains(text, secret) {
			t.Errorf("the document leaks %q", secret)
		}
	}

	// Two runs produce the same bytes.
	again, err := Generate(opts)
	if err != nil {
		t.Fatalf("generate the document again: %v", err)
	}
	if string(again) != text {
		t.Error("two runs produced different bytes")
	}
}
