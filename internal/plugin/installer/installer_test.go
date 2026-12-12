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

package installer

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsRemoteHTTPArchive(t *testing.T) {
	srv := mockArchiveServer()
	defer srv.Close()
	source := srv.URL + "/plugins/fake-plugin-0.0.1.tar.gz"

	assert.False(t, isRemoteHTTPArchive("/not/a/URL"), "Expected non-URL to return false")

	// URLs with valid archive extensions are considered valid archives
	// even if the server is unreachable (optimization to avoid unnecessary HTTP requests)
	assert.True(t, isRemoteHTTPArchive("https://127.0.0.1:123/fake/plugin-1.2.3.tgz"), "URL with .tgz extension should be considered a valid archive")

	// Test with invalid extension and unreachable server
	assert.False(t, isRemoteHTTPArchive("https://127.0.0.1:123/fake/plugin-1.2.3.notanarchive"), "Bad URL without valid extension should not succeed")
	assert.True(t, isRemoteHTTPArchive(source), "Expected %q to be a valid archive URL", source)
	assert.False(t, isRemoteHTTPArchive(source+"-not-an-extension"), "Expected media type match to fail")
}

func TestIsRemoteHTTPArchiveWithoutSuffix(t *testing.T) {
	mockTgz, err := base64.StdEncoding.DecodeString(fakePluginB64)
	require.NoError(t, err, "Could not decode fake tgz plugin")

	archiveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(mockTgz)
	}))
	defer archiveSrv.Close()

	binarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		fmt.Fprintln(w, "not an archive")
	}))
	defer binarySrv.Close()

	htmlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintln(w, "<html></html>")
	}))
	defer htmlSrv.Close()

	assert.True(t, isRemoteHTTPArchive(archiveSrv.URL+"/packages/generic/helm-bump/0.0.1/bump"),
		"a gzip tarball served without an archive suffix should be detected")
	assert.False(t, isRemoteHTTPArchive(binarySrv.URL+"/packages/generic/helm-bump/0.0.1/bump"),
		"a generic binary that is not an archive should not be detected")
	assert.False(t, isRemoteHTTPArchive(htmlSrv.URL+"/some/repo"),
		"an HTML page should not be detected")
}
