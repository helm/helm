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
	"compress/gzip"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/distribution/distribution/v3/configuration"
	"github.com/distribution/distribution/v3/registry"
	_ "github.com/distribution/distribution/v3/registry/auth/htpasswd"
	_ "github.com/distribution/distribution/v3/registry/auth/token"
	_ "github.com/distribution/distribution/v3/registry/storage/driver/inmemory"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/suite"
	"golang.org/x/crypto/bcrypt"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/registry/remote"

	"helm.sh/helm/v4/internal/tlsutil"
)

const (
	tlsServerKey  = "./testdata/tls/server.key"
	tlsServerCert = "./testdata/tls/server.crt"
	tlsCA         = "./testdata/tls/ca.crt"
	tlsKey        = "./testdata/tls/client.key"
	tlsCert       = "./testdata/tls/client.crt"
)

var (
	testWorkspaceDir         = "helm-registry-test"
	testHtpasswdFileBasename = "authtest.htpasswd"
	testUsername             = "myuser"
	testPassword             = "mypass"
	testIssuer               = "testissuer"
	testService              = "testservice"
)

type TestRegistry struct {
	suite.Suite
	Out                     io.Writer
	FakeRegistryHost        string
	DockerRegistryHost      string
	AuthServerHost          string
	CompromisedRegistryHost string
	WorkspaceDir            string
	RegistryClient          *Client
	dockerRegistry          *registry.Registry
}

func setup(suite *TestRegistry, tlsEnabled, insecure bool, auth string) {
	suite.WorkspaceDir = testWorkspaceDir
	suite.Require().NoError(os.RemoveAll(suite.WorkspaceDir), "no error removing test workspace dir")
	suite.Require().NoError(os.Mkdir(suite.WorkspaceDir, 0o700), "no error creating test workspace dir")

	var out bytes.Buffer

	suite.Out = &out
	credentialsFile := filepath.Join(suite.WorkspaceDir, CredentialsFileBasename)

	// init test client
	opts := []ClientOption{
		ClientOptDebug(true),
		ClientOptEnableCache(true),
		ClientOptWriter(suite.Out),
		ClientOptCredentialsFile(credentialsFile),
		// The test registry's host is not known until the listener below
		// binds a port, so the all-hosts option is used here rather than
		// ClientOptBasicAuthForHost; this suite is testing registry
		// operations, not credential scoping.
		ClientOptBasicAuthAllHosts(testUsername, testPassword),
	}

	var err error
	if tlsEnabled {
		var tlsConf *tls.Config
		if insecure {
			tlsConf, err = tlsutil.NewTLSConfig(
				tlsutil.WithInsecureSkipVerify(true),
			)
		} else {
			tlsConf, err = tlsutil.NewTLSConfig(
				tlsutil.WithCertKeyPairFiles(tlsCert, tlsKey),
				tlsutil.WithCAFile(tlsCA),
			)
		}
		httpClient := &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: tlsConf,
				// Test_1_Login swaps in a TLS config that must fail verification,
				// but net/http returns connections to the idle pool asynchronously
				// after the body closes; disabling keep-alives prevents a trusted
				// connection from Test_0_Login landing after CloseIdleConnections.
				DisableKeepAlives: true,
			},
		}
		suite.Require().NoError(err, "no error loading tls config")
		opts = append(opts, ClientOptHTTPClient(httpClient))
	} else {
		opts = append(opts, ClientOptPlainHTTP())
	}

	suite.RegistryClient, err = NewClient(opts...)
	suite.Require().NoError(err, "no error creating registry client")

	// create htpasswd file (w BCrypt, which is required)
	pwBytes, err := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.DefaultCost)
	suite.Require().NoError(err, "no error generating bcrypt password for test htpasswd file")
	htpasswdPath := filepath.Join(suite.WorkspaceDir, testHtpasswdFileBasename)
	suite.Require().NoError(os.WriteFile(htpasswdPath, fmt.Appendf(nil, "%s:%s\n", testUsername, string(pwBytes)), 0o644), "no error creating test htpasswd file")

	// Registry config
	config := &configuration.Configuration{}
	lnCfg := net.ListenConfig{}
	ln, err := lnCfg.Listen(suite.T().Context(), "tcp", "127.0.0.1:0")
	suite.Require().NoError(err, "no error finding free port for test registry")
	defer func() { _ = ln.Close() }()

	// Use localhost for HTTP tests and helm-test-registry for TLS tests.
	// TLS tests need a different hostname to match the certificate.
	port := ln.Addr().(*net.TCPAddr).Port
	if tlsEnabled {
		suite.DockerRegistryHost = fmt.Sprintf("helm-test-registry:%d", port)
	} else {
		suite.DockerRegistryHost = fmt.Sprintf("127.0.0.1:%d", port)
	}

	config.HTTP.Addr = ln.Addr().String()
	config.HTTP.DrainTimeout = time.Duration(10) * time.Second
	config.Storage = map[string]configuration.Parameters{"inmemory": map[string]any{}}

	if auth == "token" {
		ln, err := lnCfg.Listen(suite.T().Context(), "tcp", "127.0.0.1:0")
		suite.Require().NoError(err, "no error finding free port for test auth server")
		defer ln.Close()

		// set test auth server host
		suite.AuthServerHost = ln.Addr().String()

		config.Auth = configuration.Auth{
			"token": configuration.Parameters{
				"realm":          "http://" + suite.AuthServerHost + "/auth",
				"service":        testService,
				"issuer":         testIssuer,
				"rootcertbundle": tlsServerCert,
			},
		}
	} else {
		config.Auth = configuration.Auth{
			"htpasswd": configuration.Parameters{
				"realm": "localhost",
				"path":  htpasswdPath,
			},
		}
	}

	// config tls
	if tlsEnabled {
		// TLS config
		// this set tlsConf.ClientAuth = tls.RequireAndVerifyClientCert in the
		// server tls config
		config.HTTP.TLS.Certificate = tlsServerCert
		config.HTTP.TLS.Key = tlsServerKey
		// Skip client authentication if the registry is insecure.
		if !insecure {
			config.HTTP.TLS.ClientCAs = []string{tlsCA}
		}
	}
	suite.dockerRegistry, err = registry.NewRegistry(suite.T().Context(), config)
	suite.Require().NoError(err, "no error creating test registry")

	suite.FakeRegistryHost = initFakeRegistryTestServer()
	suite.CompromisedRegistryHost = initCompromisedRegistryTestServer()
	go func() {
		_ = suite.dockerRegistry.ListenAndServe()
	}()
}

func teardown(suite *TestRegistry) {
	if suite.dockerRegistry != nil {
		_ = suite.dockerRegistry.Shutdown(suite.T().Context())
	}
}

func initCompromisedRegistryTestServer() string {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "manifests"):
			w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
			w.WriteHeader(http.StatusOK)

			_, _ = fmt.Fprintf(w, `{ "schemaVersion": 2, "config": {
    "mediaType": "%s",
    "digest": "sha256:a705ee2789ab50a5ba20930f246dbd5cc01ff9712825bb98f57ee8414377f133",
    "size": 181
  },
  "layers": [
    {
      "mediaType": "%s",
      "digest": "sha256:ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb",
      "size": 1
    }
  ]
}`, ConfigMediaType, ChartLayerMediaType)
		case r.URL.Path == "/v2/testrepo/supposedlysafechart/blobs/sha256:a705ee2789ab50a5ba20930f246dbd5cc01ff9712825bb98f57ee8414377f133":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{\"name\":\"mychart\",\"version\":\"0.1.0\",\"description\":\"A Helm chart for Kubernetes\\n" +
				"an 'application' or a 'library' chart.\",\"apiVersion\":\"v2\",\"appVersion\":\"1.16.0\",\"type\":" +
				"\"application\"}"))
		case r.URL.Path == "/v2/testrepo/supposedlysafechart/blobs/sha256:ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb":
			w.Header().Set("Content-Type", ChartLayerMediaType)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("b"))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))

	u, _ := url.Parse(s.URL)
	return "localhost:" + u.Port()
}

func initFakeRegistryTestServer() string {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/testrepo/image-index/manifests/0.1.0":
			w.Header().Set("Content-Type", ocispec.MediaTypeImageIndex)
			w.Write([]byte(`{
  "schemaVersion": 2,
  "mediaType": "application/vnd.oci.image.index.v1+json",
  "manifests": [
    {
      "mediaType": "application/vnd.oci.image.manifest.v1+json",
      "digest": "sha256:2771e37a12b7bcb2902456ecf3f29bf9ee11ec348e66e8eb322d9780ad7fc2df",
      "size": 1035,
      "platform": {
        "architecture": "amd64",
        "os": "linux"
      },
      "annotations": {
        "com.docker.official-images.bashbrew.arch": "amd64",
        "org.opencontainers.image.base.name": "scratch",
        "org.opencontainers.image.created": "2025-08-13T22:16:57Z",
        "org.opencontainers.image.revision": "6930d60e10e81283a57be3ee3a2b5ca328a40304",
        "org.opencontainers.image.source": "https://github.com/docker-library/hello-world.git#6930d60e10e81283a57be3ee3a2b5ca328a40304:amd64/hello-world",
        "org.opencontainers.image.url": "https://hub.docker.com/_/hello-world",
        "org.opencontainers.image.version": "linux"
      }
    },
    {
      "mediaType": "application/vnd.oci.image.manifest.v1+json",
      "digest": "sha256:6b75187531c5e9b6a85c8946d5d82e4ef3801e051fbff338f382f3edfa60e3d2",
      "size": 566,
      "platform": {
        "architecture": "unknown",
        "os": "unknown"
      },
      "annotations": {
        "com.docker.official-images.bashbrew.arch": "amd64",
        "vnd.docker.reference.digest": "sha256:2771e37a12b7bcb2902456ecf3f29bf9ee11ec348e66e8eb322d9780ad7fc2df",
        "vnd.docker.reference.type": "attestation-manifest"
      }
    },
    {
      "mediaType": "application/vnd.oci.image.manifest.v1+json",
      "digest": "sha256:7fbdc47de56b45d092f8f419e8b6183adf0159d00e05574c01787231b54fe28f",
      "size": 815
    }
  ]
}`))

		case "/v2/testrepo/image-index/manifests/sha256:2771e37a12b7bcb2902456ecf3f29bf9ee11ec348e66e8eb322d9780ad7fc2df":
			w.Header().Set("Content-Type", ocispec.MediaTypeImageManifest)
			w.Write([]byte(`{
  "schemaVersion": 2,
  "mediaType": "application/vnd.oci.image.manifest.v1+json",
  "config": {
    "mediaType": "application/vnd.oci.image.config.v1+json",
    "digest": "sha256:1b44b5a3e06a9aae883e7bf25e45c100be0bb81a0e01b32de604f3ac44711634",
    "size": 547
  },
  "layers": [
    {
      "mediaType": "application/vnd.oci.image.layer.v1.tar+gzip",
      "digest": "sha256:17eec7bbc9d79fa397ac95c7283ecd04d1fe6978516932a3db110c6206430809",
      "size": 2380
    }
  ],
  "annotations": {
    "com.docker.official-images.bashbrew.arch": "amd64",
    "org.opencontainers.image.base.name": "scratch",
    "org.opencontainers.image.created": "2025-08-08T19:05:17Z",
    "org.opencontainers.image.revision": "6930d60e10e81283a57be3ee3a2b5ca328a40304",
    "org.opencontainers.image.source": "https://github.com/docker-library/hello-world.git#6930d60e10e81283a57be3ee3a2b5ca328a40304:amd64/hello-world",
    "org.opencontainers.image.url": "https://hub.docker.com/_/hello-world",
    "org.opencontainers.image.version": "linux"
  }
}`))

		case "/v2/testrepo/image-index/manifests/sha256:6b75187531c5e9b6a85c8946d5d82e4ef3801e051fbff338f382f3edfa60e3d2":
			w.Header().Set("Content-Type", ocispec.MediaTypeImageManifest)
			w.Write([]byte(`{
  "schemaVersion": 2,
  "mediaType": "application/vnd.oci.image.manifest.v1+json",
  "config": {
    "mediaType": "application/vnd.oci.image.config.v1+json",
    "digest": "sha256:ec4b6233950725be4c816667d1eb2782ad59dc65b12f7ac53f1ffa0ad5b95b5b",
    "size": 167
  },
  "layers": [
    {
      "mediaType": "application/vnd.in-toto+json",
      "digest": "sha256:ea52d2000f90ad63267302cba134025ee586b07a63c47aa9467471a395aee6c2",
      "size": 4822,
      "annotations": {
        "in-toto.io/predicate-type": "https://slsa.dev/provenance/v0.2"
      }
    }
  ]
}`))

		case "/v2/testrepo/image-index/manifests/sha256:7fbdc47de56b45d092f8f419e8b6183adf0159d00e05574c01787231b54fe28f":
			w.Header().Set("Content-Type", ocispec.MediaTypeImageManifest)
			w.Write([]byte(`{
  "schemaVersion": 2,
  "config": {
    "mediaType": "application/vnd.cncf.helm.config.v1+json",
    "digest": "sha256:24de43e4a9f5ed9427479f27dd7bab9d158227abe593302a6f54d1e13a903ac3",
    "size": 112
  },
  "layers": [
    {
      "mediaType": "application/vnd.cncf.helm.chart.provenance.v1.prov",
      "digest": "sha256:b0a02b7412f78ae93324d48df8fcc316d8482e5ad7827b5b238657a29a22f256",
      "size": 695
    },
    {
      "mediaType": "application/vnd.cncf.helm.chart.content.v1.tar+gzip",
      "digest": "sha256:e5ef611620fb97704d8751c16bab17fedb68883bfb0edc76f78a70e9173f9b55",
      "size": 973
    }
  ],
  "annotations": {
    "org.opencontainers.image.description": "A Helm chart for Kubernetes",
    "org.opencontainers.image.title": "signtest",
    "org.opencontainers.image.version": "0.1.0"
  }
}`))

		case "/v2/testrepo/image-index/blobs/sha256:24de43e4a9f5ed9427479f27dd7bab9d158227abe593302a6f54d1e13a903ac3":
			w.Header().Set("Content-Type", ConfigMediaType)
			w.Write([]byte(`{
  "name":"signtest",
  "version":"0.1.0",
  "description":"A Helm chart for Kubernetes",
  "apiVersion":"v1"
}`))

		case "/v2/testrepo/image-index/blobs/sha256:b0a02b7412f78ae93324d48df8fcc316d8482e5ad7827b5b238657a29a22f256":
			data, err := os.ReadFile("../downloader/testdata/signtest-0.1.0.tgz.prov")
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				w.Write([]byte(err.Error()))
			} else {
				w.Header().Set("Content-Type", ProvLayerMediaType)
				w.Write(data)
			}

		case "/v2/testrepo/image-index/blobs/sha256:e5ef611620fb97704d8751c16bab17fedb68883bfb0edc76f78a70e9173f9b55":
			data, err := os.ReadFile("../downloader/testdata/signtest-0.1.0.tgz")
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				w.Write([]byte(err.Error()))
			} else {
				w.Header().Set("Content-Type", ChartLayerMediaType)
				w.Write(data)
			}

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	u, _ := url.Parse(s.URL)
	return "localhost:" + u.Port()
}

func testPush(suite *TestRegistry) {
	testingChartCreationTime := "1977-09-02T22:04:05Z"

	// Bad bytes
	ref := suite.DockerRegistryHost + "/testrepo/testchart:1.2.3"
	_, err := suite.RegistryClient.Push([]byte("hello"), ref, PushOptCreationTime(testingChartCreationTime))
	suite.Require().Error(err, "error pushing non-chart bytes")

	// Load a test chart
	chartData, err := os.ReadFile("../repo/v1/repotest/testdata/examplechart-0.1.0.tgz")
	suite.Require().NoError(err, "no error loading test chart")
	meta, err := extractChartMeta(chartData)
	suite.Require().NoError(err, "no error extracting chart meta")

	// non-strict ref (chart name)
	ref = fmt.Sprintf("%s/testrepo/boop:%s", suite.DockerRegistryHost, meta.Version)
	_, err = suite.RegistryClient.Push(chartData, ref, PushOptCreationTime(testingChartCreationTime))
	suite.Require().Error(err, "error pushing non-strict ref (bad basename)")

	// non-strict ref (chart name), with strict mode disabled
	_, err = suite.RegistryClient.Push(chartData, ref, PushOptStrictMode(false), PushOptCreationTime(testingChartCreationTime))
	suite.Require().NoError(err, "no error pushing non-strict ref (bad basename), with strict mode disabled")

	// non-strict ref (chart version)
	ref = fmt.Sprintf("%s/testrepo/%s:latest", suite.DockerRegistryHost, meta.Name)
	_, err = suite.RegistryClient.Push(chartData, ref, PushOptCreationTime(testingChartCreationTime))
	suite.Require().Error(err, "error pushing non-strict ref (bad tag)")

	// non-strict ref (chart version), with strict mode disabled
	_, err = suite.RegistryClient.Push(chartData, ref, PushOptStrictMode(false), PushOptCreationTime(testingChartCreationTime))
	suite.Require().NoError(err, "no error pushing non-strict ref (bad tag), with strict mode disabled")

	// basic push, good ref
	chartData, err = os.ReadFile("../downloader/testdata/local-subchart-0.1.0.tgz")
	suite.Require().NoError(err, "no error loading test chart")
	meta, err = extractChartMeta(chartData)
	suite.Require().NoError(err, "no error extracting chart meta")
	ref = fmt.Sprintf("%s/testrepo/%s:%s", suite.DockerRegistryHost, meta.Name, meta.Version)
	_, err = suite.RegistryClient.Push(chartData, ref, PushOptCreationTime(testingChartCreationTime))
	suite.Require().NoError(err, "no error pushing good ref")

	_, err = suite.RegistryClient.Pull(ref)
	suite.Require().NoError(err, "no error pulling a simple chart")

	// Load another test chart
	chartData, err = os.ReadFile("../downloader/testdata/signtest-0.1.0.tgz")
	suite.Require().NoError(err, "no error loading test chart")
	meta, err = extractChartMeta(chartData)
	suite.Require().NoError(err, "no error extracting chart meta")

	// Load prov file
	provData, err := os.ReadFile("../downloader/testdata/signtest-0.1.0.tgz.prov")
	suite.Require().NoError(err, "no error loading test prov")

	// push with prov
	ref = fmt.Sprintf("%s/testrepo/%s:%s", suite.DockerRegistryHost, meta.Name, meta.Version)
	result, err := suite.RegistryClient.Push(chartData, ref, PushOptProvData(provData), PushOptCreationTime(testingChartCreationTime))
	suite.Require().NoError(err, "no error pushing good ref with prov")

	_, err = suite.RegistryClient.Pull(ref, PullOptWithProv(true))
	suite.Require().NoError(err, "no error pulling a simple chart")

	// Validate the output
	// Note: these digests/sizes etc may change if the test chart/prov files are modified,
	// or if the format of the OCI manifest changes
	suite.Equal(ref, result.Ref)
	suite.Equal(meta.Name, result.Chart.Meta.Name)
	suite.Equal(meta.Version, result.Chart.Meta.Version)
	suite.Equal(int64(742), result.Manifest.Size)
	suite.Equal(int64(99), result.Config.Size)
	suite.Equal(int64(973), result.Chart.Size)
	suite.Equal(int64(695), result.Prov.Size)
	suite.Equal(
		"sha256:fbbade96da6050f68f94f122881e3b80051a18f13ab5f4081868dd494538f5c2",
		result.Manifest.Digest)
	suite.Equal(
		"sha256:8d17cb6bf6ccd8c29aace9a658495cbd5e2e87fc267876e86117c7db681c9580",
		result.Config.Digest)
	suite.Equal(
		"sha256:e5ef611620fb97704d8751c16bab17fedb68883bfb0edc76f78a70e9173f9b55",
		result.Chart.Digest)
	suite.Equal(
		"sha256:b0a02b7412f78ae93324d48df8fcc316d8482e5ad7827b5b238657a29a22f256",
		result.Prov.Digest)
}

func testPull(suite *TestRegistry) {
	// bad/missing ref
	ref := suite.DockerRegistryHost + "/testrepo/no-existy:1.2.3"
	_, err := suite.RegistryClient.Pull(ref)
	suite.Require().Error(err, "error on bad/missing ref")

	// Load test chart (to build ref pushed in previous test)
	chartData, err := os.ReadFile("../downloader/testdata/local-subchart-0.1.0.tgz")
	suite.Require().NoError(err, "no error loading test chart")
	meta, err := extractChartMeta(chartData)
	suite.Require().NoError(err, "no error extracting chart meta")
	ref = fmt.Sprintf("%s/testrepo/%s:%s", suite.DockerRegistryHost, meta.Name, meta.Version)

	// Simple pull, chart only
	_, err = suite.RegistryClient.Pull(ref)
	suite.Require().NoError(err, "no error pulling a simple chart")

	// Simple pull with prov (no prov uploaded)
	_, err = suite.RegistryClient.Pull(ref, PullOptWithProv(true))
	suite.Require().Error(err, "error pulling a chart with prov when no prov exists")

	// Simple pull with prov, ignoring missing prov
	_, err = suite.RegistryClient.Pull(ref,
		PullOptWithProv(true),
		PullOptIgnoreMissingProv(true))
	suite.Require().NoError(err,
		"no error pulling a chart with prov when no prov exists, ignoring missing")

	// Load test chart (to build ref pushed in previous test)
	chartData, err = os.ReadFile("../downloader/testdata/signtest-0.1.0.tgz")
	suite.Require().NoError(err, "no error loading test chart")
	meta, err = extractChartMeta(chartData)
	suite.Require().NoError(err, "no error extracting chart meta")
	ref = fmt.Sprintf("%s/testrepo/%s:%s", suite.DockerRegistryHost, meta.Name, meta.Version)

	// Load prov file
	provData, err := os.ReadFile("../downloader/testdata/signtest-0.1.0.tgz.prov")
	suite.Require().NoError(err, "no error loading test prov")

	// no chart and no prov causes error
	_, err = suite.RegistryClient.Pull(ref,
		PullOptWithChart(false),
		PullOptWithProv(false))
	suite.Require().Error(err, "error on both no chart and no prov")

	// full pull with chart and prov
	result, err := suite.RegistryClient.Pull(ref, PullOptWithProv(true))
	suite.Require().NoError(err, "no error pulling a chart with prov")

	// Validate the output
	// Note: these digests/sizes etc may change if the test chart/prov files are modified,
	// or if the format of the OCI manifest changes
	suite.Equal(ref, result.Ref)
	suite.Equal(meta.Name, result.Chart.Meta.Name)
	suite.Equal(meta.Version, result.Chart.Meta.Version)
	suite.Equal(int64(742), result.Manifest.Size)
	suite.Equal(int64(99), result.Config.Size)
	suite.Equal(int64(973), result.Chart.Size)
	suite.Equal(int64(695), result.Prov.Size)
	suite.Equal(
		"sha256:fbbade96da6050f68f94f122881e3b80051a18f13ab5f4081868dd494538f5c2",
		result.Manifest.Digest)
	suite.Equal(
		"sha256:8d17cb6bf6ccd8c29aace9a658495cbd5e2e87fc267876e86117c7db681c9580",
		result.Config.Digest)
	suite.Equal(
		"sha256:e5ef611620fb97704d8751c16bab17fedb68883bfb0edc76f78a70e9173f9b55",
		result.Chart.Digest)
	suite.Equal(
		"sha256:b0a02b7412f78ae93324d48df8fcc316d8482e5ad7827b5b238657a29a22f256",
		result.Prov.Digest)
	suite.JSONEq("{\"schemaVersion\":2,\"config\":{\"mediaType\":\"application/vnd.cncf.helm.config.v1+json\",\"digest\":\"sha256:8d17cb6bf6ccd8c29aace9a658495cbd5e2e87fc267876e86117c7db681c9580\",\"size\":99},\"layers\":[{\"mediaType\":\"application/vnd.cncf.helm.chart.provenance.v1.prov\",\"digest\":\"sha256:b0a02b7412f78ae93324d48df8fcc316d8482e5ad7827b5b238657a29a22f256\",\"size\":695},{\"mediaType\":\"application/vnd.cncf.helm.chart.content.v1.tar+gzip\",\"digest\":\"sha256:e5ef611620fb97704d8751c16bab17fedb68883bfb0edc76f78a70e9173f9b55\",\"size\":973}],\"annotations\":{\"org.opencontainers.image.created\":\"1977-09-02T22:04:05Z\",\"org.opencontainers.image.description\":\"A Helm chart for Kubernetes\",\"org.opencontainers.image.title\":\"signtest\",\"org.opencontainers.image.version\":\"0.1.0\"}}",
		string(result.Manifest.Data))
	suite.JSONEq("{\"name\":\"signtest\",\"version\":\"0.1.0\",\"description\":\"A Helm chart for Kubernetes\",\"apiVersion\":\"v1\"}",
		string(result.Config.Data))
	suite.Equal(chartData, result.Chart.Data)
	suite.Equal(provData, result.Prov.Data)
}

func testTags(suite *TestRegistry) {
	// Load test chart (to build ref pushed in previous test)
	chartData, err := os.ReadFile("../downloader/testdata/local-subchart-0.1.0.tgz")
	suite.Require().NoError(err, "no error loading test chart")
	meta, err := extractChartMeta(chartData)
	suite.Require().NoError(err, "no error extracting chart meta")
	ref := fmt.Sprintf("%s/testrepo/%s", suite.DockerRegistryHost, meta.Name)

	// Query for tags and validate length
	tags, err := suite.RegistryClient.Tags(ref)
	suite.Require().NoError(err, "no error retrieving tags")
	suite.Len(tags, 1)
}

// testArtifactBlob is a blob of an artifact that pushTestManifest pushes to
// the test registry.
type testArtifactBlob struct {
	mediaType   string
	data        []byte
	annotations map[string]string
}

// testDescriptors returns the descriptors of blobs.
func testDescriptors(blobs ...testArtifactBlob) []ocispec.Descriptor {
	descriptors := make([]ocispec.Descriptor, 0, len(blobs))
	for _, blob := range blobs {
		descriptor := content.NewDescriptorFromBytes(blob.mediaType, blob.data)
		descriptor.Annotations = blob.annotations
		descriptors = append(descriptors, descriptor)
	}
	return descriptors
}

// testRepository returns the oras repository named by ref in the test registry,
// with the requests of the suite's client. Tests may use oras directly; the
// code they test may not expose it.
func (suite *TestRegistry) testRepository(ref string) *remote.Repository {
	suite.T().Helper()

	parsed, err := newReference(ref)
	suite.Require().NoError(err, "no error parsing the reference")
	repository, err := remote.NewRepository(parsed.Registry + "/" + parsed.Repository)
	suite.Require().NoError(err, "no error creating the repository client")
	repository.PlainHTTP = suite.RegistryClient.plainHTTP
	repository.Client = suite.RegistryClient.authorizer
	return repository
}

// pushTestManifest pushes manifest, and the blobs it refers to, to the test
// registry under ref, without going through the code under test.
func (suite *TestRegistry) pushTestManifest(ref string, manifest ocispec.Manifest, blobs ...testArtifactBlob) {
	suite.T().Helper()

	ctx := suite.T().Context()
	repository := suite.testRepository(ref)
	for _, blob := range blobs {
		descriptor := content.NewDescriptorFromBytes(blob.mediaType, blob.data)
		descriptor.Annotations = blob.annotations
		suite.Require().NoError(repository.Push(ctx, descriptor, bytes.NewReader(blob.data)), "no error pushing a blob")
	}
	// The config of every test manifest is the empty JSON blob.
	suite.Require().NoError(repository.Push(ctx, manifest.Config, bytes.NewReader(ocispec.DescriptorEmptyJSON.Data)), "no error pushing the config blob")

	manifestData, err := json.Marshal(manifest)
	suite.Require().NoError(err, "no error marshalling the manifest")
	descriptor := content.NewDescriptorFromBytes(ocispec.MediaTypeImageManifest, manifestData)
	parsed, err := newReference(ref)
	suite.Require().NoError(err, "no error parsing the reference")
	suite.Require().NoError(repository.PushReference(ctx, descriptor, bytes.NewReader(manifestData), parsed.Tag), "no error pushing the manifest")
}

// fetchTestManifest fetches the raw manifest stored under ref in the test
// registry, without going through the code under test.
func (suite *TestRegistry) fetchTestManifest(ref string) (ocispec.Descriptor, ocispec.Manifest) {
	suite.T().Helper()

	ctx := suite.T().Context()
	repository := suite.testRepository(ref)
	parsed, err := newReference(ref)
	suite.Require().NoError(err, "no error parsing the reference")
	descriptor, reader, err := repository.FetchReference(ctx, parsed.Tag)
	suite.Require().NoError(err, "no error fetching the manifest")
	defer reader.Close()

	manifestData, err := content.ReadAll(reader, descriptor)
	suite.Require().NoError(err, "no error reading the manifest")
	var manifest ocispec.Manifest
	suite.Require().NoError(json.Unmarshal(manifestData, &manifest), "no error parsing the manifest")
	return descriptor, manifest
}

// fetchTestBlob fetches the blob desc of the repository named by ref from the
// test registry.
func (suite *TestRegistry) fetchTestBlob(ref string, desc ocispec.Descriptor) []byte {
	suite.T().Helper()

	ctx := suite.T().Context()
	repository := suite.testRepository(ref)
	reader, err := repository.Fetch(ctx, desc)
	suite.Require().NoError(err, "no error fetching the blob")
	defer reader.Close()

	blob, err := content.ReadAll(reader, desc)
	suite.Require().NoError(err, "no error reading the blob")
	return blob
}

func testPushRepositoryIndex(suite *TestRegistry) {
	indexData, err := os.ReadFile("testdata/repository-index.yaml")
	suite.Require().NoError(err, "no error loading the test index")
	created := "2026-12-09T00:00:00Z"
	host := suite.DockerRegistryHost
	ref := host + "/testrepo/index:latest"

	// A digest is fixed by the content, so it is not a push target.
	_, err = suite.RegistryClient.PushRepositoryIndex(indexData, "oci://"+host+"/testrepo/index@"+testRepositoryIndexDigest)
	suite.Require().ErrorContains(err, "cannot push a repository index to a digest reference")

	result, err := suite.RegistryClient.PushRepositoryIndex(indexData, "oci://"+ref, PushRepositoryIndexOptCreationTime(created))
	suite.Require().NoError(err, "no error pushing the repository index")
	suite.Equal(ref, result.Ref)

	// The manifest has the shape HIP-9999, section 1, asks for.
	descriptor, manifest := suite.fetchTestManifest(ref)
	suite.Equal(2, manifest.SchemaVersion)
	suite.Equal(ocispec.MediaTypeImageManifest, manifest.MediaType)
	suite.Equal(RepositoryIndexArtifactType, manifest.ArtifactType)
	suite.Equal(ocispec.DescriptorEmptyJSON.MediaType, manifest.Config.MediaType)
	suite.Equal(ocispec.DescriptorEmptyJSON.Digest, manifest.Config.Digest)
	suite.Equal(ocispec.DescriptorEmptyJSON.Size, manifest.Config.Size)
	suite.Require().Len(manifest.Layers, 1, "layers of the manifest")
	layer := manifest.Layers[0]
	suite.Equal(RepositoryIndexGzipLayerMediaType, layer.MediaType)
	suite.Equal("index.yaml.gz", layer.Annotations[ocispec.AnnotationTitle])
	suite.Equal(created, manifest.Annotations[ocispec.AnnotationCreated])
	suite.Equal(descriptor.Digest.String(), result.ManifestDigest)

	// The layer is the index, gzip-compressed.
	blob := suite.fetchTestBlob(ref, layer)
	suite.Len(blob, int(layer.Size))
	reader, err := gzip.NewReader(bytes.NewReader(blob))
	suite.Require().NoError(err, "no error opening the compressed index")
	uncompressed, err := io.ReadAll(reader)
	suite.Require().NoError(err, "no error decompressing the index")
	suite.Equal(indexData, uncompressed)

	// The same index, pushed again with the same creation time, has the same manifest digest.
	again, err := suite.RegistryClient.PushRepositoryIndex(indexData, host+"/testrepo/index:again", PushRepositoryIndexOptCreationTime(created))
	suite.Require().NoError(err, "no error pushing the repository index again")
	suite.Equal(result.ManifestDigest, again.ManifestDigest)

	// Without a tag, the index is pushed to latest.
	untagged, err := suite.RegistryClient.PushRepositoryIndex(indexData, host+"/testrepo/index-untagged")
	suite.Require().NoError(err, "no error pushing the repository index without a tag")
	suite.Equal(host+"/testrepo/index-untagged:latest", untagged.Ref)

	// Without a creation time, the manifest gets the current time.
	_, untaggedManifest := suite.fetchTestManifest(untagged.Ref)
	_, err = time.Parse(time.RFC3339, untaggedManifest.Annotations[ocispec.AnnotationCreated])
	suite.Require().NoError(err, "the creation time of a manifest pushed without one")
}

func testPullRepositoryIndex(suite *TestRegistry) {
	indexData, err := os.ReadFile("testdata/repository-index.yaml")
	suite.Require().NoError(err, "no error loading the test index")
	host := suite.DockerRegistryHost

	gzipLayer := testArtifactBlob{mediaType: RepositoryIndexGzipLayerMediaType, data: gzipTestBytes(suite.T(), indexData)}
	rawLayer := testArtifactBlob{mediaType: RepositoryIndexLayerMediaType, data: indexData}
	otherLayer := testArtifactBlob{mediaType: "application/octet-stream", data: []byte("not an index")}
	indexConfig := content.NewDescriptorFromBytes(RepositoryIndexArtifactType, []byte("{}"))
	indexManifest := func(artifactType string, config ocispec.Descriptor, layers ...testArtifactBlob) ocispec.Manifest {
		return ocispec.Manifest{
			SchemaVersion: 2,
			MediaType:     ocispec.MediaTypeImageManifest,
			ArtifactType:  artifactType,
			Config:        config,
			Layers:        testDescriptors(layers...),
		}
	}

	// An index pushed by Helm is pulled back unchanged.
	pushed, err := suite.RegistryClient.PushRepositoryIndex(indexData, host+"/testrepo/index:latest")
	suite.Require().NoError(err, "no error pushing the repository index")
	ref := host + "/testrepo/index:latest"

	// Manifests other tools may produce, each pushed under its own tag.
	tests := []struct {
		name     string
		tag      string
		manifest ocispec.Manifest
		blobs    []testArtifactBlob
		wantErr  string
	}{
		{
			name:     "uncompressed index.yaml layer",
			tag:      "raw",
			manifest: indexManifest(RepositoryIndexArtifactType, ocispec.DescriptorEmptyJSON, rawLayer),
			blobs:    []testArtifactBlob{rawLayer},
		},
		{
			name:     "manifest without artifactType",
			tag:      "legacy",
			manifest: indexManifest("", indexConfig, gzipLayer),
			blobs:    []testArtifactBlob{gzipLayer},
		},
		{
			name:     "layer of another media type is ignored",
			tag:      "extra-layer",
			manifest: indexManifest(RepositoryIndexArtifactType, ocispec.DescriptorEmptyJSON, gzipLayer, otherLayer),
			blobs:    []testArtifactBlob{gzipLayer, otherLayer},
		},
		{
			name:     "no index.yaml layer",
			tag:      "no-layer",
			manifest: indexManifest(RepositoryIndexArtifactType, ocispec.DescriptorEmptyJSON, otherLayer),
			blobs:    []testArtifactBlob{otherLayer},
			wantErr:  "no repository index layer",
		},
		{
			name:     "two index.yaml layers",
			tag:      "two-layers",
			manifest: indexManifest(RepositoryIndexArtifactType, ocispec.DescriptorEmptyJSON, gzipLayer, rawLayer),
			blobs:    []testArtifactBlob{gzipLayer, rawLayer},
			wantErr:  "multiple repository index layers",
		},
		{
			name:     "Helm plugin",
			tag:      "plugin",
			manifest: indexManifest(PluginArtifactType, ocispec.DescriptorEmptyJSON, otherLayer),
			blobs:    []testArtifactBlob{otherLayer},
			wantErr:  "unsupported artifact type",
		},
		{
			name:     "another artifact type, with the index type as config media type",
			tag:      "other-type",
			manifest: indexManifest("application/vnd.example.custom.v1+json", indexConfig, gzipLayer),
			blobs:    []testArtifactBlob{gzipLayer},
			wantErr:  "unsupported artifact type",
		},
	}
	for _, tt := range tests {
		ref := host + "/testrepo/index:" + tt.tag
		suite.pushTestManifest(ref, tt.manifest, tt.blobs...)

		result, err := suite.RegistryClient.PullRepositoryIndex("oci://" + ref)
		if tt.wantErr != "" {
			suite.Require().ErrorContains(err, tt.wantErr, tt.name)
			suite.Nil(result, tt.name)
			continue
		}
		suite.Require().NoError(err, "%s: no error pulling the repository index", tt.name)
		suite.Equal(indexData, result.Data, tt.name)
		suite.Equal(ref, result.Ref, tt.name)
	}

	// The index Helm pushed is pulled back unchanged.
	result, err := suite.RegistryClient.PullRepositoryIndex(ref)
	suite.Require().NoError(err, "no error pulling the repository index")
	suite.Equal(indexData, result.Data)
	suite.Equal(ref, result.Ref)
	suite.Equal(pushed.ManifestDigest, result.ManifestDigest)

	// A digest pins the manifest, whatever tag is given with it.
	wantRef := host + "/testrepo/index@" + pushed.ManifestDigest
	for _, ref := range []string{
		wantRef,
		host + "/testrepo/index:wrongtag@" + pushed.ManifestDigest,
	} {
		result, err := suite.RegistryClient.PullRepositoryIndex("oci://" + ref)
		suite.Require().NoError(err, "no error pulling the repository index %s", ref)
		suite.Equal(wantRef, result.Ref)
		suite.Equal(indexData, result.Data)
	}

	// A chart is not an index.
	chartData, err := os.ReadFile("../downloader/testdata/local-subchart-0.1.0.tgz")
	suite.Require().NoError(err, "no error loading the test chart")
	meta, err := extractChartMeta(chartData)
	suite.Require().NoError(err, "no error extracting the chart metadata")
	chartRef := fmt.Sprintf("%s/testrepo/%s:%s", host, meta.Name, meta.Version)
	_, err = suite.RegistryClient.Push(chartData, chartRef)
	suite.Require().NoError(err, "no error pushing the test chart")
	_, err = suite.RegistryClient.PullRepositoryIndex(chartRef)
	suite.Require().ErrorContains(err, "is a Helm chart, not a repository index")

	// An OCI image index is not an image manifest. The fake registry that
	// serves one speaks plain HTTP, whatever transport the suite's registry uses.
	fakeClient, err := NewClient(
		ClientOptPlainHTTP(),
		ClientOptCredentialsFile(filepath.Join(suite.WorkspaceDir, "fake-registry-credentials")),
	)
	suite.Require().NoError(err, "no error creating a client for the fake registry")
	_, err = fakeClient.PullRepositoryIndex(suite.FakeRegistryHost + "/testrepo/image-index:0.1.0")
	suite.Require().ErrorContains(err, "expected an OCI image manifest")
}
