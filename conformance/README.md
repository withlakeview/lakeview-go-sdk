# Conformance cases

Behaviour every Lakeview SDK shares, written as data. Each SDK has a small runner in its own test suite that plays every case here against the SDK and fails when the SDK does something else.

This folder is a copy in every SDK repo. Change a case in the hub, then copy it out; never edit the copy.

- `cases/<area>.json` holds a JSON array of cases.
- A case is plain JSON. There are no variables, patterns or expressions: every value is compared as written.
- There are three kinds of case: `call`, `webhook` and `delivery`.

Every case has:

| Field | Meaning |
|---|---|
| `id` | `<area>/<name>`, unique. Use it as the test's name. |
| `about` | One sentence on the behaviour. For people; the runner ignores it. |
| `kind` | `call`, `webhook` or `delivery`. |
| `expect` | What must come out. Its shape depends on the kind. |

## What a runner needs from its SDK

- **A transport it can replace.** No case touches the network. The runner gives the SDK a fake that plays the case's `exchanges`.
- **A sleep it can replace.** The runner gives the SDK a sleep that returns at once and writes down how long it was asked to sleep. No case really waits.
- **A folder it controls.** For each case the runner makes a new empty folder and writes the case's `files` into it. It deletes the folder afterwards.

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

This is the SDK's older check, which takes the `Signature` header alone. It knows nothing of time, so a delivery that passes it once passes it for ever.

## `delivery` cases

```json
{
  "id": "webhooks/timestamped-valid",
  "kind": "delivery",
  "secrets": ["test-secret"],
  "body": "{\"event\":\"video.updated\"}",
  "signature": "5f0c…",
  "timestamped_signature": "t=1798020000,v1=9a41…",
  "now": 1798020000,
  "tolerance_seconds": 900,
  "require_timestamp": true,
  "expect": { "valid": true }
}
```

Call the SDK's check of a whole delivery with the list of `secrets`, the bytes of `body`, the value of the `Signature` header (`signature`) and the value of the `Lakeview-Signature` header (`timestamped_signature`). `null` means that header is absent. Give the check `now` as its clock, in seconds since 1970. `tolerance_seconds` and `require_timestamp` are passed only when the case has them; without them the SDK's defaults apply, 300 seconds and true. The check must answer `expect.valid`.

Lakeview makes the `Lakeview-Signature` header when it sends each try. Its value is `t=<seconds>,v1=<hex>`: `t` is the time of sending in seconds since 1970, written in digits, and the hex is the lower-case HMAC-SHA256, under the endpoint's secret, of the digits of `t`, one dot (`.`) and the body bytes. This is the layout Stripe uses for its `Stripe-Signature` header.

The rule:

1. When `Lakeview-Signature` is present, it alone decides, and `Signature` is not read. The delivery is valid when all of this holds:
   - split at each comma and then at the first `=`, the header has exactly one `t` part, and its value is 1 to 15 digits and nothing else;
   - `t` is at most the tolerance away from `now`, earlier or later;
   - one of its `v1` parts equals the hex above under any one non-empty secret, compared in constant time.

   Parts with any other name are ignored. An empty header is present, and not valid.
2. When `Lakeview-Signature` is absent and the receiver requires the timestamp, which is the default, the delivery is not valid.
3. Otherwise, when the receiver has turned the requirement off, the `webhook` rule above decides, on `Signature` alone.

A good `Signature` never makes up for a bad `Lakeview-Signature`: an SDK that fell back to it would pass a captured delivery whose new header was spoiled on purpose.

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

1. Writes each entry of `files` (name to content, UTF-8) into the case's folder. `files` is absent when the call reads no file.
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

One more key may be present: `progress`. The call is then made with a progress callback, and the events it received, in order, equal this list. An upload event is `{ bytes_uploaded, total_bytes, parts_completed, total_parts }`.

### Calls

The names are the PHP SDK's, as in `names.json`; use your language's casing. Arguments marked `?` may be absent, and then the SDK's own default applies.

| `resource.method` | `args` | Compare `result` with |
|---|---|---|
| `videos.get` | `video_id` | `{ "id" }` of the Video |
| `videos.delete` | `video_id`, `idempotency_key?` | `null`: the call returns nothing |
| `videos.renditions` | `video_id` | `{ "ids" }`: the id of every Rendition, in order |
| `videos.list` | `tags?`, `include?`: each a list of words, for the `filter[tags]` and `include` parameters | `{ "ids" }`: the id of every Video, in order |
| `stats.dailyRows` | none | `{ "ids" }`: the id of every Daily Row, in order |
| `uploads.start` | `file`, `content_type`, `source_metadata?`, `folder_id?` | `{ "session_id", "video_id" }` |
| `uploads.resume` | `upload_session_id`, `file` | the same |
| `audioTracks.upload` | `video_id`, `file`, `content_type`, `duration_seconds` | `{ "id" }` of the Audio Track |
| `liveEvents.list` | none | `{ "ids" }`: the id of every Live Event, in order |
| `liveEvents.createRegistration` | `live_event_id`, `first_name`, `last_name`, `email`, `notify?` | `{ "id", "join_url" }` of the Registration |
| `liveStreams.prepare` | `live_stream_id` | `{ "id", "preparation" }` of the Live Stream; `preparation` as the API sent it, or `null` |

- `file` is a name in the case's folder. Pass its full path.
- `idempotency_key` is the caller's own key, given the way the SDK takes one.
- `liveEvents.createRegistration` sends `first_name`, `last_name` and `email` as a JSON body, and `notify` only when it is given.
- A list that the SDK hands out as an iterator or a stream is read to its end. An error on the way is the call's error.

### Errors

`expect.error.kind` names what the caller gets. How a kind looks is each language's choice (an exception class, an enum variant, a sentinel), but a caller must be able to tell every kind apart.

An API error, built from an error answer of the API:

| Key | Value |
|---|---|
| `kind` | The `code` of the first entry in `errors`, when it is one of the `ApiError` codes in `api.json`. `unknown` for any other code, no code, or a body that is not an error document. |
| `code` | That `code` as sent; `""` when there is none. |
| `status` | The HTTP status. |
| `category` | `meta.category`, which the spec requires on every error. `null` without it: no SDK keeps a category of its own for a code. |
| `title`, `detail` | The entry's `title` and `detail`. |
| `remediation` | `meta.remediation`. |
| `retryable` | `meta.retryable` when it is a boolean; otherwise true only for a 429 or a 5xx. |
| `retry_after_seconds` | `meta.retry_after_seconds`, or else the `Retry-After` header, rounded up to whole seconds and kept between 1 and 300. `null` when neither is a number. |
| `docs_url` | `links.about`. |

The codes are the `code` enum of `ApiError`, which `api.json` carries. Each SDK's generator writes its kinds from that list; none is copied by hand. `cases/errors.json` has two cases for each.

Errors the SDK raises itself:

| Kind | When | Keys |
|---|---|---|
| `missing_field` | A 2xx answer lacks required top-level `data`, a resource lacks its `id`, or a list page lacks a paging field. In Go also a resource without `attributes`. | `field` (the field's name, without its parents), `status`, `retryable` (false) |
| `list_paging` | A list cannot be read whole. | `retryable` |
| `transport` | No answer arrived on any try of an API request. | none |
| `storage` | A request to a presigned storage URL failed for good. | `status` (`null` when no answer arrived) |
| `invalid_argument` | The caller's input cannot work: a missing or empty file, a file of another size than its Upload Session, an id that is empty, `.` or `..`, a caller's key that is not 1 to 255 printable ASCII characters, or is only spaces. Nothing is sent. | none |

## The rules behind the cases

The cases are examples of these rules. Build the rule, not the example.

**API requests.** Each carries `Authorization: Bearer <token>` and `Accept: application/vnd.api+json`. A path parameter is percent-encoded so that only `A-Z a-z 0-9 - _ . ~` stay as they are. Encoding leaves an empty id, `.` and `..` as they are, and a server or proxy reads those as another path, so each is `invalid_argument` before anything is sent.

**Retries.** An API request is sent at most 3 times. It is sent again when no answer arrived, or when the answer is an error that is `retryable` as defined above. Before try 2 the SDK waits 250 ms and before try 3 it waits 500 ms; when the failed answer has a `retry_after_seconds` (as defined above, so already between 1 and 300), that many seconds are added to the wait. After the last try the answer becomes the error, or `transport` when there was none.

**Idempotency.** Every POST, PUT, PATCH and DELETE to the API carries an `Idempotency-Key` header with a fresh random value (a UUID), and every try of that request carries the same one. A GET carries none. Two calls never share a key, unless the caller gives one of its own: that is sent as it is, to repeat a write safely from another call or process. It is 1 to 255 printable ASCII characters (space to `~`) and not only spaces, which a header cannot carry; any other is `invalid_argument`. Every call that is one write takes the caller's key, in every SDK. The header goes on every write, also on the few whose `idempotency_key` in `api.json` is false: those routes ignore it, the caller's key included, and the SDK's text for the key says so. A call that is several writes (`uploads.start`, `uploads.resume`, `audioTracks.upload`) takes no key of the caller's: one key cannot stand for them all.

**Answers.** When a 2xx answer leaves out a field the spec says the API always sends, or sends it as null, the call succeeds and the field reads as `false`, `0`, `""`, an empty list or an empty map, according to its type. A field that may be null reads as null. For a closed set of words, use the language's unknown value if it has one (`Unknown` in Rust), and otherwise the empty string. A nested object reads as an object with its own fields read the same way. This holds for a resource's own `meta` too. The cases show that the call succeeds; each SDK's own tests check the empty value. A resource without `attributes` reads with every attribute empty in PHP, TypeScript and Rust. Go still answers `missing_field` for it, as it did before this rule; no case covers it and no SDK adds that refusal.

Apart from that, only the frame of the answer can give `missing_field`, with no retry. This happens when required top-level `data` is absent or null, a resource lacks its `id`, or a page lacks one of the paging fields below. The server answered and may have done the work, so even an SDK released ahead of a Lakeview deploy must still read the answer, as it must after a rollback. Each SDK's changelog says from which Lakeview deploy date a new field is sent.

**Page-numbered lists** (`meta.last_page`, `meta.total`). Ask for `page=1`, `2`, and on up to `meta.last_page`; return all items as one list. An item seen twice is kept once, at the place it was last read. Then:

- a page without `meta.last_page` or `meta.total` is `missing_field`;
- a page with no items before the last page is `list_paging`, not retryable;
- when `meta.total` is lower than the highest total seen in this read, start again from page 1; the third read that sees this is `list_paging`, retryable;
- when the page just read is not the last one and its number is at least twice the `last_page` that page 1 reported, it is `list_paging`, retryable.

**Cursor lists** (`meta.next_cursor`). Ask without `cursor`, then with each `meta.next_cursor` as `cursor`, until it is null. A page without the `next_cursor` key is `missing_field`. An empty cursor, or one already followed, is `list_paging`, not retryable.

**Uploads.** `POST /uploads` with `file_name`, `file_size` and `content_type` returns the Upload Session with, in its attributes, a presigned URL for each part still missing (`presigned_urls`) and the parts the server already has (`completed_parts`). The part size is the session's `part_size`. Each part is PUT to its URL with `Content-Type: application/octet-stream`, without the API token, in the order the server lists the URLs. The `ETag` of each answer is kept exactly as sent, quotes included. Then `POST /uploads/{id}/finalize` with every part in ascending order and `source_metadata` (the caller's values over `duration_seconds`, `resolution_width` and `resolution_height` as null). The content type is an argument the caller must give, sent as it is. No SDK holds a list of file endings: Lakeview says which types it takes.

An upload runs to its end or fails. It has no pause and no callback for its session. If `uploads.start` fails after creating the Upload Session, the error gives its id, or the result returned alongside the error does. Use that id with `uploads.resume` to send the file again. A caller can also create the session with `uploads.createSession`, keep its id and send the file with `uploads.resume`.

An audio track goes the same way through `POST /videos/{id}/audio-track-uploads` and its `/{session}/finalize`, which takes `declared_duration_seconds` and the parts, and no `source_metadata`. Its content type is the caller's argument too.

**Storage requests** (part PUTs). Sent at most 3 times: again after no answer, a 5xx, a 408 or a 429, waiting 100 ms then 200 ms. Any other failure ends at once. A PUT answered without an `ETag` is a failure with that status.

## Not in the cases

These hold for every SDK, but no case here can show them:

- The API token never appears in an error, in debug output or in a log. A presigned URL's query string never does either.
- A storage request never follows a redirect.
- An API error gives the trace id of the answer's `X-Trace-Id` header. An SDK sends no trace id of its own.
- Every API request names the SDK in `User-Agent`, as `lakeview-<language>-sdk/<version>`, where the runtime lets the SDK set it.
- Without a token, or with an empty one, an API request carries no `Authorization` header. The cases always have a token.
- Each of the six writes the API can estimate has a dry run, which sends the same request with `Prefer: dry-run` and returns the cost as one `cost-estimates` record. Its name is the call's name and `DryRun`, in the language's casing (`createSessionDryRun`, `CreateSessionDryRun`, `create_session_dry_run`): `uploads.createSession`, and `retranscribe`, `transcribeAnyway`, `reprocess`, `retryFailed` and `requestCaptionTranslations` on `videos`. `api.json` names the answer as `dry_run_answer`.
- A quota or budget error carries the cost estimate from the document's top-level `meta.cost`, when it can be read.
- Time limits for each try are 3 seconds to connect to the API and 10 seconds to connect to storage. Allow 8 seconds for a GET answer and 30 seconds for any other method. A GET also gets 30 seconds if its path ends in `/export` or starts with `/exports/`. Read the path relative to the API base (`/api/v1`). The query string is not part of the path, so a manifest read with a tier still gets 30 seconds. Lakeview may wait up to 15 seconds to book a meeting bot and up to 10 seconds to set up a live room or add a custom hostname. Creating or resuming an upload can take about 20 seconds. Listing an export's files or joining upload parts can take up to 25 seconds. A time limit the caller sets, where an SDK takes one, holds for every call. A part upload or an API request that carries a file (`multipart/form-data`) has 300 seconds for the whole transfer.
- For calls that normally get 30 seconds, the PHP SDK allows 26 seconds for one try and 29 in all, tries and waits included, because PHP may end a web request after 30 seconds. It leaves out a try that no longer fits.
- The PHP SDK limits the server's wait to 5 seconds. It reads the wait from `meta.retry_after_seconds` or, if absent, the `Retry-After` header. The 5 seconds exclude the SDK's own backoff. A longer server wait would tie up a PHP worker, so the SDK throws at once with `retry_after_seconds` set for the caller. TypeScript, Go and Rust keep waiting because the caller can cancel the wait.
- No case has a server wait over 5 seconds before a retry. At the 300 second ceiling the PHP SDK throws at once. Each SDK's own tests cover those waits.
- A write that carries a file sends the whole file again on every try.

## One rule in every SDK

Where the SDKs once differed, this is the rule. A change to one of them is made here first.

- **Names.** An operation has the name `names.json` gives it, and its dry run that name and `DryRun`. Nothing has a second name.
- **Secrets.** A field is a credential when `api.json` marks it `secret` or `presigned`, in a request as in an answer, and by nothing else: no SDK decides it from a field's name. The mark comes from the spec's `format: password`; a field that should be hidden and is not gets the mark in Lakeview's spec. A marked field stays out of debug output, logs and stack traces. So does whatever can hold one: an answer's `included` can carry a related record with a secret, so it is hidden wherever a record's own secret would be, and it is handed only to a reader that reads it.
- **Errors.** The kinds are the spec's codes, written by the generator. The category is the answer's `meta.category`.
- **Answers.** Outside the frame of a 2xx answer, a field the API always sends reads as empty when absent or null.
- **Nothing beside the core.** An SDK has one method per operation, the upload in parts, the webhook checks of this file, and what connects and reads lists. It exports no API address, reads no request object of a framework or runtime to check a webhook, and adds no second way to read a list where the language has one.
- **Generators.** A generator prints what `api.json` says and keeps no list of names. It stops when two things it prints would get one name. A call that is not a GET and answers with a list is sent once and returns every record at once, never a list that pages; `scripts/read-spec.py` stops on one that pages, on a `FooData` beside a `FooRequest`, and on a query parameter `x` or `x[]` beside `filter[x]`, which a generator may print under one name.

## Adding a case

Write it in the hub, by hand, in the file for its area. Run `scripts/check.sh` there, then the PHP SDK's runner against it: a case is true only once the PHP SDK passes it. A new entry in the Calls table means a new line in every runner, so prefer the calls that are there.
