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
	"os"
	"time"

	"github.com/spf13/cobra"

	"helm.sh/helm/v4/pkg/cmd/require"
	"helm.sh/helm/v4/pkg/registry"
	"helm.sh/helm/v4/pkg/repo/v1"
)

const repoPushDesc = `
Upload a chart repository index file (index.yaml) to an OCI registry as a
Helm repository index artifact.

The destination is the full OCI reference of the index artifact,
'oci://HOST/PATH[:TAG]'; the tag defaults to "latest":

    $ helm repo push index.yaml oci://registry.example.com/platform/index

The file is uploaded as it is. Charts are not uploaded: push them with
'helm push' before you generate the index with 'helm repo index'.
`

type repoPushOptions struct {
	certFile              string
	keyFile               string
	caFile                string
	username              string
	password              string
	insecureSkipTLSVerify bool
	plainHTTP             bool
}

func newRepoPushCmd(out io.Writer) *cobra.Command {
	o := &repoPushOptions{}

	cmd := &cobra.Command{
		Use:   "push [INDEX_FILE] [OCI_URL]",
		Short: "push a chart repository index to an OCI registry",
		Long:  repoPushDesc,
		Args:  require.ExactArgs(2),
		ValidArgsFunction: func(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
			if len(args) == 0 {
				// Allow file completion when completing the argument for the index file
				return nil, cobra.ShellCompDirectiveDefault
			}
			if len(args) == 1 {
				return []string{"oci://"}, cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace
			}
			return noMoreArgsComp()
		},
		RunE: func(_ *cobra.Command, args []string) error {
			return o.run(out, args[0], args[1])
		},
	}

	f := cmd.Flags()
	f.StringVar(&o.certFile, "cert-file", "", "identify registry client using this SSL certificate file")
	f.StringVar(&o.keyFile, "key-file", "", "identify registry client using this SSL key file")
	f.StringVar(&o.caFile, "ca-file", "", "verify certificates of HTTPS-enabled servers using this CA bundle")
	f.BoolVar(&o.insecureSkipTLSVerify, "insecure-skip-tls-verify", false, "skip tls certificate checks for the index upload")
	f.BoolVar(&o.plainHTTP, "plain-http", false, "use insecure HTTP connections for the index upload")
	f.StringVar(&o.username, "username", "", "registry username where to push the index")
	f.StringVar(&o.password, "password", "", "registry password where to push the index")

	return cmd
}

func (o *repoPushOptions) run(out io.Writer, indexFile, remote string) error {
	if !registry.IsOCI(remote) {
		return errors.New("destination must be an oci:// reference")
	}

	// The index is validated before it is read again to be pushed as it is.
	// An index with invalid entries is accepted, with a warning for each, as
	// everywhere else an index is loaded.
	fi, err := os.Stat(indexFile)
	if err != nil {
		return fmt.Errorf("cannot read the index file %s: %w", indexFile, err)
	}
	if fi.IsDir() {
		return fmt.Errorf("%s must be an index file, not a directory", indexFile)
	}
	if repo.MaxIndexGetSize > 0 && uint64(fi.Size()) > repo.MaxIndexGetSize {
		return fmt.Errorf("%s exceeds the maximum repository index size of %d bytes", indexFile, repo.MaxIndexGetSize)
	}
	index, err := repo.LoadIndexFile(indexFile)
	if err != nil {
		return fmt.Errorf("invalid index file %s: %w", indexFile, err)
	}

	data, err := os.ReadFile(indexFile)
	if err != nil {
		return fmt.Errorf("cannot read the index file %s: %w", indexFile, err)
	}
	created, err := indexCreationTime(index)
	if err != nil {
		return err
	}

	registryHost, err := registry.GetRegistryHost(remote)
	if err != nil {
		return fmt.Errorf("parsing destination: %w", err)
	}
	registryClient, err := newRegistryClient(
		out, o.certFile, o.keyFile, o.caFile, o.insecureSkipTLSVerify, o.plainHTTP, &registryHost, false, o.username, o.password,
	)
	if err != nil {
		return fmt.Errorf("creating registry client: %w", err)
	}

	var opts []registry.RepositoryIndexPushOption
	if created != "" {
		opts = append(opts, registry.PushRepositoryIndexOptCreationTime(created))
	}
	_, err = registryClient.PushRepositoryIndex(data, remote, opts...)
	return err
}

// indexCreationTime returns the creation time of a repository index artifact
// as an RFC 3339 time stamp, or "" for the current time. SOURCE_DATE_EPOCH
// comes first. Without it, the time an index was generated makes the same
// index give the same artifact when it is pushed again.
func indexCreationTime(index *repo.IndexFile) (string, error) {
	t, err := sourceDateEpochFromEnv()
	if err != nil {
		return "", err
	}
	switch {
	case t != nil:
		return t.Format(time.RFC3339), nil
	case !index.Generated.IsZero():
		return index.Generated.UTC().Format(time.RFC3339), nil
	}
	return "", nil
}
