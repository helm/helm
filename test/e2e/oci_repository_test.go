//go:build e2e

/*
Copyright The Helm Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package e2e

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/mod/semver"

	"helm.sh/helm/v4/pkg/repo/v1"
)

// indexCharts are the charts a repository index workflow is exercised with.
// Two of them, so that the index has more than one entry.
var indexCharts = []struct {
	file, name, version string
}{
	{"test-0.1.0.tgz", "test", "0.1.0"},
	{"compressedchart-0.1.0.tgz", "compressedchart", "0.1.0"},
}

// TestOCIRepositoryIndexWorkflow exercises the chart repository index in an
// OCI registry end to end: charts are pushed, an index is generated over them
// and pushed as an index artifact, and a repository is added from that
// artifact. The consuming side — search, pull, template, dependencies,
// update — is then exercised exactly as a user would, with the repository
// known only by its index artifact.
//
// The subtests share one index, so the first one publishes the charts and the
// index and the others consume it, in the order the cases are listed in.
func TestOCIRepositoryIndexWorkflow(t *testing.T) {
	h := newHarness(t)
	h.mustLogin(t)

	repo := h.repo()
	// The index artifact lives in a repository of its own, named after the
	// repository the charts are pushed to.
	indexRepo := repo + "/index"
	// In single-repository mode there is no room for a second repository, so
	// the index is another tag in the repository the charts were pushed to.
	indexTag := "e2e"
	if h.singleRepo != "" {
		indexRepo = repo + "/" + h.singleRepo
		indexTag = "index-e2e"
	}
	indexRef := indexRepo + ":" + indexTag

	// single mode repackages the fixtures into prerelease versions, which a
	// caret constraint excludes. An inclusive range matches in both modes.
	versionRange := "^0.1"
	if h.singleRepo != "" {
		versionRange = ">=0.0.0-0"
	}

	// repoFlags isolate the repository configuration and cache. They are
	// shared by all subtests: the repository added in the first subtest is
	// what the later ones resolve dependencies and updates through.
	repoFlags := h.helmRepoFlags(t)
	// published holds the manifest digest of each pushed index artifact,
	// recorded from the output of repo push.
	published := map[string]string{}

	// The charts of the index are pushed once, before the first subtest.
	// The tags are stable, so repeated runs overwrite them with identical
	// content.
	fixtures := make([]fixture, 0, len(indexCharts))
	for _, c := range indexCharts {
		f := h.fixture(t, c.file, c.name, c.version)
		fixtures = append(fixtures, f)
		out := h.mustHelm(t, "push", f.path, "oci://"+repo)
		if !strings.Contains(out, "Pushed: ") {
			t.Errorf("push should report the chart, got:\n%s", out)
		}
	}

	// publishIndex generates an index over the fixtures and pushes it as an
	// index artifact. url is the --url value: the bare oci:// writes
	// relative chart references, an OCI repository writes absolute ones.
	publishIndex := func(t *testing.T, artifact, url string) string {
		t.Helper()

		indexDir := filepath.Join(t.TempDir(), "index")
		if err := os.MkdirAll(indexDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, f := range fixtures {
			if err := copyFile(f.path, filepath.Join(indexDir, filepath.Base(f.path))); err != nil {
				t.Fatal(err)
			}
		}
		h.mustHelm(t, append([]string{"repo", "index", indexDir, "--url", url}, repoFlags...)...)
		normalizeIndexTimestamps(t, filepath.Join(indexDir, "index.yaml"))

		out := h.mustHelm(t, append([]string{
			"repo", "push", filepath.Join(indexDir, "index.yaml"), "oci://" + artifact,
		}, repoFlags...)...)
		m := regexp.MustCompile(`(?m)^Digest: (\S+)`).FindStringSubmatch(out)
		if m == nil {
			t.Fatalf("repo push should print the manifest digest, got:\n%s", out)
		}
		published[artifact] = m[1]
		return m[1]
	}

	tests := []struct {
		name string
		run  func(t *testing.T)
	}{
		{
			name: "relative",
			run: func(t *testing.T) {
				publishIndex(t, indexRef, "oci://")

				add := h.mustHelm(t, append([]string{
					"repo", "add", "e2e", "oci://" + indexRef,
				}, repoFlags...)...)
				if !strings.Contains(add, `"e2e" has been added`) {
					t.Errorf("expected the add to confirm the repository, got:\n%s", add)
				}

				out := h.mustHelm(t, append([]string{"search", "repo", "e2e/", "--devel"}, repoFlags...)...)
				for _, f := range fixtures {
					if !strings.Contains(out, "e2e/"+f.name) {
						t.Errorf("search should list %s, got:\n%s", f.name, out)
					}
				}

				f := fixtures[0]
				pullDir := t.TempDir()
				h.mustHelm(t, append([]string{
					"pull", "e2e/" + f.name, "--version", f.version,
					"--destination", pullDir,
				}, repoFlags...)...)
				assertChartMatches(t, f.path, pullDir, false)

				// The chart renders through the repository entry alone: the
				// chart reference is resolved from the cached index. The
				// version is pinned because single-repository mode repackages
				// the fixtures into prerelease versions.
				h.mustHelm(t, append([]string{
					"template", "demo", "e2e/" + f.name, "--version", f.version,
				}, repoFlags...)...)
			},
		},
		{
			name: "absolute",
			run: func(t *testing.T) {
				if h.singleRepo != "" {
					// The relative references resolve to exactly these
					// absolute URLs, so the shapes are the same and the
					// subtest would not test anything new.
					t.Skipf("absolute URLs are the resolution of the relative ones in single-repository mode")
				}
				artifact := repo + "/abs-index:e2e"
				publishIndex(t, artifact, "oci://"+repo)

				h.mustHelm(t, append([]string{
					"repo", "add", "absdemo", "oci://" + artifact,
				}, repoFlags...)...)

				f := fixtures[0]
				pullDir := t.TempDir()
				h.mustHelm(t, append([]string{
					"pull", "absdemo/" + f.name, "--version", f.version,
					"--destination", pullDir,
				}, repoFlags...)...)
				assertChartMatches(t, f.path, pullDir, false)
			},
		},
		{
			name: "repoFlag",
			run: func(t *testing.T) {
				f := fixtures[0]
				pullDir := t.TempDir()
				out := h.mustHelm(t, append([]string{
					"pull", f.name,
					"--repo", "oci://" + indexRef,
					"--version", versionRange,
					"--destination", pullDir,
				}, repoFlags...)...)
				if !strings.Contains(out, "Pulled: ") {
					t.Errorf("expected the pull to report the chart, got:\n%s", out)
				}
				assertChartMatches(t, f.path, pullDir, false)
			},
		},
		{
			name: "dependency",
			run: func(t *testing.T) {
				// The range resolves to the highest version of the chart in
				// the index. In single-repository mode every fixture shares
				// one chart name and repackaged prerelease versions.
				f := fixtures[1]
				if h.singleRepo != "" {
					for _, other := range fixtures {
						if semver.Compare("v"+other.version, "v"+f.version) > 0 {
							f = other
						}
					}
				}
				dir := t.TempDir()
				chart := filepath.Join(dir, "depchart")
				if err := os.MkdirAll(chart, 0o755); err != nil {
					t.Fatal(err)
				}
				chartYAML := fmt.Sprintf("apiVersion: v2\nname: depchart\nversion: 0.1.0\ndependencies:\n  - name: %s\n    version: %q\n    repository: \"@e2e\"\n", f.name, versionRange)
				if err := os.WriteFile(filepath.Join(chart, "Chart.yaml"), []byte(chartYAML), 0o644); err != nil {
					t.Fatal(err)
				}

				// The dependency is resolved through the configured
				// repository, by alias, and checked against the digest the
				// index entry lists.
				h.mustHelm(t, append([]string{"dependency", "update", chart}, repoFlags...)...)
				got := filepath.Join(chart, "charts", f.name+"-"+f.version+".tgz")
				if _, err := os.Stat(got); err != nil {
					t.Fatalf("expected the dependency archive at %s: %v", got, err)
				}
				assertChartMatches(t, f.path, filepath.Join(chart, "charts"), false)
			},
		},
		{
			name: "update",
			run: func(t *testing.T) {
				// repo update gets no --plain-http from the harness: it must
				// read the flag stored with the repository by repo add.
				out := h.mustHelm(t, append([]string{"repo", "update", "e2e"}, repoFlags...)...)
				if !strings.Contains(out, "Successfully got an update") {
					t.Errorf("expected the update to reach the repository, got:\n%s", out)
				}
			},
		},
		{
			name: "digestPinned",
			run: func(t *testing.T) {
				digest, ok := published[indexRef]
				if !ok {
					t.Fatal("the index digest was not recorded; the relative subtest must run first")
				}
				h.mustHelm(t, append([]string{
					"repo", "add", "pinned", "oci://" + indexRepo + "@" + digest,
				}, repoFlags...)...)

				out := h.mustHelm(t, append([]string{"search", "repo", "pinned/", "--devel"}, repoFlags...)...)
				for _, f := range fixtures {
					if !strings.Contains(out, "pinned/"+f.name) {
						t.Errorf("search should list %s, got:\n%s", f.name, out)
					}
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, tt.run)
	}
}

// normalizeIndexTimestamps rewrites the generated and created timestamps of
// an index to a fixed time. The content a tag holds must not depend on when
// the test ran, so every run pushes the same index and the same manifest
// digest.
func normalizeIndexTimestamps(t *testing.T, path string) {
	t.Helper()

	index, err := repo.LoadIndexFile(path)
	if err != nil {
		t.Fatalf("loading the generated index: %v", err)
	}
	fixed := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	index.Generated = fixed
	for _, versions := range index.Entries {
		for _, cv := range versions {
			cv.Created = fixed
		}
	}
	if err := index.WriteFile(path, 0o644); err != nil {
		t.Fatalf("writing the normalized index: %v", err)
	}
}

// copyFile copies a file byte for byte.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}
