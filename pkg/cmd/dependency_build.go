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

package cmd

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"k8s.io/client-go/util/homedir"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/cmd/require"
	"helm.sh/helm/v4/pkg/downloader"
	"helm.sh/helm/v4/pkg/getter"
)

const dependencyBuildDesc = `
Build out the charts/ directory from the Chart.lock file.

Build is used to reconstruct a chart's dependencies to the state specified in
the lock file. This will not re-negotiate dependencies, as 'helm dependency update'
does.

If no lock file is found, 'helm dependency build' will mirror the behavior
of 'helm dependency update'.
`

func newDependencyBuildCmd(out io.Writer) *cobra.Command {
	client := action.NewDependency()

	cmd := &cobra.Command{
		Use:   "build CHART",
		Short: "rebuild the charts/ directory based on the Chart.lock file",
		Long:  dependencyBuildDesc,
		Args:  require.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			chartpath := "."
			if len(args) > 0 {
				chartpath = filepath.Clean(args[0])
			}
			sourceDateEpoch, err := sourceDateEpochFromEnv()
			if err != nil {
				return err
			}

			warnDependencyCliCredentials(client.Username, client.Password, client.PassCredentialsAll)
			registryClient, err := newRegistryClient(out, client.CertFile, client.KeyFile, client.CaFile,
				client.InsecureSkipTLSVerify, client.PlainHTTP, nil, client.PassCredentialsAll, client.Username, client.Password)
			if err != nil {
				return fmt.Errorf("missing registry client: %w", err)
			}

			man := &downloader.Manager{
				Out:                 out,
				ChartPath:           chartpath,
				Keyring:             client.Keyring,
				SkipUpdate:          client.SkipRefresh,
				OnlyReferencedRepos: client.OnlyReferencedRepos,
				Getters:             getter.All(settings),
				RegistryClient:      registryClient,
				RepositoryConfig:    settings.RepositoryConfig,
				RepositoryCache:     settings.RepositoryCache,
				ContentCache:        settings.ContentCache,
				Debug:               settings.Debug,
				SourceDateEpoch:     sourceDateEpoch,
			}
			if client.Verify {
				man.Verify = downloader.VerifyAlways
			}
			err = man.Build()
			if e, ok := errors.AsType[downloader.ErrRepoNotFound](err); ok {
				return fmt.Errorf("%s. Please add the missing repos via 'helm repo add'", e.Error())
			}
			return err
		},
	}

	f := cmd.Flags()
	addDependencySubcommandFlags(f, client)

	return cmd
}

// defaultKeyring returns the expanded path to the default keyring.
//
// The legacy pubring.gpg file is preferred and treated as absent only when
// stat fails with "not exist" — any other stat error (e.g. permissions)
// keeps the legacy path so the real error surfaces when the file is opened.
// If the legacy file is absent, the file-backed pubring.kbx path takes over
// under the same rule. When neither exists, the legacy path is returned so
// error messages keep pointing at the traditional default.
func defaultKeyring() string {
	gnupgHome := filepath.Join(homedir.HomeDir(), ".gnupg")
	if v, ok := os.LookupEnv("GNUPGHOME"); ok {
		gnupgHome = v
	}
	legacy := filepath.Join(gnupgHome, "pubring.gpg")
	if _, err := os.Stat(legacy); !errors.Is(err, fs.ErrNotExist) {
		return legacy
	}
	keybox := filepath.Join(gnupgHome, "pubring.kbx")
	if _, err := os.Stat(keybox); !errors.Is(err, fs.ErrNotExist) {
		return keybox
	}
	return legacy
}
