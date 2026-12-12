#!/usr/bin/env bash
#
# Checks what `go get` would hand a user. The module proxy builds a version's
# zip from the files git tracks at its tag, so this reads that list, then
# proves a module outside this repo can build against the SDK and run.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
die() { echo "check-module: $*" >&2; exit 1; }

module="github.com/withlakeview/lakeview-go-sdk"
[ "$(go list -m)" = "$module" ] || die "go.mod names $(go list -m), want $module."

# Standard library only: a require line or a go.sum means a dependency crept in.
grep -q '^require\|^\s*require' go.mod && die "go.mod requires a module; this SDK uses the standard library only."
[ ! -e go.sum ] || die "go.sum exists; this SDK uses the standard library only."
imports="$(go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' . | grep -v "^$module" || true)"
[ -z "$imports" ] || die "the package imports outside the standard library: $imports"

files="$(git ls-files)"
for needed in LICENSE README.md CHANGELOG.md go.mod client.go zz_generated_types.go zz_generated_operations.go; do
  grep -qx "$needed" <<<"$files" || die "$needed is not tracked, so the module zip would lack it."
done
unwanted="$(grep -E '(^|/)\.env|\.pem$|\.key$|^dist/|\.test$|^vendor/' <<<"$files" || true)"
[ -z "$unwanted" ] || die "tracked files that must not ship: $unwanted"
# The proxy refuses a module zip over 500 MB; this one should stay far below.
bytes="$(git ls-files -z | xargs -0 cat | wc -c | tr -d ' ')"
[ "$bytes" -lt 10000000 ] || die "the tracked files are $bytes bytes; something large was added."

scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT
cat > "$scratch/go.mod" <<MOD
module example.test/scratch

go 1.24

require $module v0.0.0

replace $module => $PWD
MOD
cat > "$scratch/main.go" <<'GO'
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"

	lakeview "github.com/withlakeview/lakeview-go-sdk"
)

func main() {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"errors":[{"status":"404","code":"resource_not_found","title":"Not found","meta":{"retryable":false,"remediation":"","category":"invalid_request"}}]}`)
	}))
	defer api.Close()
	client := lakeview.New("scratch-token", lakeview.WithBaseURL(api.URL+"/api/v1"))
	_, err := client.Videos.Get(context.Background(), "vid-1", lakeview.VideosGetParams{})
	if !errors.Is(err, lakeview.ErrResourceNotFound) {
		panic(fmt.Sprint("want resource_not_found, got ", err))
	}
	fmt.Println("scratch module: built and ran against", lakeview.DefaultBaseURL[:8]+"...")
}
GO
(cd "$scratch" && GOFLAGS=-mod=mod GOPROXY=off go run .) || die "a module outside the repo could not use the SDK."
echo "check-module: $(wc -l <<<"$files" | tr -d ' ') tracked files, $bytes bytes, no dependencies."
