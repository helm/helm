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
	"net/http"
	"net/http/httptest"
	"strings"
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

// TestParallelRepoUpdateSuccessOutIsNotRaced covers the success branch of
// parallelRepoUpdate. Every repository is served by a local test server with a
// valid index, so each goroutine writes its "Successfully got an update" line
// to m.Out under the same lock as the failure path.
func TestParallelRepoUpdateSuccessOutIsNotRaced(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("apiVersion: v1\nentries: {}\n"))
	}))
	defer srv.Close()

	var entries []*repo.Entry
	for i := 0; i < 16; i++ {
		entries = append(entries, &repo.Entry{
			Name: fmt.Sprintf("reachable-%d", i),
			URL:  fmt.Sprintf("%s/chart-%d", srv.URL, i),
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
	require.Equal(t, 16, strings.Count(b.String(), "Successfully got an update"))
	require.NotContains(t, b.String(), "Unable to get an update")
}
