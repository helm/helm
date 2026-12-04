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

package driver

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDecodeReleaseCorruptPayloads(t *testing.T) {
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	_, err := writer.Write([]byte(`{"name":"example"}`))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	checksum := bytes.Clone(compressed.Bytes())
	checksum[len(checksum)-8] ^= 1
	tests := map[string]string{
		"invalid base64":      "!!!",
		"invalid legacy JSON": base64.StdEncoding.EncodeToString([]byte("not JSON")),
		"truncated gzip":      base64.StdEncoding.EncodeToString(compressed.Bytes()[:compressed.Len()-4]),
		"bad gzip checksum":   base64.StdEncoding.EncodeToString(checksum),
	}
	for name, input := range tests {
		t.Run(name, func(t *testing.T) {
			release, err := decodeRelease(input)
			require.Error(t, err)
			require.Nil(t, release)
		})
	}
	for _, input := range []string{base64.StdEncoding.EncodeToString([]byte(`{"name":"example"}`)), base64.StdEncoding.EncodeToString(compressed.Bytes())} {
		release, err := decodeRelease(input)
		require.NoError(t, err)
		require.Equal(t, "example", release.Name)
	}
}
