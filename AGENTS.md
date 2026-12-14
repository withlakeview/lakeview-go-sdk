# lakeview-go-sdk

The Lakeview Go SDK: module `github.com/withlakeview/lakeview-go-sdk`, package `lakeview`. `README.md` is the user's guide; read it first.

## Layout

- `zz_generated_types.go`, `zz_generated_operations.go`: written by `internal/gen` from `api.json`, the hub's reading of the spec and `names.json`; the generator only decides how that looks in Go. Never edit them; change the generator and run `go generate ./...`.
- `client.go`, `transport.go`, `errors.go`, `decode.go`, `paging.go`, `trace.go`: sending, retries, idempotency, trace ids, errors, reading answers, lists.
- `uploads.go`, `operations.go`, `exports.go`, `storage.go`, `webhook.go`, `extras.go`: the hand-written methods.
- `openapi/v1.json`, `names.json`, `api.json`, `conformance/`, `scripts/signoff-after-push.sh`, `scripts/within.sh`: copies from the shared hub, `lakeview-sdks`. Never edit them here: change the hub and copy with its `sync.sh`.

## Rules

- Standard library only. `scripts/check-module.sh` fails on any dependency.
- Behaviour is defined by `conformance/README.md` and its cases; `TestConformance` runs every case. A case you think is wrong is reported to the hub, not skipped or bent.
- Names come from `names.json`, spelled the Go way (`APITokens`, `HLSLinks`, `CreateFromURL`): `gen.Initialisms` holds the short forms, and a test checks every exported name. A new spec operation needs its row in the hub first; the generator fails without it.
- The API token and the query string of a presigned URL never reach an error, a log or printed output. A storage request carries no token and no trace id. No request follows a redirect, to the API or to storage, whichever HTTP client the caller gave.
- Every public method starts with `ctx = traced(ctx)`, so all its requests share one trace id.
- An id is a `string` everywhere, as the API writes it; a closed set of words in the spec is a string type with constants. Tests in `spec_test.go` fail on an id the spec writes as a number and on a set of words that is not covered.
- What the caller passes wrong (an id that is empty, `.` or `..`, a trace id that is no ULID, no polls) is refused with an `InvalidArgumentError` before anything is sent.
- An error has a `Kind` and answers `errors.Is` for it; details live on its own type for `errors.As`.
- Every Go snippet in `README.md` is compiled by `TestReadmeSnippetsCompile`.
- Commits are conventional commits. No GitHub Actions: the lefthook pre-push gate (`scripts/check.sh`) is the only check, and it posts `signoff/tests` and `signoff/lint`.
- Never push a version tag by hand. A pushed tag is a release the Go module proxy keeps for good; `scripts/release.sh` is the only way to make one, and `scripts/release.sh -n <version>` is its dry run. The version lives in `Version` in `client.go`, and the changelog entry carries the release date.

More: [comments](.ai/rules/comments.md), [tests](.ai/rules/tests.md), [domain language](.ai/rules/domain-language.md).
