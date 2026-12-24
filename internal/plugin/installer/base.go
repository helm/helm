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
	"path/filepath"

	"helm.sh/helm/v4/pkg/cli"
)

type base struct {
	// Source is the reference to a plugin
	Source string
	// PluginsDirectory is the directory where plugins are installed
	PluginsDirectory string
}

func newBase(source string) base {
	settings := cli.New()
	return base{
		Source:           source,
		PluginsDirectory: settings.PluginsDirectory,
	}
}

// Path is where the plugin will be installed.
//
// PluginsDirectory (HELM_PLUGINS) may hold a list of directories separated by
// the OS path list separator (e.g. "/a:/b"). Plugins are loaded from every
// directory in that list, but a newly installed plugin must go into a single
// directory -- the leftmost one -- so it is discoverable on the next load.
// Using the raw, unsplit string as a path installs into a non-existent,
// unsearchable literal path such as "/a:/b/helm-secrets".
func (b *base) Path() string {
	if b.Source == "" {
		return ""
	}
	dirs := filepath.SplitList(b.PluginsDirectory)
	if len(dirs) == 0 {
		return ""
	}
	return filepath.Join(dirs[0], filepath.Base(b.Source))
}
