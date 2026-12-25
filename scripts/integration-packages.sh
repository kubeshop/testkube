#!/usr/bin/env bash
# Print the directories of ./internal and ./pkg with a test that `-run '_Integration$'` selects.
#
# go test links a test binary for each package with test files, also when -run selects no test in it.
# The integration test runs use this list, so that they link only the binaries they need.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

# -run also selects fuzz tests and examples.
files=$(grep -rlE --include='*_test.go' '^func (Test|Fuzz|Example)[^(]*_Integration\(' ./internal ./pkg) || {
  # With an empty list, the runs would pass without these tests.
  echo "integration-packages: no _Integration test in ./internal and ./pkg" >&2
  exit 1
}

xargs -n1 dirname <<<"${files}" | sort -u
