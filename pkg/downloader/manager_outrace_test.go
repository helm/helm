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

package downloader

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/pkg/getter"
	"helm.sh/helm/v4/pkg/repo/v1"
)

// TestParallelRepoUpdateOutIsNotRaced runs parallelRepoUpdate over several
// repositories that all fail to download. Each goroutine writes a status line
// to m.Out, and bytes.Buffer is not safe for concurrent use, so without the
// lock in parallelRepoUpdate the race detector reports a data race.
func TestParallelRepoUpdateOutIsNotRaced(t *testing.T) {
	var entries []*repo.Entry
	for i := 0; i < 16; i++ {
		entries = append(entries, &repo.Entry{
			Name: fmt.Sprintf("unreachable-%d", i),
			// Port 1 on loopback refuses connections, so each download fails fast.
			URL: fmt.Sprintf("http://127.0.0.1:1/chart-%d", i),
		})
	}

	b := bytes.NewBuffer(nil)
	m := &Manager{
		Out: b,
		Getters: getter.Providers{getter.Provider{
			Schemes: []string{"http", "https"},
			New:     getter.NewHTTPGetter,
		}},
		RepositoryCache: t.TempDir(),
	}

	require.NoError(t, m.parallelRepoUpdate(entries))
	for i := 0; i < 16; i++ {
		require.Contains(t, b.String(), fmt.Sprintf("unreachable-%d", i))
	}
}
