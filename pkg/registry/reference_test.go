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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func verify(t *testing.T, actual reference, registry, repository, tag, digest string) {
	t.Helper()
	assert.Equal(t, registry, actual.orasReference.Registry, "Oras reference registry")
	assert.Equal(t, repository, actual.orasReference.Repository, "Oras reference repository")
	assert.Equal(t, tag, actual.orasReference.Reference, "Oras reference reference")
	assert.Equal(t, registry, actual.Registry, "Registry")
	assert.Equal(t, repository, actual.Repository, "Repository")
	assert.Equal(t, tag, actual.Tag, "Tag")
	assert.Equal(t, digest, actual.Digest, "Digest")
	expectedString := registry
	if repository != "" {
		expectedString = expectedString + "/" + repository
	}
	if tag != "" {
		expectedString = expectedString + ":" + tag
	} else {
		expectedString = expectedString + "@" + digest
	}
	assert.Equal(t, expectedString, actual.String(), "String")
}

func TestNewReference(t *testing.T) {
	actual, err := newReference("registry.example.com/repository:1.0@sha256:c6841b3a895f1444a6738b5d04564a57e860ce42f8519c3be807fb6d9bee7888")
	require.NoError(t, err)
	verify(t, actual, "registry.example.com", "repository", "1.0", "sha256:c6841b3a895f1444a6738b5d04564a57e860ce42f8519c3be807fb6d9bee7888")

	actual, err = newReference("oci://registry.example.com/repository:1.0@sha256:c6841b3a895f1444a6738b5d04564a57e860ce42f8519c3be807fb6d9bee7888")
	require.NoError(t, err)
	verify(t, actual, "registry.example.com", "repository", "1.0", "sha256:c6841b3a895f1444a6738b5d04564a57e860ce42f8519c3be807fb6d9bee7888")

	actual, err = newReference("a/b:1@c")
	require.NoError(t, err)
	verify(t, actual, "a", "b", "1", "c")

	actual, err = newReference("a/b:@")
	require.NoError(t, err)
	verify(t, actual, "a", "b", "", "")

	actual, err = newReference("registry.example.com/repository:1.0+001")
	require.NoError(t, err)
	verify(t, actual, "registry.example.com", "repository", "1.0_001", "")

	actual, err = newReference("thing:1.0")
	require.Error(t, err)
	verify(t, actual, "", "", "", "")

	actual, err = newReference("registry.example.com/the/repository@sha256:c6841b3a895f1444a6738b5d04564a57e860ce42f8519c3be807fb6d9bee7888")
	require.NoError(t, err)
	verify(t, actual, "registry.example.com", "the/repository", "", "sha256:c6841b3a895f1444a6738b5d04564a57e860ce42f8519c3be807fb6d9bee7888")
}

func TestGetRegistryHost(t *testing.T) {
	tests := []struct {
		name    string
		ref     string
		want    string
		wantErr bool
	}{
		{name: "full oci reference", ref: "oci://registry.example.com/charts/mychart:1.0.0", want: "registry.example.com"},
		{name: "oci repository path", ref: "oci://registry.example.com/charts", want: "registry.example.com"},
		{name: "oci registry root with port", ref: "oci://127.0.0.1:1", want: "127.0.0.1:1"},
		{name: "oci registry root with port and trailing slash", ref: "oci://127.0.0.1:1/", want: "127.0.0.1:1"},
		{name: "oci registry root without port", ref: "oci://123456789012.dkr.ecr.us-east-1.amazonaws.com", want: "123456789012.dkr.ecr.us-east-1.amazonaws.com"},
		{name: "oci registry root without port and trailing slash", ref: "oci://123456789012.dkr.ecr.us-east-1.amazonaws.com/", want: "123456789012.dkr.ecr.us-east-1.amazonaws.com"},
		{name: "bare registry root", ref: "localhost:5000", want: "localhost:5000"},
		{name: "empty reference", ref: "", wantErr: true},
		{name: "oci scheme only", ref: "oci://", wantErr: true},
		{name: "invalid host", ref: "oci://invalid host/", wantErr: true},
		{name: "double trailing slash", ref: "oci://127.0.0.1:1//", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := GetRegistryHost(tc.ref)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}
