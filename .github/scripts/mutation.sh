#!/usr/bin/env bash
# Runs Gremlins with every mutator the installed version has, and passes its
# arguments on. A new mutator can be off by default, so the list comes from
# the help text. An upgrade then adds the new mutations with no other change.
set -euo pipefail

# Gremlins parses git diff without --no-ext-diff. A driver can hide the whole patch.
for arg in "$@"; do
  [[ $arg == --diff || $arg == --diff=* || $arg == -D* ]] || continue
  unset GIT_EXTERNAL_DIFF
  export GIT_CONFIG_GLOBAL=/dev/null
  if git config --get diff.external >/dev/null; then
    echo "Gremlins needs a standard Git patch. Disable diff.external or run 'mise run mutation:full'." >&2
    exit 1
  fi
  break
done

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

# Reject bare or malformed //nomutant and //norapid annotations before Gremlins
# runs, because Gremlins accepts reasonless //nomutant:<type> comments.
go run ./tools/rapiddiff -mode=directives -dir=. -gremlins=.gremlins.yaml >/dev/null

# Give the baseline and each mutant the same inputs. A killed mutant must
# not leave a Rapid failure in the checkout for future tests to replay.
export RAPID_SEED=1 RAPID_NOFAILFILE=true
exec gremlins unleash "${mutators[@]}" "$@"
