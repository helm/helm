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

package registry

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A chart version carrying build metadata is pushed under a tag with "+"
// replaced by "_" (see newReference and #10166), while Client.Tags reports the
// tag back in its semver spelling. Pulling such a chart must accept both
// spellings and hand the registry the tag spelling again.
func TestValidateReferenceWithBuildMetadataTag(t *testing.T) {
	tests := []struct {
		name    string
		ref     string
		version string
	}{
		{
			name: "tag as printed by helm push",
			ref:  "/charts/chart:0.1.0_meta",
		},
		{
			name:    "explicit build metadata version",
			ref:     "/charts/chart",
			version: "0.1.0+meta",
		},
		{
			name:    "build metadata version with tag",
			ref:     "/charts/chart:0.1.0_meta",
			version: "0.1.0+meta",
		},
		{
			name: "tag in semver spelling",
			ref:  "/charts/chart:0.1.0+meta",
		},
		{
			name:    "tag in semver spelling with version",
			ref:     "/charts/chart:0.1.0+meta",
			version: "0.1.0+meta",
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/tags/list") {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"name":"charts/chart","tags":["0.1.0_meta","0.2.0"]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	client, err := NewClient(ClientOptPlainHTTP())
	require.NoError(t, err)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ref := "oci://" + host + tt.ref
			u, err := url.Parse(ref)
			require.NoError(t, err)

			_, gotURL, err := client.ValidateReference(ref, tt.version, u)
			require.NoError(t, err)
			assert.Equal(t, "charts/chart:0.1.0_meta", gotURL.Path)
		})
	}
}

// A reference that also carries a digest validates the tag before it resolves
// it, so the tag it asks the registry for has to be the spelling the registry
// actually stores.
func TestValidateReferenceWithBuildMetadataTagAndDigest(t *testing.T) {
	const digest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"

	var requested []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested = append(requested, r.URL.Path)
		if strings.HasSuffix(r.URL.Path, "/tags/list") {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"name":"charts/chart","tags":["0.1.0_meta"]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	client, err := NewClient(ClientOptPlainHTTP())
	require.NoError(t, err)

	ref := "oci://" + host + "/charts/chart:0.1.0_meta@" + digest
	u, err := url.Parse(ref)
	require.NoError(t, err)

	_, gotURL, err := client.ValidateReference(ref, "", u)
	require.NoError(t, err)
	assert.Equal(t, "charts/chart@"+digest, gotURL.Path)
	assert.Contains(t, requested, "/v2/charts/chart/manifests/0.1.0_meta")
}

// A tag that does not match the build metadata version stays a mismatch, and
// the error reports the version spelling the caller passed. A version without
// build metadata is passed through unchanged.
func TestValidateReferenceBuildMetadataTagMismatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/tags/list") {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"name":"charts/chart","tags":["0.1.0_other","0.1.0","0.1.0_meta"]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	client, err := NewClient(ClientOptPlainHTTP())
	require.NoError(t, err)

	tests := []struct {
		name     string
		ref      string
		version  string
		wantPath string
		wantErr  string
	}{
		{
			name:     "version without build metadata is unchanged",
			ref:      "/charts/chart:0.1.0",
			version:  "0.1.0",
			wantPath: "charts/chart:0.1.0",
		},
		{
			name:    "tag does not match the build metadata version",
			ref:     "/charts/chart:0.1.0_other",
			version: "0.1.0+meta",
			wantErr: "chart reference and version mismatch: 0.1.0+meta is not 0.1.0_other",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ref := "oci://" + host + tt.ref
			u, err := url.Parse(ref)
			require.NoError(t, err)

			_, gotURL, err := client.ValidateReference(ref, tt.version, u)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Equal(t, tt.wantErr, err.Error())
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantPath, gotURL.Path)
		})
	}
}
