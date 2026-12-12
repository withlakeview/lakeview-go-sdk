# lakeview-go-sdk

The Lakeview Go SDK: module `github.com/withlakeview/lakeview-go-sdk`, package `lakeview`. `README.md` is the user's guide; read it first.

## Layout

- `zz_generated_types.go`, `zz_generated_operations.go`: written by `internal/gen` from `openapi/v1.json` and `names.json`. Never edit them; change the generator and run `go generate ./...`.
- `client.go`, `transport.go`, `errors.go`, `decode.go`, `paging.go`, `trace.go`: sending, retries, idempotency, trace ids, errors, reading answers, lists.
- `uploads.go`, `operations.go`, `exports.go`, `storage.go`, `webhook.go`, `extras.go`: the hand-written methods.
- `openapi/v1.json`, `names.json`, `conformance/`: copies from the shared hub, `lakeview-sdks`. Never edit them here: change the hub and copy with its `sync.sh`.

## Rules

- Standard library only. `scripts/check-module.sh` fails on any dependency.
- Behaviour is defined by `conformance/README.md` and its cases; `TestConformance` runs every case. A case you think is wrong is reported to the hub, not skipped or bent.
- Names come from `names.json`, spelled the Go way (`APITokens`, `HLSLinks`, `CreateFromURL`): `gen.Initialisms` holds the short forms, and a test checks every exported name. A new spec operation needs its row in the hub first; the generator fails without it.
- The API token and the query string of a presigned URL never reach an error, a log or printed output. A storage request carries no token and no trace id and follows no redirect.
- Every public method starts with `ctx = traced(ctx)`, so all its requests share one trace id.
- An error has a `Kind` and answers `errors.Is` for it; details live on its own type for `errors.As`.
- Every Go snippet in `README.md` is compiled by `TestReadmeSnippetsCompile`.
- Commits are conventional commits. No GitHub Actions: the lefthook pre-push gate (`scripts/check.sh`) is the only check, and it posts `signoff/tests` and `signoff/lint`.
- Never push a version tag by hand. A pushed tag is a release the Go module proxy keeps for good; `scripts/release.sh` is the only way to make one.

More: [comments](.ai/rules/comments.md), [tests](.ai/rules/tests.md), [domain language](.ai/rules/domain-language.md).
