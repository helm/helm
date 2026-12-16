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

package main

import (
	"io"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegistryHostForRef(t *testing.T) {
	tests := []struct {
		name    string
		repoURL string
		ref     string
		want    string
		wantErr bool
	}{
		{
			name: "oci ref without --repo",
			ref:  "oci://registry.example.com/charts/mychart",
			want: "registry.example.com",
		},
		{
			name: "oci ref with a port",
			ref:  "oci://registry.example.com:5000/charts/mychart",
			want: "registry.example.com:5000",
		},
		{
			name: "non-oci ref without --repo has no derivable host",
			ref:  "stable/mychart",
			want: "",
		},
		{
			name:    "--repo takes precedence over the ref",
			repoURL: "https://charts.example.com/repo",
			ref:     "mychart",
			want:    "charts.example.com",
		},
		{
			name:    "--repo wins even when the ref is itself an oci ref",
			repoURL: "https://charts.example.com/repo",
			ref:     "oci://attacker.example.com/charts/mychart",
			want:    "charts.example.com",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := registryHostForRef(tt.repoURL, tt.ref)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestPassCredentialsFlagRegisteredOnHostlessCommands is a cheap guard
// against the exact regression this change fixes: the warning (and the
// advisory) point operators at --pass-credentials-all as the escape hatch for
// these three commands specifically, so all three must actually register it.
func TestPassCredentialsFlagRegisteredOnHostlessCommands(t *testing.T) {
	cmds := map[string]*cobra.Command{
		"dependency update": newDependencyUpdateCmd(nil, io.Discard),
		"dependency build":  newDependencyBuildCmd(io.Discard),
		"package":           newPackageCmd(io.Discard),
	}
	for name, cmd := range cmds {
		t.Run(name, func(t *testing.T) {
			require.NotNil(t, cmd.Flags().Lookup("pass-credentials-all"),
				"%q must register --pass-credentials-all, or the hostless-credentials warning names a flag that does not exist", name)
		})
	}
}
