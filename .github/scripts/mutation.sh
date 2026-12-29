#!/usr/bin/env bash
# Runs Gremlins with every mutator the installed version has, and passes its
# arguments on. A new mutator can be off by default, so the list comes from
# the help text. An upgrade then adds the new mutations with no other change.
set -euo pipefail

# Gremlins parses the output of git diff. An external driver can hide changes.
unset GIT_EXTERNAL_DIFF

mutators=()
while read -r flag; do
  mutators+=("$flag")
done < <(gremlins unleash --help |
  sed -nE 's/^ +(--[a-z-]+)(\[=true\|false\])? +enable "[A-Z_]+" mutants.*/\1/p')
if (( ${#mutators[@]} == 0 )); then
  echo "no mutators found in 'gremlins unleash --help': update $0 for this version" >&2
  exit 1
fi
echo "Gremlins mutators: ${mutators[*]}"

exec gremlins unleash "${mutators[@]}" "$@"
