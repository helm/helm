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
)

// IsolatedRegistryCredentials points the Docker and containers credential
// configuration at an empty temporary home directory for the whole test
// binary, so registry clients built by tests never read the developer's
// ~/.docker/config.json or containers auth.json, nor the credential helpers
// (such as the macOS keychain) those files name.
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
		"DOCKER_CONFIG":   dir + string(os.PathSeparator) + ".docker",
		"XDG_CONFIG_HOME": dir + string(os.PathSeparator) + ".config",
		// containers auth.json lives under $XDG_RUNTIME_DIR on Linux.
		"XDG_RUNTIME_DIR": "",
	}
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
