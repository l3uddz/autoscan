#!/usr/bin/env bash
set -euo pipefail

export RAPID_CHECKS=${RAPID_CHECKS:-1000}
if [[ ! $RAPID_CHECKS =~ ^[1-9][0-9]*$ ]]; then
  echo "RAPID_CHECKS must be a positive integer" >&2
  exit 1
fi

# Go succeeds when a filter selects no tests. Require a completed Rapid run
# in each package, including new packages and tests that exit early.
go test -count=1 -json -run '^TestRapid' ./... |
  jq -ersj --arg checks "$RAPID_CHECKS" '
    if any(.[]; .Action == "fail" or .Action == "build-fail") then
      .[].Output // empty
    else
      map(select(.Package)) | group_by(.Package)[] |
      .[0].Package as $pkg |
      [.[] | select(.Action == "run") | .Test] as $tests |
      [.[] | select((.Output // "") | contains("[rapid] OK, passed \($checks) tests ")) | .Test] as $ran |
      if ($tests | length) == 0 then error("\($pkg) has no TestRapid properties")
      elif any(.[]; .Action == "skip") then error("\($pkg) skipped a Rapid property")
      elif ($tests - $ran | length) > 0 then error("\($pkg) incomplete properties: \($tests - $ran)")
      else "\($pkg) passed \($checks) cases each for \($tests | join(", "))\n"
      end
    end'
