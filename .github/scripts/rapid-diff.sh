#!/usr/bin/env bash
# Diff-scoped Rapid property coverage and escape-hatch annotation gate.
# Verifies every added or modified executable production Go line since the
# merge base with BASE (default origin/master) is executed by at least one
# TestRapid* test, with cross-module fallback for consuming packages, while
# rejecting bare/malformed //norapid and //nomutant annotations and
# unregistered or skipped Rapid property tests.
set -euo pipefail

base="${BASE:-origin/master}"
rapid_checks="${RAPID_CHECKS:-100}"
rapid_seed="${RAPID_SEED:-1}"
gremlins_cfg=".gremlins.yaml"

while (( $# > 0 )); do
  case "$1" in
    --base)
      base="${2:?--base requires a git ref}"
      shift 2
      ;;
    --base=*)
      base="${1#--base=}"
      shift
      ;;
    --rapid-checks)
      rapid_checks="${2:?--rapid-checks requires a positive integer}"
      shift 2
      ;;
    --rapid-checks=*)
      rapid_checks="${1#--rapid-checks=}"
      shift
      ;;
    --gremlins)
      gremlins_cfg="${2:?--gremlins requires a file path}"
      shift 2
      ;;
    --gremlins=*)
      gremlins_cfg="${1#--gremlins=}"
      shift
      ;;
    *)
      echo "usage: $0 [--base <ref>] [--rapid-checks <N>] [--gremlins <path>]" >&2
      exit 1
      ;;
  esac
done

if [[ ! "$rapid_checks" =~ ^[1-9][0-9]*$ ]]; then
  echo "RAPID_CHECKS must be a positive integer, got '$rapid_checks'" >&2
  exit 1
fi

if ! GIT_CONFIG_GLOBAL=/dev/null git rev-parse --verify --quiet "${base}^{commit}" >/dev/null; then
  echo "rapid:diff: base revision '$base' not found (fetch origin/master or set BASE=<ref>)" >&2
  exit 1
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# Build the analyzer once into the temp directory so each invocation is fast
# and leaves no binary behind in the checkout.
go build -o "$tmp/rapiddiff" ./tools/rapiddiff

GIT_CONFIG_GLOBAL=/dev/null git -c core.quotepath=false diff \
  --relative --no-ext-diff --unified=0 --diff-filter=ACMR \
  --merge-base "$base" -- '*.go' > "$tmp/diff.patch"
GIT_CONFIG_GLOBAL=/dev/null git -c core.quotepath=false ls-files \
  -z --others --exclude-standard -- '*.go' > "$tmp/untracked.list"
go list -json ./... > "$tmp/packages.json"

"$tmp/rapiddiff" \
  -mode=plan \
  -dir=. \
  -gremlins="$gremlins_cfg" \
  -diff="$tmp/diff.patch" \
  -untracked="$tmp/untracked.list" \
  -packages="$tmp/packages.json" \
  -base="$base" > "$tmp/plan.json"

phase1_pkgs=()
while IFS= read -r pkg; do
  [[ -n "$pkg" ]] && phase1_pkgs+=("$pkg")
done < <(jq -r '.phase1_packages[]?' "$tmp/plan.json")

prod_coverpkg="$(jq -r '.changed_prod_packages | join(",")' "$tmp/plan.json")"

skipped_files=()
while IFS= read -r file; do
  [[ -n "$file" ]] && skipped_files+=("$file")
done < <(jq -r '.skipped_build_tag_files[]?' "$tmp/plan.json")

if (( ${#phase1_pkgs[@]} == 0 )); then
  for file in "${skipped_files[@]}"; do
    echo "rapid:diff: note: $file skipped by active GOOS/GOARCH build constraints"
  done
  echo "rapid:diff: PASS (no changed Go files require Rapid diff verification since $base)"
  exit 0
fi

# run_package_tests executes one test binary per package so coverage profiles
# stay paired with each binary's completed TestRapid* events. Startup-only
# execution from a binary with zero completed properties is never credited.
runs_file="$tmp/runs.jsonl"
: > "$runs_file"
run_seq=0
run_failed_rc=0

run_package_tests() {
  local coverpkg="$1"
  shift
  local pkg ev_file cov_file rc
  for pkg in "$@"; do
    run_seq=$((run_seq + 1))
    ev_file="$tmp/run_${run_seq}.json"
    cov_file=""
    local cmd=(go test -count=1 -json -run '^TestRapid')
    if [[ -n "$coverpkg" ]]; then
      cov_file="$tmp/run_${run_seq}.cov"
      cmd+=(-covermode=count "-coverpkg=$coverpkg" "-coverprofile=$cov_file")
    fi
    cmd+=("$pkg")

    rc=0
    RAPID_CHECKS="$rapid_checks" RAPID_SEED="$rapid_seed" RAPID_NOFAILFILE=true \
      "${cmd[@]}" > "$ev_file" || rc=$?
    if (( rc != 0 && run_failed_rc == 0 )); then
      run_failed_rc=$rc
    fi

    jq -nc --arg pkg "$pkg" --arg events "$ev_file" --arg cover "$cov_file" \
      '{package: $pkg, events: $events, cover: $cover}' >> "$runs_file"
  done
}

# Phase 1: run TestRapid* per changed package with -coverpkg across all changed
# production packages so cross-package calls inside the diff are captured.
run_package_tests "$prod_coverpkg" "${phase1_pkgs[@]}"

eval_rc=0
"$tmp/rapiddiff" \
  -mode=evaluate \
  -dir=. \
  -gremlins="$gremlins_cfg" \
  -diff="$tmp/diff.patch" \
  -untracked="$tmp/untracked.list" \
  -packages="$tmp/packages.json" \
  -runs="$runs_file" \
  -rapid-checks="$rapid_checks" \
  -fallback-out="$tmp/fallback-plan.json" \
  -base="$base" || eval_rc=$?

if (( eval_rc == 0 )); then
  if (( run_failed_rc != 0 )); then
    echo "rapid:diff: go test exited with status $run_failed_rc" >&2
    exit 1
  fi
  exit 0
fi

if (( eval_rc != 2 )); then
  exit "$eval_rc"
fi

# Phase 2: cross-module fallback for uncovered or unmeasured lines whose
# properties live in consuming packages outside Phase 1.
fallback_coverpkg="$(jq -r '.coverpkg | join(",")' "$tmp/fallback-plan.json")"
fallback_pkgs=()
while IFS= read -r pkg; do
  [[ -n "$pkg" ]] && fallback_pkgs+=("$pkg")
done < <(jq -r '.packages[]?' "$tmp/fallback-plan.json")

echo "rapid:diff: checking cross-module Rapid coverage in ${#fallback_pkgs[@]} consuming package(s)..."

run_package_tests "$fallback_coverpkg" "${fallback_pkgs[@]}"

"$tmp/rapiddiff" \
  -mode=evaluate \
  -dir=. \
  -gremlins="$gremlins_cfg" \
  -diff="$tmp/diff.patch" \
  -untracked="$tmp/untracked.list" \
  -packages="$tmp/packages.json" \
  -runs="$runs_file" \
  -rapid-checks="$rapid_checks" \
  -final \
  -base="$base"

if (( run_failed_rc != 0 )); then
  echo "rapid:diff: go test exited with status $run_failed_rc" >&2
  exit 1
fi
