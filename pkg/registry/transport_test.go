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
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/oras-project/oras-go/v3/registry/remote/auth"
	"github.com/oras-project/oras-go/v3/registry/remote/retry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	retryv2 "oras.land/oras-go/v2/registry/remote/retry"
)

var errMockRead = errors.New("mock read error")

type errorReader struct{}

func (e *errorReader) Read(_ []byte) (n int, err error) {
	return 0, errMockRead
}

// nonClonableTransport stands in for a RoundTripper an imported package replaced
// http.DefaultTransport with: DefaultTransport is a variable of interface type, so
// it does not always hold an *http.Transport.
type nonClonableTransport struct{}

func (*nonClonableTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("never called")
}

// retryBase returns the transport a v2 or v3 retry transport wraps.
func retryBase(t *testing.T, transport http.RoundTripper) http.RoundTripper {
	t.Helper()
	switch rt := transport.(type) {
	case *retry.Transport:
		return rt.Base
	case *retryv2.Transport:
		return rt.Base
	}
	require.Failf(t, "not a retry transport", "got %T", transport)
	return nil
}

// baseTransport unwraps the transport a retry transport was built from.
func baseTransport(t *testing.T, transport http.RoundTripper) http.RoundTripper {
	t.Helper()
	base := retryBase(t, transport)
	if logged, ok := base.(*LoggingTransport); ok {
		return logged.RoundTripper
	}
	return base
}

func Test_isPrintableContentType(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
		want        bool
	}{
		{
			name:        "Empty content type",
			contentType: "",
			want:        false,
		},
		{
			name:        "General JSON type",
			contentType: "application/json",
			want:        true,
		},
		{
			name:        "General JSON type with charset",
			contentType: "application/json; charset=utf-8",
			want:        true,
		},
		{
			name:        "Random type with application/json prefix",
			contentType: "application/jsonwhatever",
			want:        false,
		},
		{
			name:        "Manifest type in JSON",
			contentType: "application/vnd.oci.image.manifest.v1+json",
			want:        true,
		},
		{
			name:        "Manifest type in JSON with charset",
			contentType: "application/vnd.oci.image.manifest.v1+json; charset=utf-8",
			want:        true,
		},
		{
			name:        "Random content type in JSON",
			contentType: "application/whatever+json",
			want:        true,
		},
		{
			name:        "Plain text type",
			contentType: "text/plain",
			want:        true,
		},
		{
			name:        "Plain text type with charset",
			contentType: "text/plain; charset=utf-8",
			want:        true,
		},
		{
			name:        "Random type with text/plain prefix",
			contentType: "text/plainnnnn",
			want:        false,
		},
		{
			name:        "HTML type",
			contentType: "text/html",
			want:        true,
		},
		{
			name:        "Plain text type with charset",
			contentType: "text/html; charset=utf-8",
			want:        true,
		},
		{
			name:        "Random type with text/html prefix",
			contentType: "text/htmlllll",
			want:        false,
		},
		{
			name:        "Binary type",
			contentType: "application/octet-stream",
			want:        false,
		},
		{
			name:        "Unknown type",
			contentType: "unknown/unknown",
			want:        false,
		},
		{
			name:        "Invalid type",
			contentType: "text/",
			want:        false,
		},
		{
			name:        "Random string",
			contentType: "random123!@#",
			want:        false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isPrintableContentType(tt.contentType))
		})
	}
}

func Test_logResponseBody(t *testing.T) {
	tests := []struct {
		name     string
		resp     *http.Response
		want     string
		wantData []byte
	}{
		{
			name: "Nil body",
			resp: &http.Response{
				Body:   nil,
				Header: http.Header{"Content-Type": []string{"application/json"}},
			},
			want: "   No response body to print",
		},
		{
			name:     "No body",
			wantData: nil,
			resp: &http.Response{
				Body:          http.NoBody,
				ContentLength: 100, // in case of HEAD response, the content length is set but the body is empty
				Header:        http.Header{"Content-Type": []string{"application/json"}},
			},
			want: "   No response body to print",
		},
		{
			name:     "Empty body",
			wantData: []byte(""),
			resp: &http.Response{
				Body:          io.NopCloser(bytes.NewReader([]byte(""))),
				ContentLength: 0,
				Header:        http.Header{"Content-Type": []string{"text/plain"}},
			},
			want: "   Response body is empty",
		},
		{
			name:     "Unknown content length",
			wantData: []byte("whatever"),
			resp: &http.Response{
				Body:          io.NopCloser(bytes.NewReader([]byte("whatever"))),
				ContentLength: -1,
				Header:        http.Header{"Content-Type": []string{"text/plain"}},
			},
			want: "whatever",
		},
		{
			name:     "Missing content type header",
			wantData: []byte("whatever"),
			resp: &http.Response{
				Body:          io.NopCloser(bytes.NewReader([]byte("whatever"))),
				ContentLength: 8,
			},
			want: "   Response body without a content type is not printed",
		},
		{
			name:     "Empty content type header",
			wantData: []byte("whatever"),
			resp: &http.Response{
				Body:          io.NopCloser(bytes.NewReader([]byte("whatever"))),
				ContentLength: 8,
				Header:        http.Header{"Content-Type": []string{""}},
			},
			want: "   Response body without a content type is not printed",
		},
		{
			name:     "Non-printable content type",
			wantData: []byte("binary data"),
			resp: &http.Response{
				Body:          io.NopCloser(bytes.NewReader([]byte("binary data"))),
				ContentLength: 11,
				Header:        http.Header{"Content-Type": []string{"application/octet-stream"}},
			},
			want: "   Response body of content type \"application/octet-stream\" is not printed",
		},
		{
			name:     "Body at the limit",
			wantData: bytes.Repeat([]byte("a"), int(payloadSizeLimit)),
			resp: &http.Response{
				Body:          io.NopCloser(bytes.NewReader(bytes.Repeat([]byte("a"), int(payloadSizeLimit)))),
				ContentLength: payloadSizeLimit,
				Header:        http.Header{"Content-Type": []string{"text/plain"}},
			},
			want: string(bytes.Repeat([]byte("a"), int(payloadSizeLimit))),
		},
		{
			name:     "Body larger than limit",
			wantData: bytes.Repeat([]byte("a"), int(payloadSizeLimit+1)),
			resp: &http.Response{
				Body:          io.NopCloser(bytes.NewReader(bytes.Repeat([]byte("a"), int(payloadSizeLimit+1)))), // 1 byte larger than limit
				ContentLength: payloadSizeLimit + 1,
				Header:        http.Header{"Content-Type": []string{"text/plain"}},
			},
			want: string(bytes.Repeat([]byte("a"), int(payloadSizeLimit))) + "\n...(truncated)",
		},
		{
			name:     "Printable content type within limit",
			wantData: []byte("data"),
			resp: &http.Response{
				Body:          io.NopCloser(bytes.NewReader([]byte("data"))),
				ContentLength: 4,
				Header:        http.Header{"Content-Type": []string{"text/plain"}},
			},
			want: "data",
		},
		{
			name:     "Actual body size is larger than content length",
			wantData: []byte("data"),
			resp: &http.Response{
				Body:          io.NopCloser(bytes.NewReader([]byte("data"))),
				ContentLength: 3, // mismatched content length
				Header:        http.Header{"Content-Type": []string{"text/plain"}},
			},
			want: "data",
		},
		{
			name:     "Actual body size is larger than content length and exceeds limit",
			wantData: bytes.Repeat([]byte("a"), int(payloadSizeLimit+1)),
			resp: &http.Response{
				Body:          io.NopCloser(bytes.NewReader(bytes.Repeat([]byte("a"), int(payloadSizeLimit+1)))), // 1 byte larger than limit
				ContentLength: 1,                                                                                 // mismatched content length
				Header:        http.Header{"Content-Type": []string{"text/plain"}},
			},
			want: string(bytes.Repeat([]byte("a"), int(payloadSizeLimit))) + "\n...(truncated)",
		},
		{
			name:     "Actual body size is smaller than content length",
			wantData: []byte("data"),
			resp: &http.Response{
				Body:          io.NopCloser(bytes.NewReader([]byte("data"))),
				ContentLength: 5, // mismatched content length
				Header:        http.Header{"Content-Type": []string{"text/plain"}},
			},
			want: "data",
		},
		{
			name: "Body contains token",
			resp: &http.Response{
				Body:          io.NopCloser(bytes.NewReader([]byte(`{"token":"12345"}`))),
				ContentLength: 17,
				Header:        http.Header{"Content-Type": []string{"application/json"}},
			},
			wantData: []byte(`{"token":"12345"}`),
			want:     "   Response body redacted due to potential credentials",
		},
		{
			name: "Body contains access_token",
			resp: &http.Response{
				Body:          io.NopCloser(bytes.NewReader([]byte(`{"access_token":"12345"}`))),
				ContentLength: 17,
				Header:        http.Header{"Content-Type": []string{"application/json"}},
			},
			wantData: []byte(`{"access_token":"12345"}`),
			want:     "   Response body redacted due to potential credentials",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, logResponseBody(tt.resp))
			// validate the response body
			if tt.resp.Body != nil {
				readBytes, err := io.ReadAll(tt.resp.Body)
				require.NoError(t, err, "failed to read body after logResponseBody()")
				assert.True(t, bytes.Equal(tt.wantData, readBytes), "resp.Body after logResponseBody()")
				assert.NoError(t, tt.resp.Body.Close(), "failed to close body after logResponseBody()")
			}
		})
	}
}

func Test_logResponseBody_error(t *testing.T) {
	tests := []struct {
		name string
		resp *http.Response
		want string
	}{
		{
			name: "Error reading body",
			resp: &http.Response{
				Body:          io.NopCloser(&errorReader{}),
				ContentLength: 10,
				Header:        http.Header{"Content-Type": []string{"text/plain"}},
			},
			want: "   Error reading response body: mock read error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, logResponseBody(tt.resp))
			assert.NoError(t, tt.resp.Body.Close(), "failed to close body after logResponseBody()")
		})
	}
}

func Test_containsCredentials(t *testing.T) {
	tests := []struct {
		name string
		body string
		want bool
	}{
		{
			name: "Contains token keyword",
			body: `{"token": "12345"}`,
			want: true,
		},
		{
			name: "Contains quoted token keyword",
			body: `whatever "token" blah`,
			want: true,
		},
		{
			name: "Contains unquoted token keyword",
			body: `whatever token blah`,
			want: false,
		},
		{
			name: "Contains access_token keyword",
			body: `{"access_token": "12345"}`,
			want: true,
		},
		{
			name: "Contains quoted access_token keyword",
			body: `whatever "access_token" blah`,
			want: true,
		},
		{
			name: "Contains unquoted access_token keyword",
			body: `whatever access_token blah`,
			want: false,
		},
		{
			name: "Does not contain credentials",
			body: `{"key": "value"}`,
			want: false,
		},
		{
			name: "Empty body",
			body: ``,
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, containsCredentials(tt.body))
		})
	}
}

func Test_NewTransport(t *testing.T) {
	defer func(orig http.RoundTripper) { http.DefaultTransport = orig }(http.DefaultTransport)

	tests := []struct {
		name      string
		debug     bool
		installed http.RoundTripper
	}{
		{name: "clonable default transport", installed: &http.Transport{}},
		{name: "replaced default transport", installed: &nonClonableTransport{}},
		{name: "clonable default transport, debug", debug: true, installed: &http.Transport{}},
		{name: "replaced default transport, debug", debug: true, installed: &nonClonableTransport{}},
	}

	// NewTransport is exported and keeps the oras-go v2 return type for SDK
	// source compatibility; newTransport is what the client uses.
	constructors := []struct {
		name  string
		build func(debug bool) http.RoundTripper
		want  http.RoundTripper
	}{
		{
			name:  "NewTransport (v2)",
			build: func(debug bool) http.RoundTripper { return NewTransport(debug) },
			want:  &retryv2.Transport{},
		},
		{
			name:  "newTransport (v3)",
			build: func(debug bool) http.RoundTripper { return newTransport(debug) },
			want:  &retry.Transport{},
		},
	}

	for _, ctor := range constructors {
		for _, tt := range tests {
			t.Run(ctor.name+"/"+tt.name, func(t *testing.T) {
				http.DefaultTransport = tt.installed

				transport := ctor.build(tt.debug)
				assert.IsType(t, ctor.want, transport)
				base := baseTransport(t, transport)

				if tt.debug {
					_, ok := retryBase(t, transport).(*LoggingTransport)
					require.True(t, ok, "expected the transport to be wrapped for debug output, got %T", retryBase(t, transport))
				}

				assert.NotSame(t, tt.installed, base, "the process-wide default transport must not be handed out")

				inner, ok := base.(*http.Transport)
				require.True(t, ok, "TLS settings can only be applied to an *http.Transport, got %T", base)

				conf := &tls.Config{InsecureSkipVerify: true}
				_, err := ensureTLSConfig(&auth.Client{Client: &http.Client{Transport: transport}}, conf)
				require.NoError(t, err, "TLS settings should be applicable to a Helm registry transport")
				assert.Same(t, conf, inner.TLSClientConfig)

				if shared, ok := tt.installed.(*http.Transport); ok {
					assert.NotSame(t, conf, shared.TLSClientConfig,
						"configuring Helm's transport must not reach the process-wide default transport")
				}
			})
		}
	}
}

func TestNewClient_builderTransport(t *testing.T) {
	defer func(orig http.RoundTripper) { http.DefaultTransport = orig }(http.DefaultTransport)

	installed := &nonClonableTransport{}
	http.DefaultTransport = installed

	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
	)
	require.NoError(t, err)

	// The builder only applies TLS settings to an *http.Transport, so the
	// config-driven path must not start from the replaced default transport.
	_, ok := c.builder.BaseTransport.(*http.Transport)
	require.True(t, ok, "TLS settings can only be applied to an *http.Transport, got %T", c.builder.BaseTransport)
	assert.NotSame(t, installed, c.builder.BaseTransport, "the process-wide default transport must not be handed out")
}
