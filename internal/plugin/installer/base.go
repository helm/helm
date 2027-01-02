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
	// installedIn is the directory an already installed plugin lives in. It
	// is a single directory, used as is: unlike PluginsDirectory, it is never
	// split, even when its name holds a path list separator
	installedIn string
}

func newBase(source string) base {
	settings := cli.New()
	return base{
		Source:           source,
		PluginsDirectory: settings.PluginsDirectory,
	}
}

// pluginsDir returns the directory where plugins should be installed. When
// HELM_PLUGINS contains a list of directories (separated by the OS path list
// separator), the first non-empty directory is the install target.
func (b *base) pluginsDir() string {
	if b.installedIn != "" {
		return b.installedIn
	}
	for _, dir := range filepath.SplitList(b.PluginsDirectory) {
		if dir != "" {
			return dir
		}
	}
	return b.PluginsDirectory
}

// Path is where the plugin will be installed.
func (b *base) Path() string {
	if b.Source == "" {
		return ""
	}
	return filepath.Join(b.pluginsDir(), filepath.Base(b.Source))
}
