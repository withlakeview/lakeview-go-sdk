#!/usr/bin/env bash
#
# Every check of this repo, in the order that fails fastest. The pre-push hook
# and scripts/release.sh both run it, so a push and a release pass the same bar.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"

# Pinned, so a new staticcheck release cannot fail a push that changed nothing.
staticcheck_version=2026.2.2

step() { echo "check: $*"; }

step gofmt
test -z "$(gofmt -l .)" || { gofmt -l .; echo "run gofmt -w ."; exit 1; }

step go vet
go vet ./...

step staticcheck
go run "honnef.co/go/tools/cmd/staticcheck@$staticcheck_version" ./...

step module
bash scripts/check-module.sh

step go test -race
go test -race -count=1 ./...
