# lakeview-go-sdk

The Lakeview Go SDK: module `github.com/withlakeview/lakeview-go-sdk`, package `lakeview`. `README.md` is the user's guide; read it first.

## Layout

- `zz_generated_types.go`, `zz_generated_operations.go`: written by `internal/gen` from `api.json`, the hub's reading of the spec and `names.json`; the generator only decides how that looks in Go. Never edit them; change the generator and run `go generate ./...`.
- The hand-written core, and nothing else is written by hand: `client.go` (connect and auth), `transport.go` (send with retries, idempotency), `errors.go` (the one error type), `decode.go` and `nullable.go` (what the generated code reads and writes with), `paging.go` (lists), `uploads.go` (the multipart upload), `webhook.go` (the signature check), `secret.go` (what hides a credential when a value is printed).
- No convenience helpers: no polling, no downloading, no second name for a request. A caller gets URLs and statuses and loops itself.
- The generator has no table of special cases: no list of hand-written operations and no name exceptions. A case that seems to need one is fixed in the API or in the hub's `api.json`.
- `openapi/v1.json`, `names.json`, `api.json`, `conformance/`, `scripts/signoff-after-push.sh`, `scripts/within.sh`, `scripts/check-hub.sh`: copies from the shared hub, `lakeview-sdks`. Never edit them here: change the hub and copy with its `sync.sh`.

## Rules

- Standard library only. `scripts/check-module.sh` fails on any dependency.
- Behaviour is defined by `conformance/README.md` and its cases; `TestConformance` runs every case. A case you think is wrong is reported to the hub, not skipped or bent.
- Names come from `names.json`, spelled the Go way (`APITokens`, `HLSLinks`, `CreateFromURL`), and a dry run is its call's name and `DryRun`. `gen.Initialisms` is Go's spelling of short forms (`ID`, `URL`, `HLS`), the one list in the generator: it says how a word is written in Go, for any name that has the word, and names no operation, type or field. A test checks every exported name against it. A new spec operation needs its row in the hub first; the generator fails without it.
- The generator stops when two things it prints would get one name, and on a write whose answer is a list that pages: both are settled in the hub.
- The error kinds for the API's codes and the `Category` constants are generated from the `ApiError` schema in `api.json`. An error's category is the answer's `meta.category`; the SDK keeps none of its own.
- An upload takes the file's content type as an argument and reads nothing from the file's name. It has no pause and no callback for its session: the result beside the error names the session.
- The API token and the query string of a presigned URL never reach an error, a log or printed output. A storage request carries no token. No request follows a redirect, to the API or to storage, whichever HTTP client the caller gave.
- A field `api.json` marks `secret` is hidden when the struct that holds it is printed with `fmt` (any verb): the generator writes a `Format` method from the mark, never from a field's name. `encoding/json`, and so a JSON log, still writes the real value.
- A query parameter `api.json` marks `comma_list` is a `[]string`, sent as one comma-joined value and left out when empty.
- The SDK sends no trace id; `Error.TraceID` is the answer's `X-Trace-Id`.
- An id is a `string` everywhere, as the API writes it; a closed set of words in the spec is a string type with constants. Tests in `spec_test.go` fail on an id the spec writes as a number and on a set of words that is not covered.
- What the caller passes wrong (an id that is empty, `.` or `..`, a file that is missing or empty) is refused with an `Error` of the kind `ErrInvalidArgument` before anything is sent.
- Every error is the one `*Error`. It has a `Kind` and answers `errors.Is` for it.
- Every Go snippet in `README.md` is compiled by `TestReadmeSnippetsCompile`.
- Commits are conventional commits. `scripts/check.sh` holds every check. GitHub runs it on each pull request that is ready for review (`.github/workflows/ci.yml`), and `main` requires it to pass. A push checks the formatting and, with `scripts/check-hub.sh`, that the hub's copies match the hub's main on GitHub.
- Never push a version tag by hand. A pushed tag is a release the Go module proxy keeps for good; `scripts/release.sh` is the only way to make one, and `scripts/release.sh -n <version>` is its dry run. The version lives in `Version` in `client.go`, and the changelog entry carries the release date.

More: [comments](.ai/rules/comments.md), [tests](.ai/rules/tests.md), [domain language](.ai/rules/domain-language.md).
