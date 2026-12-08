#!/usr/bin/env bash

# Copyright 2026 Flant JSC
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
# http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# Generates .github/README.md, the README of the GitHub mirror.
#
# GitHub shows .github/README.md in place of the root README.md, GitLab shows
# the root one. So the mirror notice appears on GitHub only, while the push
# mirror keeps the commits identical. The file is README.md with the notice on
# top and relative links made root-relative: from .github/ they would resolve
# to .github/pkg/... and break.
#
# Usage:
#   github-readme.sh          regenerate .github/README.md
#   github-readme.sh --check  fail if .github/README.md is out of date

set -euo pipefail

cd "$(dirname "$0")/../.."

generate() {
  cat <<'EOF'
> [!NOTE]
> This repository is a read-only mirror. dmt is developed in an internal repository;
> its `main` branch and release tags are mirrored here automatically.

EOF
  # pkg/x -> /pkg/x. Anchors, root-relative links and URLs stay as they are.
  sed -E 's#\]\(([^)#/:][^):]*)\)#](/\1)#g' README.md
}

case "${1:-}" in
  "")
    generate > .github/README.md
    ;;
  --check)
    if ! diff -u .github/README.md <(generate); then
      echo ".github/README.md is out of date: run bash .gitlab/scripts/github-readme.sh and commit the result" >&2
      exit 1
    fi
    ;;
  *)
    echo "usage: $0 [--check]" >&2
    exit 2
    ;;
esac
