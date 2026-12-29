#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
work=$(mktemp -d "${TMPDIR:-/tmp}/search-stat-coverage.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
export LC_ALL=C
go test -count=1 -coverpkg=./internal/... -coverprofile="$work/cover.out" ./...
go tool cover -func="$work/cover.out" > "$work/report"
awk '
  # Multiple test packages can report the same source block. Count it once
  # and merge hits before comparing the unrounded statement totals.
  FILENAME == ARGV[1] {
    if ($1 == "mode:") next
    if (!($1 in blocks)) {
      blocks[$1] = $2
      total += $2
    }
    if ($3 > 0 && !($1 in hit)) {
      hit[$1] = 1
      covered += $2
    }
    next
  }
  $1 == "total:" && $2 == "(statements)" && NF == 3 && $3 ~ /^[0-9]+([.][0-9]+)?%$/ {
    print
    found++
    percent = $3 + 0
  }
  END {
    if (found != 1 || percent < 80 || percent > 100 || total == 0 || covered * 100 < total * 80) {
      printf "Expected at least 80%% coverage, covered %d of %d internal statements\n", covered, total > "/dev/stderr"
      exit 1
    }
  }
' "$work/cover.out" "$work/report"
