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
	"net/url"
	"os"
	"testing"

	"github.com/stretchr/testify/suite"
	"oras.land/oras-go/v2/content"

	chart "helm.sh/helm/v4/pkg/chart/v2"
	chartutil "helm.sh/helm/v4/pkg/chart/v2/util"
)

type HTTPRegistryClientTestSuite struct {
	TestRegistry
}

func (suite *HTTPRegistryClientTestSuite) SetupSuite() {
	// init test client
	setup(&suite.TestRegistry, false, false, "htpasswd")
}

func (suite *HTTPRegistryClientTestSuite) TearDownSuite() {
	teardown(&suite.TestRegistry)
	_ = os.RemoveAll(suite.WorkspaceDir)
}

func (suite *HTTPRegistryClientTestSuite) Test_0_Login() {
	suite.Require().Error(suite.RegistryClient.Login(suite.DockerRegistryHost,
		LoginOptBasicAuth("badverybad", "ohsobad"),
		LoginOptPlainText(true)), "error logging into registry with bad credentials")

	suite.Require().NoError(suite.RegistryClient.Login(suite.DockerRegistryHost,
		LoginOptBasicAuth(testUsername, testPassword),
		LoginOptPlainText(true)), "no error logging into registry with good credentials")
}

func (suite *HTTPRegistryClientTestSuite) Test_1_Push() {
	testPush(&suite.TestRegistry)
}

func (suite *HTTPRegistryClientTestSuite) Test_2_Pull() {
	testPull(&suite.TestRegistry)
}

func (suite *HTTPRegistryClientTestSuite) Test_3_Tags() {
	testTags(&suite.TestRegistry)
}

func (suite *HTTPRegistryClientTestSuite) Test_4_ManInTheMiddle() {
	ref := suite.CompromisedRegistryHost + "/testrepo/supposedlysafechart:9.9.9"

	// returns content that does not match the expected digest
	_, err := suite.RegistryClient.Pull(ref)
	suite.Require().Error(err)
	suite.ErrorIs(err, content.ErrMismatchedDigest)
}

func (suite *HTTPRegistryClientTestSuite) Test_5_ImageIndex() {
	ref := suite.FakeRegistryHost + "/testrepo/image-index:0.1.0"

	_, err := suite.RegistryClient.Pull(ref)
	suite.Require().NoError(err)
}

// A chart whose version carries build metadata is pushed under a tag with "+"
// replaced by "_", and pulling it back by that tag has to resolve.
func (suite *HTTPRegistryClientTestSuite) Test_6_PushPullBuildMetadata() {
	ch := &chart.Chart{
		Metadata: &chart.Metadata{
			APIVersion: chart.APIVersionV2,
			Name:       "buildmeta",
			Version:    "0.1.0+meta",
		},
	}
	path, err := chartutil.Save(ch, suite.WorkspaceDir)
	suite.Require().NoError(err, "no error saving a chart with build metadata")
	data, err := os.ReadFile(path)
	suite.Require().NoError(err, "no error reading the saved chart")

	ref := fmt.Sprintf("%s/testrepo/buildmeta", suite.DockerRegistryHost)
	_, err = suite.RegistryClient.Push(data, ref+":0.1.0+meta")
	suite.Require().NoError(err, "no error pushing a chart with build metadata")

	_, err = suite.RegistryClient.Pull(ref + ":0.1.0_meta")
	suite.Require().NoError(err, "no error pulling a chart with build metadata by its tag")

	// helm pull --version 0.1.0+meta hands the semver spelling to
	// ValidateReference while the reference carries the tag spelling.
	tagged := "oci://" + ref + ":0.1.0_meta"
	u, err := url.Parse(tagged)
	suite.Require().NoError(err)
	_, gotURL, err := suite.RegistryClient.ValidateReference(tagged, "0.1.0+meta", u)
	suite.Require().NoError(err, "no error validating a build metadata version against the tag")
	suite.Equal("testrepo/buildmeta:0.1.0_meta", gotURL.Path)
}

func TestHTTPRegistryClientTestSuite(t *testing.T) {
	suite.Run(t, new(HTTPRegistryClientTestSuite))
}
