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

package repo

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"sigs.k8s.io/yaml"

	v3chart "helm.sh/helm/v4/internal/chart/v3"
	"helm.sh/helm/v4/internal/fileutil"
	"helm.sh/helm/v4/internal/urlutil"
	"helm.sh/helm/v4/pkg/chart/loader"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/provenance"
)

// APIVersionV1 is the v1 API version for index and repository files.
const APIVersionV1 = "v1"

var (
	// ErrNoAPIVersion indicates that an API version was not specified.
	ErrNoAPIVersion = errors.New("no API version specified")
	// ErrNoChartVersion indicates that a chart with the given version is not found.
	ErrNoChartVersion = errors.New("no chart version found")
	// ErrNoChartName indicates that a chart with the given name is not found.
	ErrNoChartName = errors.New("no chart name found")
	// ErrEmptyIndexYaml indicates that the content of index.yaml is empty.
	ErrEmptyIndexYaml = errors.New("empty index.yaml file")
)

// MaxIndexEntries is the maximum number of chart versions accepted from a
// single repository index. A value <= 0 disables the limit.
//
// This bounds what a parsed index retains, along with the validation, sorting
// and caching work that follows parsing. It does not bound the peak allocation
// of the parse itself, which happens before the entry count can be known and is
// instead a function of MaxIndexSize -- see the note on that variable.
//
// The default is deliberately far above any legitimate repository rather than
// sized to a particular memory budget. Deployments running under a hard memory
// limit should lower it to match the memory available.
//
// Also see MaxIndexGetSize for the limit on the size of the index file that will be downloaded.
var MaxIndexEntries = 100_000

// ChartVersions is a list of versioned chart references.
// Implements a sorter on Version.
type ChartVersions []*ChartVersion

// Len returns the length.
func (c ChartVersions) Len() int { return len(c) }

// Swap swaps the position of two items in the versions slice.
func (c ChartVersions) Swap(i, j int) { c[i], c[j] = c[j], c[i] }

// Less returns true if the version of entry a is less than the version of entry b.
func (c ChartVersions) Less(a, b int) bool {
	// Failed parse pushes to the back.
	i, err := semver.NewVersion(c[a].Version)
	if err != nil {
		return true
	}
	j, err := semver.NewVersion(c[b].Version)
	if err != nil {
		return false
	}
	return i.LessThan(j)
}

// IndexFile represents the index file in a chart repository
type IndexFile struct {
	// This is used ONLY for validation against chartmuseum's index files and is discarded after validation.
	ServerInfo map[string]any           `json:"serverInfo,omitempty"`
	APIVersion string                   `json:"apiVersion"`
	Generated  time.Time                `json:"generated"`
	Entries    map[string]ChartVersions `json:"entries"`
	PublicKeys []string                 `json:"publicKeys,omitempty"`

	// Annotations are additional mappings uninterpreted by Helm. They are made available for
	// other applications to add information to the index file.
	Annotations map[string]string `json:"annotations,omitempty"`
}

// NewIndexFile initializes an index.
func NewIndexFile() *IndexFile {
	return &IndexFile{
		APIVersion: APIVersionV1,
		Generated:  time.Now(),
		Entries:    map[string]ChartVersions{},
		PublicKeys: []string{},
	}
}

// LoadIndexFile takes a file at the given path and returns an IndexFile object
func LoadIndexFile(path string) (*IndexFile, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	i, err := loadIndex(b, path)
	if err != nil {
		return nil, fmt.Errorf("error loading %s: %w", path, err)
	}
	return i, nil
}

// MustAdd adds a file to the index
// This can leave the index in an unsorted state
func (i IndexFile) MustAdd(md *chart.Metadata, filename, baseURL, digest string) error {
	if i.Entries == nil {
		return errors.New("entries not initialized")
	}

	if md.APIVersion == "" {
		md.APIVersion = chart.APIVersionV1
	}
	if err := validateChartMetadata(md); err != nil {
		return fmt.Errorf("validate failed for %s: %w", filename, err)
	}

	u := filename
	if baseURL != "" {
		_, file := filepath.Split(filename)
		var err error
		u, err = urlutil.URLJoin(baseURL, file)
		if err != nil {
			u = path.Join(baseURL, file)
		}
	}
	cr := &ChartVersion{
		URLs:     []string{u},
		Metadata: md,
		Digest:   digest,
		Created:  time.Now(),
	}
	ee := i.Entries[md.Name]
	i.Entries[md.Name] = append(ee, cr)
	return nil
}

// Add adds a file to the index and logs an error.
//
// Deprecated: Use IndexFile.MustAdd instead. Add logs errors; MustAdd returns them.
func (i IndexFile) Add(md *chart.Metadata, filename, baseURL, digest string) {
	if err := i.MustAdd(md, filename, baseURL, digest); err != nil {
		slog.Error("skipping loading invalid entry for chart", "name", md.Name, "version", md.Version, "file", filename, "error", err)
	}
}

// Has returns true if the index has an entry for a chart with the given name and exact version.
func (i IndexFile) Has(name, version string) bool {
	_, err := i.Get(name, version)
	return err == nil
}

// SortEntries sorts the entries by version in descending order.
//
// In canonical form, the individual version records should be sorted so that
// the most recent release for every version is in the 0th slot in the
// Entries.ChartVersions array. That way, tooling can predict the newest
// version without needing to parse SemVers.
func (i IndexFile) SortEntries() {
	for _, versions := range i.Entries {
		sort.Sort(sort.Reverse(versions))
	}
}

// isVersionRange checks if the version string is a range constraint (e.g., "^1", "~1.10")
// rather than an exact version (e.g., "1.10.0").
func isVersionRange(version string) bool {
	if strings.ContainsAny(version, "^~<>=!*") || strings.Contains(version, "||") || strings.Contains(version, " - ") {
		return true
	}
	core := version
	if idx := strings.IndexAny(version, "-+"); idx != -1 {
		core = version[:idx]
	}
	return strings.ContainsAny(core, "xX")
}

// Get returns the ChartVersion for the given name.
//
// If version is empty, this will return the chart with the latest stable version,
// prerelease versions will be skipped.
func (i IndexFile) Get(name, version string) (*ChartVersion, error) {
	vs, ok := i.Entries[name]
	if !ok {
		return nil, ErrNoChartName
	}
	if len(vs) == 0 {
		return nil, ErrNoChartVersion
	}

	var constraint *semver.Constraints
	if version == "" {
		constraint, _ = semver.NewConstraint("*")
	} else {
		var err error
		constraint, err = semver.NewConstraint(version)
		if err != nil {
			return nil, err
		}
	}

	// when customer inputs specific version, check whether there's an exact match first
	if version != "" {
		for _, ver := range vs {
			if version == ver.Version {
				return ver, nil
			}
		}
	}

	for _, ver := range vs {
		test, err := semver.NewVersion(ver.Version)
		if err != nil {
			continue
		}

		if constraint.Check(test) {
			if version != "" && !isVersionRange(version) {
				slog.Warn("unable to find exact version requested; falling back to closest available version", "chart", name, "requested", version, "selected", ver.Version)
			} else if version != "" && isVersionRange(version) {
				slog.Debug("selected version matching constraint", "chart", name, "constraint", version, "selected", ver.Version)
			}
			return ver, nil
		}
	}
	return nil, fmt.Errorf("no chart version found for %s-%s", name, version)
}

// WriteFile writes an index file to the given destination path.
//
// The mode on the file is set to 'mode'.
func (i IndexFile) WriteFile(dest string, mode os.FileMode) error {
	b, err := yaml.Marshal(i)
	if err != nil {
		return err
	}
	return fileutil.AtomicWriteFile(dest, bytes.NewReader(b), mode)
}

// WriteJSONFile writes an index file in JSON format to the given destination
// path.
//
// The mode on the file is set to 'mode'.
func (i IndexFile) WriteJSONFile(dest string, mode os.FileMode) error {
	b, err := json.MarshalIndent(i, "", "  ")
	if err != nil {
		return err
	}
	return fileutil.AtomicWriteFile(dest, bytes.NewReader(b), mode)
}

// Merge merges the given index file into this index.
//
// This merges by name and version.
//
// If one of the entries in the given index does _not_ already exist, it is added.
// In all other cases, the existing record is preserved.
//
// This can leave the index in an unsorted state
func (i *IndexFile) Merge(f *IndexFile) {
	for _, cvs := range f.Entries {
		for _, cv := range cvs {
			if !i.Has(cv.Name, cv.Version) {
				e := i.Entries[cv.Name]
				i.Entries[cv.Name] = append(e, cv)
			}
		}
	}
}

// ChartVersion represents a chart entry in the IndexFile
type ChartVersion struct {
	*chart.Metadata
	URLs    []string  `json:"urls"`
	Created time.Time `json:"created"`
	Removed bool      `json:"removed,omitempty"`
	Digest  string    `json:"digest,omitempty"`

	// Deprecated: ChecksumDeprecated is ignored (Helm 3 replaced it with Digest). It is
	// retained only so a strict YAML parser accepts the "checksum" field for backwards
	// compatibility; do not use it.
	ChecksumDeprecated string `json:"checksum,omitempty"`

	// Deprecated: EngineDeprecated is ignored (removed in Helm 3). It is retained only so a
	// strict YAML parser accepts the "engine" field for backwards compatibility; do not use it.
	EngineDeprecated string `json:"engine,omitempty"`

	// Deprecated: TillerVersionDeprecated is ignored (removed in Helm 3). It is retained only
	// so a strict YAML parser accepts the "tillerVersion" field for backwards compatibility;
	// do not use it.
	TillerVersionDeprecated string `json:"tillerVersion,omitempty"`

	// Deprecated: URLDeprecated is ignored (superseded by URLs). It is retained only so a
	// strict YAML parser accepts the "url" field for backwards compatibility; do not use it.
	URLDeprecated string `json:"url,omitempty"`
}

// IndexDirectory reads a (flat) directory and generates an index.
//
// It indexes only charts that have been packaged (*.tgz).
//
// The index returned will be in an unsorted state
func IndexDirectory(dir, baseURL string) (*IndexFile, error) {
	archives, err := filepath.Glob(filepath.Join(dir, "*.tgz"))
	if err != nil {
		return nil, err
	}
	moreArchives, err := filepath.Glob(filepath.Join(dir, "**", "*.tgz"))
	if err != nil {
		return nil, err
	}
	archives = append(archives, moreArchives...)

	index := NewIndexFile()
	for _, arch := range archives {
		fname, err := filepath.Rel(dir, arch)
		if err != nil {
			return index, err
		}

		var parentDir string
		parentDir, fname = filepath.Split(fname)
		// filepath.Split appends an extra slash to the end of parentDir. We want to strip that out.
		parentDir = strings.TrimSuffix(parentDir, string(os.PathSeparator))
		parentURL, err := urlutil.URLJoin(baseURL, parentDir)
		if err != nil {
			parentURL = path.Join(baseURL, parentDir)
		}

		// Use the version-aware loader so a v3 chart is indexed with its
		// own loader instead of failing v2 metadata validation and being
		// silently skipped as "not a chart".
		c, err := loader.Load(arch)
		if err != nil {
			// Assume this is not a chart.
			continue
		}
		md, err := indexMetadata(c)
		if err != nil {
			return index, fmt.Errorf("failed reading metadata from %s: %w", fname, err)
		}
		hash, err := provenance.DigestFile(arch)
		if err != nil {
			return index, err
		}
		if err := index.MustAdd(md, fname, parentURL, hash); err != nil {
			return index, fmt.Errorf("failed adding to %s to index: %w", fname, err)
		}
	}
	return index, nil
}

// loadIndex loads an index file and does minimal validity checking.
//
// The source parameter is only used for logging.
// This will fail if API Version is not set (ErrNoAPIVersion) or if the unmarshal fails.
func loadIndex(data []byte, source string) (*IndexFile, error) {
	i := &IndexFile{}

	if len(data) == 0 {
		return i, ErrEmptyIndexYaml
	}

	if err := jsonOrYamlUnmarshal(data, i); err != nil {
		return i, err
	}

	// Bound the entry count before validating, sorting and caching the index.
	// Count versions rather than chart names: an index with a single name and
	// a very long version list costs the same as many names.
	if MaxIndexEntries > 0 {
		entries := 0
		for _, cvs := range i.Entries {
			entries += len(cvs)
		}
		if entries > MaxIndexEntries {
			return i, fmt.Errorf("repository index from %s contains %d chart entries, exceeding the maximum of %d", source, entries, MaxIndexEntries)
		}
	}

	for name, cvs := range i.Entries {
		for idx, v := range slices.Backward(cvs) {
			if v == nil {
				slog.Warn("skipping loading invalid entry for chart: empty entry", "name", name, "source", source)
				cvs = append(cvs[:idx], cvs[idx+1:]...)
				continue
			}
			// When metadata section missing, initialize with no data
			if v.Metadata == nil {
				v.Metadata = &chart.Metadata{}
			}
			if v.APIVersion == "" {
				v.APIVersion = chart.APIVersionV1
			}
			if err := validateChartMetadata(v.Metadata); ignoreSkippableChartValidationError(err) != nil {
				slog.Warn("skipping loading invalid entry for chart", "name", name, "version", v.Version, "source", source, "error", err)
				cvs = append(cvs[:idx], cvs[idx+1:]...)
			}
		}
		// adjust slice to only contain a set of valid versions
		i.Entries[name] = cvs
	}
	i.SortEntries()
	if i.APIVersion == "" {
		return i, ErrNoAPIVersion
	}
	return i, nil
}

// jsonOrYamlUnmarshal unmarshals the given byte slice containing JSON or YAML
// into the provided interface.
//
// It automatically detects whether the data is in JSON or YAML format by
// checking its validity as JSON. If the data is valid JSON, it will use the
// `encoding/json` package to unmarshal it. Otherwise, it will use the
// `sigs.k8s.io/yaml` package to unmarshal the YAML data.
func jsonOrYamlUnmarshal(b []byte, i any) error {
	if json.Valid(b) {
		return json.Unmarshal(b, i)
	}
	return yaml.UnmarshalStrict(b, i)
}

// indexMetadata returns the metadata of a loaded chart in the form stored
// in an index entry. Entries embed v2 metadata, so a v3 chart's metadata is
// converted field for field; the two metadata types carry the same fields.
func indexMetadata(c any) (*chart.Metadata, error) {
	switch ch := c.(type) {
	case *chart.Chart:
		return ch.Metadata, nil
	case *v3chart.Chart:
		md := &chart.Metadata{}
		if err := convertMetadata(ch.Metadata, md); err != nil {
			return nil, err
		}
		return md, nil
	default:
		return nil, fmt.Errorf("unsupported chart type %T", c)
	}
}

// validateChartMetadata validates index entry metadata with the rules for
// its apiVersion. A v3 entry is valid in a repository index, so it is checked
// with the v3 rules instead of being rejected (and dropped) by v2 validation,
// which only allows v1 and v2. Unknown apiVersion values still fail.
func validateChartMetadata(md *chart.Metadata) error {
	if md == nil || md.APIVersion != v3chart.APIVersionV3 {
		return md.Validate()
	}
	md3 := &v3chart.Metadata{}
	if err := convertMetadata(md, md3); err != nil {
		return err
	}
	if err := md3.Validate(); err != nil {
		return err
	}
	// Copy back so the sanitizing done by Validate is kept.
	return convertMetadata(md3, md)
}

// convertMetadata copies metadata between the v2 and v3 metadata types,
// which carry the same fields, via their JSON form.
func convertMetadata(from, to any) error {
	b, err := json.Marshal(from)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, to)
}

// ignoreSkippableChartValidationError inspect the given error and returns nil if
// the error isn't important for index loading
//
// In particular, charts may introduce validations that don't impact repository indexes
// And repository indexes may be generated by older/non-compliant software, which doesn't
// conform to all validations.
func ignoreSkippableChartValidationError(err error) error {
	var verr chart.ValidationError
	if !errors.As(err, &verr) {
		return err
	}

	// https://github.com/helm/helm/issues/12748 (JFrog repository strips alias field)
	if strings.HasPrefix(verr.Error(), "validation: more than one dependency with name or alias") {
		return nil
	}

	return err
}
