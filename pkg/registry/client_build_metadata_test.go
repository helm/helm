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
