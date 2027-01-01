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

// Package nativecredstore controls whether registry clients fall back to the
// platform's default native credential store (such as the macOS keychain)
// when a credentials file configures no credential helper.
package nativecredstore

import "sync/atomic"

var detectionDisabled atomic.Bool

// DetectionDisabled reports whether the default native credential store is
// ignored. It is false in Helm itself.
func DetectionDisabled() bool {
	return detectionDisabled.Load()
}

// DisableDetection makes registry clients ignore the default native
// credential store and returns a function that restores the previous setting.
// Tests use it so that clients built on a temporary credentials file never
// read from or write to the developer's keychain.
func DisableDetection() (restore func()) {
	previous := detectionDisabled.Swap(true)
	return func() { detectionDisabled.Store(previous) }
}
