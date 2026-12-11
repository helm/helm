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
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"
)

type RegistryScopeTestSuite struct {
	TestRegistry
}

func (suite *RegistryScopeTestSuite) SetupSuite() {
	// Set up a plain-HTTP registry that uses token auth. The token realm is
	// served over http (see setup), so the registry must be contacted over
	// http as well: oras refuses to send credentials to an http token realm
	// when the registry itself was reached over https.
	setup(&suite.TestRegistry, false, false, "token")
}

func (suite *RegistryScopeTestSuite) TearDownSuite() {
	teardown(&suite.TestRegistry)
	os.RemoveAll(suite.WorkspaceDir)
}

func (suite *RegistryScopeTestSuite) Test_1_Check_Push_Request_Scope() {
	requestURL := make(chan string, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Capture only the first auth request; never block the handler if the
		// client happens to retry, so the auth server always responds and the
		// push/pull flow can't deadlock waiting on us.
		select {
		case requestURL <- r.URL.String():
		default:
		}
		w.WriteHeader(http.StatusOK)
	})
	lnCfg := net.ListenConfig{}
	listener, err := lnCfg.Listen(suite.T().Context(), "tcp", suite.AuthServerHost)
	suite.Require().NoError(err, "no error creating server listener")

	ts := httptest.NewUnstartedServer(handler)
	ts.Listener = listener
	ts.Start()
	defer ts.Close()

	// basic push, good ref
	testingChartCreationTime := "1977-09-02T22:04:05Z"
	chartData, err := os.ReadFile("../downloader/testdata/local-subchart-0.1.0.tgz")
	suite.Require().NoError(err, "no error loading test chart")
	meta, err := extractChartMeta(chartData)
	suite.Require().NoError(err, "no error extracting chart meta")
	ref := fmt.Sprintf("%s/testrepo/%s:%s", suite.DockerRegistryHost, meta.Name, meta.Version)
	_, err = suite.RegistryClient.Push(chartData, ref, PushOptCreationTime(testingChartCreationTime))
	suite.Require().Error(err, "error pushing good ref because auth server doesn't give proper token")

	// check the url that authentication server received
	select {
	case urlStr := <-requestURL:
		u, err := url.Parse(urlStr)
		suite.Require().NoError(err, "no error parsing requested URL")

		suite.Equal("/auth", u.Path)
		suite.Equal("testservice", u.Query().Get("service"))
		scope := u.Query().Get("scope")
		suite.Contains(scope, "repository:testrepo/local-subchart:pull,push")
	case <-time.After(5 * time.Second):
		suite.T().Fatal("timeout waiting for auth request")
	}
}

func (suite *RegistryScopeTestSuite) Test_2_Check_Pull_Request_Scope() {
	requestURL := make(chan string, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Capture only the first auth request; never block the handler if the
		// client happens to retry, so the auth server always responds and the
		// push/pull flow can't deadlock waiting on us.
		select {
		case requestURL <- r.URL.String():
		default:
		}
		w.WriteHeader(http.StatusOK)
	})
	lnCfg := net.ListenConfig{}
	listener, err := lnCfg.Listen(suite.T().Context(), "tcp", suite.AuthServerHost)
	suite.Require().NoError(err, "no error creating server listener")

	ts := httptest.NewUnstartedServer(handler)
	ts.Listener = listener
	ts.Start()
	defer ts.Close()

	// Load test chart (to build ref pushed in previous test)
	// Simple pull, chart only
	chartData, err := os.ReadFile("../downloader/testdata/local-subchart-0.1.0.tgz")
	suite.Require().NoError(err, "no error loading test chart")
	meta, err := extractChartMeta(chartData)
	suite.Require().NoError(err, "no error extracting chart meta")
	ref := fmt.Sprintf("%s/testrepo/%s:%s", suite.DockerRegistryHost, meta.Name, meta.Version)
	_, err = suite.RegistryClient.Pull(ref)
	suite.Require().Error(err, "error pulling a simple chart because auth server doesn't give proper token")

	// check the url that authentication server received
	select {
	case urlStr := <-requestURL:
		u, err := url.Parse(urlStr)
		suite.Require().NoError(err, "no error parsing requested URL")

		suite.Equal("/auth", u.Path)
		suite.Equal("testservice", u.Query().Get("service"))
		scope := u.Query().Get("scope")
		suite.Contains(scope, "repository:testrepo/local-subchart:pull")
	case <-time.After(5 * time.Second):
		suite.T().Fatal("timeout waiting for auth request")
	}
}

// captureAuthRequest serves the token realm of the suite for the rest of the
// test and returns the URL of the first authentication request it receives.
func (suite *RegistryScopeTestSuite) captureAuthRequest() <-chan string {
	suite.T().Helper()

	requestURL := make(chan string, 1)
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Capture only the first auth request; never block the handler if the
		// client happens to retry, so the auth server always responds and the
		// push/pull flow can't deadlock waiting on us.
		select {
		case requestURL <- r.URL.String():
		default:
		}
		w.WriteHeader(http.StatusOK)
	}))
	lnCfg := net.ListenConfig{}
	listener, err := lnCfg.Listen(suite.T().Context(), "tcp", suite.AuthServerHost)
	suite.Require().NoError(err, "no error creating server listener")
	ts.Listener = listener
	ts.Start()
	suite.T().Cleanup(ts.Close)

	return requestURL
}

// requireScope returns the scope of the first authentication request, or
// fails the test when none arrives.
func (suite *RegistryScopeTestSuite) requireScope(requestURL <-chan string) string {
	suite.T().Helper()

	select {
	case urlStr := <-requestURL:
		u, err := url.Parse(urlStr)
		suite.Require().NoError(err, "no error parsing requested URL")

		suite.Equal("/auth", u.Path)
		suite.Equal("testservice", u.Query().Get("service"))
		return u.Query().Get("scope")
	case <-time.After(5 * time.Second):
		suite.T().Fatal("timeout waiting for auth request")
		return ""
	}
}

func (suite *RegistryScopeTestSuite) Test_3_Check_Push_Index_Request_Scope() {
	requestURL := suite.captureAuthRequest()

	indexData, err := os.ReadFile("testdata/repository-index.yaml")
	suite.Require().NoError(err, "no error loading the test index")
	ref := suite.DockerRegistryHost + "/testrepo/index:latest"
	_, err = suite.RegistryClient.PushRepositoryIndex(indexData, ref)
	suite.Require().Error(err, "error pushing the repository index because auth server doesn't give proper token")

	suite.Contains(suite.requireScope(requestURL), "repository:testrepo/index:pull,push")
}

func (suite *RegistryScopeTestSuite) Test_4_Check_Pull_Index_Request_Scope() {
	requestURL := suite.captureAuthRequest()

	_, err := suite.RegistryClient.PullRepositoryIndex(suite.DockerRegistryHost + "/testrepo/index:latest")
	suite.Require().Error(err, "error pulling the repository index because auth server doesn't give proper token")

	suite.Contains(suite.requireScope(requestURL), "repository:testrepo/index:pull")
}

func TestRegistryScopeTestSuite(t *testing.T) {
	suite.Run(t, new(RegistryScopeTestSuite))
}
