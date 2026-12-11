#!/usr/bin/env bash

# Copyright The Helm Authors.
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# Test environment for the HIP-9999 work on this machine. The reasons and the
# evidence are in plan/baseline.md, "Test environment for this sandbox".
#
# Usage:
#   plan/testenv.sh <command> [args...]
#   plan/testenv.sh make test
#   plan/testenv.sh go test ./pkg/repo/v1/ -run TestResolveReferenceURL
#   plan/testenv.sh --env        # print the two values it would set
#
# It runs the command with exactly two changes to the environment:
#
# 1. PATH. On macOS the registry client stores credentials in the keychain
#    whenever a docker-credential-osxkeychain helper is on PATH (oras-go,
#    getDefaultHelperSuffix). Without one it uses the config.json the tests
#    provide, as on Linux CI. The sandbox denies the keychain, so every PATH
#    entry is kept in order, except that a directory holding a
#    docker-credential-* helper is replaced by a mirror of its symlinks
#    without them. A directory that cannot be listed is kept unless a helper
#    is reachable in it by its exact name, in which case it is dropped.
#
# 2. KUBECONFIG. A minimal kubeconfig under $HELM_TESTENV_DIR that points at
#    http://127.0.0.1:1, where nothing listens. Tests that load a kubeconfig
#    then read that file instead of ~/.kube/config.
#
# Everything else is inherited. Do not use it for commands that need the real
# environment: a manual `helm registry login`, or an e2e run with
# HELM_E2E_KUBERNETES set, which expects the real kubecontext.

set -euo pipefail

base="${HELM_TESTENV_DIR:-/tmp/helm-testenv}"

# Helpers that must not be reachable. oras-go only looks for the first one on
# macOS; the others are listed so that the check below stays honest.
helper_names="docker-credential-osxkeychain docker-credential-desktop docker-credential-pass docker-credential-secretservice docker-credential-wincred"

have_helper_by_name() {
	# Works for directories that cannot be listed: bash tests the exact path.
	local dir="$1" name
	for name in $helper_names; do
		if [ -x "$dir/$name" ]; then
			return 0
		fi
	done
	return 1
}

# mirror_of DIR prints a directory with the same entries as DIR except the
# helpers, creating or refreshing it when needed. DIR must be listable.
mirror_of() {
	local dir="$1"
	local mirror="$base/mirror/${dir//\//_}"
	local marker="$mirror/.complete"
	local entry name

	if [ -e "$marker" ] && [ -z "$(find "$dir" -maxdepth 1 -newer "$marker" -print -quit 2>/dev/null)" ]; then
		printf '%s' "$mirror"
		return
	fi
	rm -rf "$mirror"
	mkdir -p "$mirror"
	for entry in "$dir"/*; do
		[ -e "$entry" ] || [ -L "$entry" ] || continue
		name="${entry##*/}"
		case "$name" in
		docker-credential-*) continue ;;
		esac
		ln -s "$entry" "$mirror/$name"
	done
	touch "$marker"
	printf '%s' "$mirror"
}

test_path=""
# The trailing colon makes read emit the last entry; empty entries, which
# mean the current directory, are dropped.
while IFS= read -r -d ':' dir; do
	[ -n "$dir" ] || continue
	if [ ! -d "$dir" ]; then
		# Nothing can be executed from it; keep it so that PATH stays comparable.
		new="$dir"
	elif ls "$dir" >/dev/null 2>&1; then
		if ls "$dir"/docker-credential-* >/dev/null 2>&1; then
			new="$(mirror_of "$dir")"
		else
			new="$dir"
		fi
	elif have_helper_by_name "$dir"; then
		# Cannot be mirrored because it cannot be listed.
		new=""
	else
		new="$dir"
	fi
	if [ -n "$new" ]; then
		test_path="${test_path:+$test_path:}$new"
	fi
done <<<"$PATH:"

if [ -z "$test_path" ]; then
	echo "plan/testenv.sh: the resulting PATH is empty" >&2
	exit 70
fi

# Fail here rather than in the registry tests, which would report the keychain
# error of the sandbox instead.
for name in $helper_names; do
	if (PATH="$test_path"; command -v "$name" >/dev/null 2>&1); then
		echo "plan/testenv.sh: $name is still reachable; update the script" >&2
		exit 70
	fi
done

mkdir -p "$base"
kubeconfig="$base/kubeconfig"
if [ ! -s "$kubeconfig" ]; then
	cat >"$kubeconfig" <<'EOF'
apiVersion: v1
kind: Config
clusters:
  - name: baseline
    cluster:
      server: http://127.0.0.1:1
contexts:
  - name: baseline
    context:
      cluster: baseline
      user: baseline
current-context: baseline
users:
  - name: baseline
    user: {}
EOF
fi

if [ "${1:-}" = "--env" ]; then
	printf 'PATH=%s\nKUBECONFIG=%s\n' "$test_path" "$kubeconfig"
	exit 0
fi

if [ $# -eq 0 ]; then
	echo "usage: $0 <command> [args...]" >&2
	exit 64
fi

exec /usr/bin/env PATH="$test_path" KUBECONFIG="$kubeconfig" "$@"
