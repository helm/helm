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
fixture_dir=$2
checker=$(dirname "$0")/check-sdk-compatibility.sh
base="$fixture_dir/base"
head="$fixture_dir/head"

mkdir -p "$base/pkg/sample" "$head/pkg/sample"
cat > "$base/go.mod" <<'EOF'
module example.invalid/sdk

go 1.26.0
EOF
cp "$base/go.mod" "$head/go.mod"

cat > "$base/pkg/sample/sample.go" <<'EOF'
package sample

type Reader interface {
    Read() string
}
EOF
cp "$base/pkg/sample/sample.go" "$head/pkg/sample/sample.go"
cat >> "$head/pkg/sample/sample.go" <<'EOF'

func Added() {}
EOF

# An added export must pass.
bash "$checker" "$apidiff" "$base" "$head" example.invalid/sdk/pkg "$fixture_dir"

# An existing interface must remain implementable by downstream programs.
cat > "$head/pkg/sample/sample.go" <<'EOF'
package sample

type Reader interface {
    Read() string
    Close() error
}
EOF
status=0
output=$(bash "$checker" "$apidiff" "$base" "$head" example.invalid/sdk/pkg "$fixture_dir") || status=$?
if [[ "$status" != 1 || "$output" != *Reader.Close* ]]; then
    printf 'Expected an incompatible interface change, got exit %s\n%s\n' "$status" "$output" >&2
    exit 1
fi

# A broken package must fail separately from a compatibility violation.
echo 'func Invalid(' >> "$head/pkg/sample/sample.go"
status=0
bash "$checker" "$apidiff" "$base" "$head" example.invalid/sdk/pkg "$fixture_dir" || status=$?
if [[ "$status" != 2 ]]; then
    printf 'Expected a snapshot failure, got exit %s\n' "$status" >&2
    exit 1
fi

echo "SDK compatibility checker tests passed."
