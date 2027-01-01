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
	"context"
	"strings"

	"github.com/oras-project/oras-go/v3/registry/remote"
	"github.com/oras-project/oras-go/v3/registry/remote/credentials"
	"github.com/oras-project/oras-go/v3/registry/remote/properties"
)

// sourceOrderGetter resolves a credential from each store in turn, walking
// every namespace of one store before trying the next.
//
// credentials.NewStoreWithFallbacks asks every store for one key before moving
// to the parent key. Helm's credentials file matches keys exactly, while
// containers auth.json also matches parent namespaces, so a lookup for
// "host/team/chart" would return auth.json's "host" entry before Helm's own
// "host" login was consulted. Resolving each store's whole namespace chain
// first keeps Helm's credentials ahead of the containers config.
type sourceOrderGetter []credentials.Getter

var _ credentials.NamespaceMatcher = sourceOrderGetter(nil)

// Get returns the first non-empty credential found by walking each store's
// namespace chain in order.
func (s sourceOrderGetter) Get(ctx context.Context, serverAddress string) (credentials.Credential, error) {
	// A server address such as Docker Hub's "https://index.docker.io/v1/" is a
	// store key rather than a host and path, so it is looked up as is.
	if strings.Contains(serverAddress, "://") {
		for _, store := range s {
			cred, err := store.Get(ctx, serverAddress)
			if err != nil || cred != credentials.EmptyCredential {
				return cred, err
			}
		}
		return credentials.EmptyCredential, nil
	}

	host, path, _ := strings.Cut(serverAddress, "/")
	resource := properties.Resource{Registry: host, Path: path}
	for _, store := range s {
		cred, err := remote.NewCredentialFunc(store)(ctx, resource)
		if err != nil || cred != credentials.EmptyCredential {
			return cred, err
		}
	}
	return credentials.EmptyCredential, nil
}

// MatchesNamespace reports that Get walks namespaces itself, so
// remote.NewCredentialFunc passes it the full key once instead of walking the
// parent keys across all stores at the same time.
func (s sourceOrderGetter) MatchesNamespace(string) bool {
	return true
}

// staticGetter returns the same credential for every server address.
type staticGetter struct {
	cred credentials.Credential
}

// Get returns the credential, whatever the server address.
func (g staticGetter) Get(context.Context, string) (credentials.Credential, error) {
	return g.cred, nil
}
