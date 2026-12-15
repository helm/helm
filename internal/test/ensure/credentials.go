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

package ensure

import (
	"os"
	"path/filepath"

	"helm.sh/helm/v4/internal/nativecredstore"
)

// IsolatedRegistryCredentials points the Docker and containers credential
// configuration at an empty temporary home directory for the whole test
// binary, and turns off the fallback to the platform's default native
// credential store. Registry clients built by tests then never read the
// developer's ~/.docker/config.json or containers auth.json, nor read from or
// write to a credential helper such as the macOS keychain.
//
// Call it from TestMain before m.Run, and call the returned function after.
// It changes process-wide environment variables, so it cannot be scoped to a
// single test that runs in parallel with others.
func IsolatedRegistryCredentials() (restore func()) {
	dir, err := os.MkdirTemp("", "helm-test-home-")
	if err != nil {
		panic(err)
	}

	vars := map[string]string{
		"HOME":            dir,
		"USERPROFILE":     dir,
		"DOCKER_CONFIG":   filepath.Join(dir, ".docker"),
		"XDG_CONFIG_HOME": filepath.Join(dir, ".config"),
		// containers auth.json lives under $XDG_RUNTIME_DIR on Linux.
		"XDG_RUNTIME_DIR": "",
	}
	restoreDetection := nativecredstore.DisableDetection()

	saved := make(map[string]*string, len(vars))
	for name, value := range vars {
		if old, ok := os.LookupEnv(name); ok {
			saved[name] = &old
		} else {
			saved[name] = nil
		}
		if value == "" {
			_ = os.Unsetenv(name)
		} else {
			_ = os.Setenv(name, value)
		}
	}

	return func() {
		restoreDetection()
		for name, old := range saved {
			if old == nil {
				_ = os.Unsetenv(name)
			} else {
				_ = os.Setenv(name, *old)
			}
		}
		_ = os.RemoveAll(dir)
	}
}
