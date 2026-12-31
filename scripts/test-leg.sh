#!/usr/bin/env bash
# Runs one ci-v2 leg of a test suite with coverage and proves the leg ran whole.
#
#   scripts/test-leg.sh unit|integration LEG
#
# The Makefile's unit-leg and integration-leg targets own the split. Writes,
# in the working directory, for SonarCloud's exactly-once proof and merge:
#   coverage-leg.out   the leg's profile, one copy of each block
#   leg-full.txt       every package of the suite
#   leg-ran.txt        the packages that reported a result here
set -euo pipefail

suite="${1:?usage: test-leg.sh unit|integration LEG}"
leg="${2:?usage: test-leg.sh unit|integration LEG}"
case "$suite" in
  unit) tags=() limits=() ;;
  # -timeout 15m is an interim safeguard for the ADR-020 rollout window;
  # revert (or hold at 15m) once schema-per-test proves stable across
  # 20 consecutive green runs (issue #404).
  integration) tags=(-tags=integration) limits=(-parallel 2 -timeout 15m) ;;
  *) echo "test-leg: unknown suite '$suite'" >&2; exit 2 ;;
esac

# The leg target fails closed; the Makefile lists the cases. -e leaves package
# load errors to go test's per-package report.
make -s --no-print-directory "$suite-leg" LEG="$leg" > leg.txt
mapfile -t pkgs < leg.txt
go list -e "${tags[@]}" ./... | LC_ALL=C sort > leg-full.txt

go test -race "${limits[@]}" "${tags[@]}" -covermode=atomic -coverpkg=./... \
  -coverprofile=coverage-leg.raw "${pkgs[@]}" | tee go-test.log

# Each package of the leg reports once: `ok`, `?` (no test files), or a tab-led
# coverage-only line (no tests, under -coverpkg).
awk -F'\t' '$1 ~ /^(ok|\?) *$/ || ($1 == "" && $3 == "" && $4 ~ /^coverage:/) { print $2 }' go-test.log \
  | LC_ALL=C sort > leg-ran.txt
if ! LC_ALL=C sort leg.txt | cmp -s - leg-ran.txt; then
  echo "::error::the packages that reported a result differ from $suite leg $leg's list"
  diff <(LC_ALL=C sort leg.txt) leg-ran.txt || true
  exit 1
fi

# -coverpkg writes every block once per test binary; collapse the copies. The
# deduped profile must give go test's own -func report and block set (the block
# set catches a change -func's 0.1% rounding hides).
awk -f scripts/cover-dedup.awk coverage-leg.raw > coverage-leg.out
go tool cover -func=coverage-leg.raw > cover-func-raw.txt
go tool cover -func=coverage-leg.out > cover-func-dedup.txt
if ! cmp -s cover-func-raw.txt cover-func-dedup.txt; then
  echo "::error::cover-dedup.awk changed the go tool cover -func report"
  diff cover-func-raw.txt cover-func-dedup.txt | head -n 20 || true
  exit 1
fi
sed '1d; s/ [0-9][0-9]*$//' coverage-leg.raw | LC_ALL=C sort -u > cover-blocks-raw.txt
sed '1d; s/ [0-9][0-9]*$//' coverage-leg.out | LC_ALL=C sort > cover-blocks-dedup.txt
if ! cmp -s cover-blocks-raw.txt cover-blocks-dedup.txt; then
  echo "::error::cover-dedup.awk changed the set of coverage blocks"
  diff cover-blocks-raw.txt cover-blocks-dedup.txt | head -n 20 || true
  exit 1
fi
