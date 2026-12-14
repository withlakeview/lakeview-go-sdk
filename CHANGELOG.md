# Changelog

All notable changes to this package are listed here. Releases follow [Semantic Versioning](https://semver.org).

## Unreleased

### Added

- `Video.Meta.AvailableActions`: the actions the Video can take now, each named by the `ID` of a capability. The API always sends it; an answer without it is a `*MissingFieldError`.
- `Folder.Meta.VideosCount`: the Videos directly in a Folder. `Meta` is set on a Folder from `Folders.List` or `Folders.Get`, and nil on one from a write or an include.

### Changed

- `Capabilities.List` returns a `*CapabilitiesListResult` in place of `[]Capability`: the capabilities are in `Data`, and `Meta` holds what the API sends beside them. `Meta.Plan` says whether the Plan has webinars and the Studio; `Meta.TestAccount` is set for a test account's key, with when the account is deleted and the link that keeps it.
- Every id is a `string`, as the API now writes it: `TeamID`, the `ID` of `CreatedBy` and a transcript segment's `ID` were `int64`.
- A map of stages is a plain `map`: `Operation.Progress.Stages`, a processing job's `Stages` and `Video.ProcessingStages` were a `Dict`.
- A Folder's or Field Schema's id is sent as the text it is. An id that was no whole number used to be refused before anything was sent; the API now answers for it.

### Removed

- `Dict`. The API writes an empty map as `{}`, so nothing reads `[]` as one any more.

## [0.2.0] - 2026-12-13

### Added

- `LiveEvents`: create, read, list, update, reschedule and cancel Live Events; add, read, list and delete registrations; make and revoke a Studio guest link. `Create` returns the event itself; an `encoder` event also carries its server address and stream key in `Meta.Ingest`, in that answer only. Spec 0.5.0.
- Constants for the `live_event.scheduled`, `live_event.started`, `live_event.ended`, `live_event.cancelled`, `live_event.replay_ready` and `registration.created` webhook events.

## [0.1.0] - 2026-12-12

### Added

- A typed client for every operation of version 1 of the Lakeview API, under the same resource and method names as the PHP SDK.
- Uploads in parts with progress, pause and resume; audio track uploads.
- Waiting for an Operation at the pace the server asks for.
- Export downloads for one video or the whole library, with unsafe keys refused and expired URLs renewed. A download is limited by silence (60 seconds without a byte), not by its total time.
- `Include` on `Videos.Get` and `Folders.Get`, with typed access to the included records.
- Lists as iterators over every page, page-numbered and cursor.
- Errors that work with `errors.Is` and `errors.As`: one kind for each API error code, and typed errors for the SDK's own failures. A validation error names every field that failed.
- Every id as a string, and a constant for each status and each other closed set of values, such as `VideoStatusReady`.
- Retries of what is safe to retry, with one idempotency key for all tries of a write, or your own key on `LiveStreams.Reserve` and `Screenings.Create`. A redirect is never followed.
- An `X-Trace-Id` on every API request, set through the context or made fresh for each call, and readable on API errors.
- Webhook signature checks: `VerifyWebhookSignature` and the `net/http` wrapper `WebhookHandler`.
