#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
work=$(mktemp -d "${TMPDIR:-/tmp}/search-stat-coverage.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
export LC_ALL=C
go test -count=1 -coverpkg=./internal/... -coverprofile="$work/cover.out" ./...
go tool cover -func="$work/cover.out" > "$work/report"
awk '
  $1 == "total:" && $2 == "(statements)" && NF == 3 && $3 ~ /^[0-9]+([.][0-9]+)?%$/ {
    print
    found++
    percent = $3 + 0
  }
  END {
    if (found != 1 || percent < 80 || percent > 100) {
      print "Expected total internal statement coverage of at least 80%" > "/dev/stderr"
      exit 1
    }
  }
' "$work/report"
