#!/bin/sh
# Single source of truth for the checks run locally and in CI.
set -eu
STATICCHECK_VERSION=v0.8.2
cd "$(dirname "$0")/.."

echo "== real user paths"
if git grep -nE 'Users[/-][A-Za-z0-9._]+' | grep -vE 'Users[/-]me[/-]'; then
	echo "Real user path found — use /Users/me/ in examples"
	exit 1
fi

echo "== gofmt"
out=$(gofmt -l .)
if [ -n "$out" ]; then
	echo "$out"
	exit 1
fi

echo "== go vet"
go vet ./...

echo "== staticcheck $STATICCHECK_VERSION"
go run "honnef.co/go/tools/cmd/staticcheck@$STATICCHECK_VERSION" ./...

echo "== go test"
go test ./...

# staticcheck does not report stale U1000 directives, so surface the count for reviewers.
echo "== skeleton lint:ignore directives remaining: $(git grep -n 'lint:ignore U1000 skeleton' -- '*.go' | wc -l | tr -d ' ')"
