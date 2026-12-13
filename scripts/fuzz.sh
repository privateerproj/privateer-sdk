#!/usr/bin/env bash
# Run every Go fuzz target in the module, one after another, each for
# FUZZTIME (default 30s). Targets are discovered with `go test -list`, so a
# new Fuzz function is picked up without editing this script.
#
# Usage: scripts/fuzz.sh [package pattern]   (default ./...)
# Env:   FUZZTIME  how long to fuzz each target, e.g. 10s, 5m, 1000x
#        FUZZ      only run targets whose name matches this regular expression
set -euo pipefail

fuzztime="${FUZZTIME:-30s}"
filter="${FUZZ:-.}"
pattern="${1:-./...}"

failed=()
ran=0
while read -r pkg dir; do
  # A package whose tests do not build stops the script here (set -e), rather
  # than being skipped as if it had no targets.
  list=$(cd "$dir" && go test -list '^Fuzz' .)
  targets=$(grep '^Fuzz' <<<"$list" || true)
  for target in $targets; do
    if ! grep -Eq -- "$filter" <<<"$target"; then
      continue
    fi
    ran=$((ran + 1))
    echo "==> $pkg $target ($fuzztime)"
    if ! go test "$pkg" -run '^$' -fuzz "^${target}\$" -fuzztime "$fuzztime"; then
      failed+=("$pkg $target")
    fi
  done
done < <(go list -f '{{.ImportPath}} {{.Dir}}' "$pattern")

if [ "$ran" -eq 0 ]; then
  echo "no fuzz targets matched FUZZ=$filter in $pattern" >&2
  exit 1
fi
if [ "${#failed[@]}" -gt 0 ]; then
  echo "fuzz targets that failed (inputs saved under testdata/fuzz/):" >&2
  printf '  %s\n' "${failed[@]}" >&2
  exit 1
fi
echo "all $ran fuzz targets passed"
