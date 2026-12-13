# Conformance cases

Behaviour every Lakeview SDK shares, written as data. Each SDK has a small runner in its own test suite that plays every case here against the SDK and fails when the SDK does something else.

This folder is a copy in every SDK repo. Change a case in the hub, then copy it out; never edit the copy.

- `cases/<area>.json` holds a JSON array of cases.
- A case is plain JSON. There are no variables, patterns or expressions: every value is compared as written.
- There are two kinds of case: `call` and `webhook`.

Every case has:

| Field | Meaning |
|---|---|
| `id` | `<area>/<name>`, unique. Use it as the test's name. |
| `about` | One sentence on the behaviour. For people; the runner ignores it. |
| `kind` | `call` or `webhook`. |
| `expect` | What must come out. Its shape depends on the kind. |

## What a runner needs from its SDK

- **A transport it can replace.** No case touches the network. The runner gives the SDK a fake that plays the case's `exchanges`.
- **A sleep it can replace.** The runner gives the SDK a sleep that returns at once and writes down how long it was asked to sleep. No case really waits.
- **A folder it controls.** For each case the runner makes a new empty folder with two folders inside: `in/` for the case's `files`, and `out/` as the destination of a download. It deletes the folder afterwards.

## `webhook` cases

```json
{
  "id": "webhooks/valid",
  "kind": "webhook",
  "secrets": ["test-secret"],
  "body": "{\"event\":\"operation.succeeded\",\"data\":{}}",
  "signature": "5f0c…",
  "expect": { "valid": true }
}
```

Call the SDK's webhook check with the list of `secrets`, the bytes of `body` (the string as UTF-8) and the value of the `Signature` header. A `signature` of `null` means the header is absent. The check must answer `expect.valid`.

The rule: a delivery is valid when `signature` equals the lower-case hex HMAC-SHA256 of the body bytes under any one non-empty secret, compared in constant time.

## `call` cases

```json
{
  "id": "retries/succeeds-on-the-second-try",
  "kind": "call",
  "call": { "resource": "videos", "method": "get", "args": { "video_id": "vid-1" } },
  "files": { "clip.mp4": "0123456789" },
  "exchanges": [
    { "request": { … }, "wait_before_ms": 0, "response": { … } },
    { "request": { … }, "wait_before_ms": 250, "response": { … } }
  ],
  "expect": { "result": { "id": "vid-1" } }
}
```

The runner:

1. Writes each entry of `files` (name to content, UTF-8) into `in/`. `files` is absent when the call reads no file.
2. Builds a client with the API address `https://api.example.test/api/v1` and the token `test-token`, everything else at its default.
3. Makes the one SDK call that `call` names (see [Calls](#calls)).
4. Compares what happened with `exchanges` and `expect`.

### Exchanges

`exchanges` is every HTTP request the SDK must send during the call, in order, each with the answer to give it. Requests to the API and to storage are in the same list. The SDK sends them one at a time; an SDK that can upload parts in parallel runs these cases with one part at a time.

The fake transport takes the next exchange for each request the SDK sends, checks the request against `request`, and answers with `response`. The case fails when a request differs, when the SDK sends a request after the last exchange, or when exchanges are left over at the end.

A fake transport should record a difference and still answer, then fail the test at the end. An SDK may catch what its transport throws and retry.

**`request`**

| Field | Check |
|---|---|
| `method` | Equal. |
| `url` | The request's URL without its query string, equal as a string. Compare the path as sent, still percent-encoded: `..%2F` is not `../`. |
| `query` | The decoded query parameters, name to value, all of them. `{}` means no query string. |
| `headers` | Each header listed must have exactly this value; `null` means the header must be absent. Header names ignore case. Headers not listed are not checked. |
| `idempotency_key` | Only on API requests. `null`: the request has no `Idempotency-Key` header. A string is a label, not the value: the header must be there and not empty, requests with the same label in one case carry the same value, and requests with different labels carry different values. |
| `json` | When present, the body parsed as JSON equals this value. Object key order does not matter; numbers compare by value. |
| `text` | When present, the body equals this string as UTF-8 bytes. |

With neither `json` nor `text`, the body is not checked.

**`response`** is one of:

- `{ "status": 200, "headers": { … }, "json": … }`: answer with this status, these headers and the JSON as the body. `headers` may be absent.
- `{ "status": 200, "text": "…" }`: the same with the string as the body. With neither `json` nor `text`, the body is empty.
- `{ "network_error": true }`: no answer arrives. Fail the request the way the language's HTTP client fails on a refused connection.

**`wait_before_ms`** is how long the SDK must sleep between the answer before this request (or the start of the call) and this request. Add up every sleep in that gap:

- when `wait_before_ms` is `0`, the sum must be `0`;
- otherwise the sum must be at least `wait_before_ms` and at most `wait_before_ms + 1000`. The spare second is for the random delay an SDK adds to a wait.

After the last exchange the SDK must not sleep at all.

### Expect

Exactly one of `result` and `error` is present.

- `result`: the call returned. Compare the value in the [Calls](#calls) table with it.
- `error`: the call failed. Each key listed must equal the error's value; keys not listed are not checked. `null` means the error has no value for it. See [Errors](#errors).

Two more keys may be present. Check each one that is:

- `progress`: the call is made with a progress callback, and the events it received, in order, equal this list. An upload event is `{ bytes_uploaded, total_bytes, parts_completed, total_parts }`; an export event is `{ objects_completed, total_objects, bytes_downloaded }`.
- `files`: after the call, `out/` holds exactly these files, path to content. The paths use `/`. `{}` means `out/` is empty.

Whatever the case says, the folder the runner made must hold nothing beside `in/` and `out/` after the call. That is how a write outside the destination is caught.

### Calls

The names are the PHP SDK's, as in `names.json`; use your language's casing. Arguments marked `?` may be absent, and then the SDK's own default applies.

| `resource.method` | `args` | Compare `result` with |
|---|---|---|
| `videos.get` | `video_id` | `{ "id" }` of the Video |
| `videos.delete` | `video_id` | `null`: the call returns nothing |
| `videos.renditions` | `video_id` | `{ "ids" }`: the id of every Rendition, in order |
| `videos.list` | none | `{ "ids" }`: the id of every Video, in order |
| `stats.dailyRows` | none | `{ "ids" }`: the id of every Daily Row, in order |
| `operations.wait` | `operation_id`, `max_polls?` | `{ "id", "status" }` of the Operation returned |
| `uploads.start` | `file`, `content_type?`, `source_metadata?`, `folder_id?`, `pause_after?` | `{ "complete", "session_id", "video_id" }`; `video_id` is `null` when paused |
| `uploads.resume` | `upload_session_id`, `file`, `pause_after?` | the same |
| `exports.video` | `video_id`, `tiers?`, `pause_after?` | `{ "downloaded_keys", "paused" }` |
| `exports.library` | `tiers?`, `max_polls?`, `pause_after?` | the same |
| `liveEvents.list` | none | `{ "ids" }`: the id of every Live Event, in order |
| `liveEvents.createRegistration` | `live_event_id`, `first_name`, `last_name`, `email`, `notify?` | `{ "id", "join_url" }` of the Registration |

- `file` is a name in `in/`. Pass its full path.
- Exports download into `out/`.
- `liveEvents.createRegistration` sends `first_name`, `last_name` and `email` as a JSON body, and `notify` only when it is given.
- A list that the SDK hands out as an iterator or a stream is read to its end. An error on the way is the call's error.
- `pause_after: n` means the progress callback asks to pause when it receives event number `n`, counting from 1. Without it the callback never asks.

### Errors

`expect.error.kind` names what the caller gets. How a kind looks is each language's choice (an exception class, an enum variant, a sentinel), but a caller must be able to tell every kind apart.

An API error, built from an error answer of the API:

| Key | Value |
|---|---|
| `kind` | The `code` of the first entry in `errors`, when the SDK knows it (see the table below). `unknown` for any other code, no code, or a body that is not an error document. |
| `code` | That `code` as sent; `""` when there is none. |
| `status` | The HTTP status. |
| `category` | `meta.category`; without it, the kind's own category from the table below. |
| `title`, `detail` | The entry's `title` and `detail`. |
| `remediation` | `meta.remediation`. |
| `retryable` | `meta.retryable` when it is a boolean; otherwise true only for a 429 or a 5xx. |
| `retry_after_seconds` | `meta.retry_after_seconds`, or else the `Retry-After` header, rounded up to whole seconds and kept between 1 and 300. `null` when neither is a number. |
| `docs_url` | `links.about`. |

| Kind (and code) | Own category |
|---|---|
| `validation_failed`, `resource_not_found`, `method_not_allowed`, `idempotency_key_reused`, `idempotency_conflict_in_flight`, `live_stream_state_conflict`, `conflict`, `request_rejected` | `invalid_request` |
| `forbidden`, `missing_ability`, `team_blocked` | `authorization` |
| `unauthenticated` | `authentication` |
| `rate_limited` | `rate_limit` |
| `storage_quota_exceeded`, `feature_not_on_plan`, `allowance_exceeded`, `overage_budget_exceeded`, `live_allowance_exhausted`, `live_concurrency_limit_reached` | `quota` |
| `provider_budget_exhausted`, `live_capacity_unavailable`, `live_disabled`, `live_bridge_dispatch_failed` | `provider` |
| `service_unavailable`, `server_error` | `server` |
| `unknown` | none (`null`) |

The codes are the `code` enum of `ApiError` in `openapi/v1.json`. `cases/errors.json` has two cases for each.

Errors the SDK raises itself:

| Kind | When | Keys |
|---|---|---|
| `missing_field` | A 2xx answer leaves out, or sends as null, a field the API always sends. | `field` (the field's name, without its parents), `status`, `retryable` (false) |
| `list_paging` | A list cannot be read whole. | `retryable` |
| `transport` | No answer arrived on any try of an API request. | none |
| `operation_failed` | A waited Operation or Export ended `failed` or `cancelled`. | `operation_id`, `operation_type`, `status`, `error_class`, `error_reason` |
| `operation_timed_out` | A waited Operation or Export was not final after `max_polls` polls. | `operation_id`, `last_status`, `max_polls` |
| `unexpected_operation_status` | An Operation has a status the SDK does not know. | `operation_id`, `status` |
| `storage` | A request to a presigned storage URL failed for good. | `status` (`null` when no answer arrived) |
| `unsafe_export_key` | An export manifest has a key that would write outside the destination. | none |
| `export_manifest_missing` | An Export succeeded without a manifest. | none |
| `invalid_argument` | The caller's input cannot work: a missing or empty file, a file ending with no known content type, a file of another size than its Upload Session, an id that is empty, `.` or `..`, a `max_polls` below 1. Nothing is sent. | none |

## The rules behind the cases

The cases are examples of these rules. Build the rule, not the example.

**API requests.** Each carries `Authorization: Bearer <token>` and `Accept: application/vnd.api+json`. A path parameter is percent-encoded so that only `A-Z a-z 0-9 - _ . ~` stay as they are. Encoding leaves an empty id, `.` and `..` as they are, and a server or proxy reads those as another path, so each is `invalid_argument` before anything is sent.

**Retries.** An API request is sent at most 3 times. It is sent again when no answer arrived, or when the answer is an error that is `retryable` as defined above. Before try 2 the SDK waits 250 ms and before try 3 it waits 500 ms; when the failed answer has a `retry_after_seconds` (as defined above, so already between 1 and 300), that many seconds are added to the wait. After the last try the answer becomes the error, or `transport` when there was none.

**Idempotency.** Every POST, PUT, PATCH and DELETE to the API carries an `Idempotency-Key` header with a fresh random value (a UUID), and every try of that request carries the same one. A GET carries none. Two calls never share a key.

**Page-numbered lists** (`meta.last_page`, `meta.total`). Ask for `page=1`, `2`, and on up to `meta.last_page`; return all items as one list. An item seen twice is kept once, at the place it was last read. Then:

- a page without `meta.last_page` or `meta.total` is `missing_field`;
- a page with no items before the last page is `list_paging`, not retryable;
- when `meta.total` is lower than the highest total seen in this read, start again from page 1; the third read that sees this is `list_paging`, retryable;
- when the page just read is not the last one and its number is at least twice the `last_page` that page 1 reported, it is `list_paging`, retryable.

**Cursor lists** (`meta.next_cursor`). Ask without `cursor`, then with each `meta.next_cursor` as `cursor`, until it is null. A page without the `next_cursor` key is `missing_field`. An empty cursor, or one already followed, is `list_paging`, not retryable.

**Waiting for an Operation.** Poll `GET /operations/{id}` up to `max_polls` times (default 600). `succeeded` returns the Operation; `failed` and `cancelled` are `operation_failed`; any status other than these three, `queued` and `running` is `unexpected_operation_status`. After a poll that is not final, and not the last allowed, wait the Operation's `poll_after_seconds`, or else the document's `meta.poll_after_seconds`, or else 2 seconds; round up and keep it between 1 and 300 seconds. A library export polls `GET /exports/{id}` the same way.

**Uploads.** `POST /uploads` with `file_name`, `file_size` and `content_type` returns the Upload Session and, in `meta`, a presigned URL for each part still missing and the parts the server already has. The part size is the session's `part_size`. Each part is PUT to its URL with `Content-Type: application/octet-stream`, without the API token, in the order the server lists the URLs. The `ETag` of each answer is kept exactly as sent, quotes included. Then `POST /uploads/{id}/finalize` with every part in ascending order and `source_metadata` (the caller's values over `duration_seconds`, `resolution_width` and `resolution_height` as null). The content type comes from the file ending, case ignored: `mp4`, `webm`, `mov` and `qt`, `mkv`, `ts`.

**Storage requests** (part PUTs and export GETs). Sent at most 3 times: again after no answer, a 5xx, a 408 or a 429, waiting 100 ms then 200 ms. Any other failure ends at once. A PUT answered without an `ETag` is a failure with that status.

**Exports.** Read the manifest, check every key in it, then GET each object and write it at `out/<key>`. One refused key refuses the whole export, before anything is fetched. A key is refused when it is empty, starts with `/` or `\`, starts with a drive letter and `:`, or has a `..` segment (with `/` or `\` as the separator). On a 403 from storage the URLs have expired: read the manifest again (a video export asks for it again, a library export polls the Export again) and go on with the fresh URLs, at most twice for one object.

## Not in the cases

These hold for every SDK, but no case here can show them:

- The API token never appears in an error, in debug output or in a log. A presigned URL's query string never does either.
- A storage request never follows a redirect.
- Every API request carries an `X-Trace-Id` header, and every try of a request carries the same value. It is the caller's trace id when that is a ULID, and a fresh ULID when the caller gave none or a blank one. Any other value is refused as `invalid_argument` before sending, because Lakeview would replace it and the caller would look for an id that never arrived. The PHP SDK reads the id from Laravel's Context, where an app may keep its own kind of id for its logs: there such a value gets a fresh ULID for the request, and the call goes on. A storage request never carries the header. The cases neither ask for it nor forbid it.
- An API error gives the trace id of the answer's `X-Trace-Id` header, or the one that was sent when the answer has none, and its message names it.
- Every API request names the SDK in `User-Agent`, as `lakeview-<language>-sdk/<version>`, where the runtime lets the SDK set it.
- Without a token, or with an empty one, an API request carries no `Authorization` header. The cases always have a token.
- A wait with a `max_polls` below 1 is `invalid_argument` before anything is sent, so `exports.library` creates no Export. No case shows it, because a runner may read `max_polls: 0` as "left out".
- Each of the six writes the API can estimate has a dry run, which sends the same request with `Prefer: dry-run` and returns the cost: `uploads.start`, and `retranscribe`, `transcribeAnyway`, `reprocess`, `retryFailed` and `requestCaptionTranslations` on `videos`. `names.json` lists each under `also`.
- A download is written to a temporary file and moved into place when complete, so a failed download leaves no partial file.
- An export key that resolves outside the destination through a symbolic link is refused too.
- A download shorter than its `Content-Length` is a failure that is tried again. When every try ends that way the `storage` error has no status, because the HTTP status was fine.
- A wait the server asked for gets a random extra of up to one second, so many clients do not come back at the same moment.
- A quota or budget error carries the cost estimate from the document's top-level `meta.cost`, when it can be read.
- Time limits: 3 seconds to connect to the API and 8 seconds for its answer; 10 seconds to connect to storage. A part upload has 300 seconds for the whole transfer. A download has no limit on the whole transfer, so a large file can finish on a slow line: it fails when no byte arrives for 60 seconds, and that failure is tried again like any other without an answer.

## Adding a case

Write it in the hub, by hand, in the file for its area. Run `scripts/check.sh` there, then the PHP SDK's runner against it: a case is true only once the PHP SDK passes it. A new entry in the Calls table means a new line in every runner, so prefer the calls that are there.
