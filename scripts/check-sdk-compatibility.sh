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

set -euo pipefail

apidiff=$1
base=$2
head=$3
sdk=$4
snapshot_dir=$5

snapshot() {
    (
        cd "$1" || exit
        "$apidiff" -m -w "$2" "$sdk"
    )
}

# Keep comparison failures distinct from diagnostics about incompatible APIs.
if ! snapshot "$base" "$snapshot_dir/base.zip"; then
    echo "Could not build the base SDK snapshot." >&2
    exit 2
fi
if ! snapshot "$head" "$snapshot_dir/head.zip"; then
    echo "Could not build the proposed SDK snapshot." >&2
    exit 2
fi
if ! report=$("$apidiff" -m -incompatible "$snapshot_dir/base.zip" "$snapshot_dir/head.zip"); then
    echo "Could not compare SDK snapshots." >&2
    exit 2
fi
if [[ -n "$report" ]]; then
    printf '%s\n' "$report"
    echo "::error::Incompatible Go SDK changes. See https://github.com/helm/community/blob/main/hips/hip-0004.md"
    exit 1
fi
echo "No incompatible Go SDK changes detected."
