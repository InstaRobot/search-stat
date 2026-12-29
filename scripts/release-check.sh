#!/bin/sh
set -eu
cd "$(dirname "$0")/.."

status=0
log=$(GOPROXY=off GOTOOLCHAIN=local go test -count=1 -v -run '^TestReleaseMarket$' ./tests/integration 2>&1) || status=1
for market in RU RS; do
    # A successful go test can also mean that no tests matched.
    if printf '%s\n' "$log" | grep -Eq "^[[:space:]]*--- PASS: TestReleaseMarket/$market "; then
        result=pass
    else
        result=fail
        status=1
    fi
    printf '%s fixtures=%s live=unverified live_calls=0\n' "$market" "$result"
done
echo 'release=blocked'
if [ "$status" -ne 0 ]; then
    printf '%s\n' "$log" >&2
fi
exit "$status"
