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

package common

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	k8sversion "k8s.io/apimachinery/pkg/util/version"
	"k8s.io/client-go/kubernetes/scheme"
	k8sbaseversion "k8s.io/component-base/version"
)

func TestVersionSet(t *testing.T) {
	vs := VersionSet{"v1", "apps/v1"}
	d := len(vs)
	assert.Equalf(t, 2, d, "Expected 2 versions, got %d", d)

	assert.True(t, vs.Has("apps/v1"), "Expected to find apps/v1")

	assert.False(t, vs.Has("Spanish/inquisition"), "No one expects the Spanish/inquisition")
}

func TestDefaultVersionSet(t *testing.T) {
	assert.True(t, DefaultVersionSet.Has("v1"), "Expected core v1 version set")
}

func TestDefaultCapabilities(t *testing.T) {
	caps := DefaultCapabilities
	kv := caps.KubeVersion
	assert.Equal(t, "v"+k8sbaseversion.DefaultKubeBinaryVersion+".0", kv.String())

	hv := caps.HelmVersion
	assert.Equalf(t, "v4.3", hv.Version, "Expected default HelmVersion to be v4.3, got %q", hv.Version)
}

func TestCapabilitiesCopy(t *testing.T) {
	caps := &Capabilities{APIVersions: VersionSet{"v1", "apps/v1"}}
	copied := caps.Copy()
	assert.Equal(t, caps, copied)

	copied.APIVersions[0] = "batch/v1"
	assert.Equal(t, VersionSet{"v1", "apps/v1"}, caps.APIVersions)
	assert.Equal(t, VersionSet{"batch/v1", "apps/v1"}, copied.APIVersions)
}

// TestDefaultCapabilitiesFromKubeBinaryVersion exercises the production
// version-derived calculation.
func TestDefaultCapabilitiesFromKubeBinaryVersion(t *testing.T) {
	expected := k8sversion.MustParseGeneric(k8sbaseversion.DefaultKubeBinaryVersion)
	wantMajor := strconv.FormatUint(uint64(expected.Major()), 10)
	wantMinor := strconv.FormatUint(uint64(expected.Minor()), 10)

	caps, err := capabilitiesFromKubeBinaryVersion(k8sbaseversion.DefaultKubeBinaryVersion)
	require.NoError(t, err)
	assert.Equal(t, wantMajor, caps.KubeVersion.Major)
	assert.Equal(t, wantMinor, caps.KubeVersion.Minor)
	assert.Equal(t, "v"+wantMajor+"."+wantMinor+".0", caps.KubeVersion.Version)
	assert.Equal(t, "v"+wantMajor+"."+wantMinor+".0", caps.KubeVersion.String())
}

func TestCapabilitiesFromKubeBinaryVersion(t *testing.T) {
	tests := []struct {
		input, major, minor, version string
		wantErr                      bool
	}{
		{input: "1.36", major: "1", minor: "36", version: "v1.36.0"},
		{input: "1.20.5", major: "1", minor: "20", version: "v1.20.0"},
		{input: "not-a-version", wantErr: true},
		{input: "", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			caps, err := capabilitiesFromKubeBinaryVersion(tt.input)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.major, caps.KubeVersion.Major)
			assert.Equal(t, tt.minor, caps.KubeVersion.Minor)
			assert.Equal(t, tt.version, caps.KubeVersion.Version)
		})
	}
}

func TestParseKubeVersion(t *testing.T) {
	kv, err := ParseKubeVersion("v1.16.0")
	require.NoError(t, err, "Expected v1.16.0 to parse successfully")
	assert.Equalf(t, "v1.16.0", kv.Version, "Expected parsed KubeVersion.Version to be v1.16.0, got %q", kv.String())
	assert.Equalf(t, "1", kv.Major, "Expected parsed KubeVersion.Major to be 1, got %q", kv.Major)
	assert.Equalf(t, "16", kv.Minor, "Expected parsed KubeVersion.Minor to be 16, got %q", kv.Minor)
}

func TestParseKubeVersionWithVendorSuffixes(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		wantVer    string
		wantString string
		wantMajor  string
		wantMinor  string
	}{
		{"GKE vendor suffix", "v1.33.4-gke.1245000", "v1.33.4-gke.1245000", "v1.33.4", "1", "33"},
		{"GKE without v", "1.30.2-gke.1587003", "v1.30.2-gke.1587003", "v1.30.2", "1", "30"},
		{"EKS trailing +", "v1.28+", "v1.28+", "v1.28", "1", "28"},
		{"EKS + without v", "1.28+", "v1.28+", "v1.28", "1", "28"},
		{"Standard version", "v1.31.0", "v1.31.0", "v1.31.0", "1", "31"},
		{"Standard without v", "1.29.0", "v1.29.0", "v1.29.0", "1", "29"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kv, err := ParseKubeVersion(tt.input)
			require.NoErrorf(t, err, "ParseKubeVersion()")
			assert.Equalf(t, tt.wantVer, kv.Version, "Version = %q, want %q", kv.Version, tt.wantVer)
			assert.Equalf(t, tt.wantString, kv.String(), "String() = %q, want %q", kv.String(), tt.wantString)
			assert.Equalf(t, tt.wantMajor, kv.Major, "Major = %q, want %q", kv.Major, tt.wantMajor)
			assert.Equalf(t, tt.wantMinor, kv.Minor, "Minor = %q, want %q", kv.Minor, tt.wantMinor)
		})
	}
}

func TestDefaultVersionSetDoesNotTouchGlobalScheme(t *testing.T) {
	assert.True(t, DefaultVersionSet.Has("apiextensions.k8s.io/v1"))
	assert.True(t, DefaultVersionSet.Has("apiextensions.k8s.io/v1beta1"))
	// Programs that embed Helm use client-go's shared scheme.Scheme to decide
	// how to handle objects, so building the default version set must not
	// register types there.
	//
	// The check covers the whole test binary on purpose: an init() in this
	// package or in anything it imports that registers the API extension types
	// in scheme.Scheme makes this test fail, and that is the regression it is
	// meant to catch. It is not a flake. A test that needs these types must
	// use its own scheme rather than register them in scheme.Scheme, or this
	// test would depend on test order.
	assert.False(t, scheme.Scheme.IsGroupRegistered(apiextensionsv1.GroupName))
}
