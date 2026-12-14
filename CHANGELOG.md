# Changelog

All notable changes to this package are listed here. Releases follow [Semantic Versioning](https://semver.org).

## Unreleased

The SDK is cut to its core. Everything but connecting, sending with retries, the one error type, paging, the multipart upload and the webhook signature check is generated from the spec, and every generated method is one request of the API.

### Changed

- BREAKING: every error is a `*Error`. `APIError`, `TransportError`, `StorageError`, `MissingFieldError`, `ListPagingError` and `InvalidArgumentError` are gone; their fields are on `Error`, and `errors.Is` with a `Kind` works as before. `APIErrorEntry` is `ErrorEntry`.
- BREAKING: methods are named after their one request. `Uploads.Create` is `Uploads.CreateSession`, `Exports.Start` is `Exports.Create`, a list's page method is `ListPage` (was `Page`), and an Audio Track upload is `AudioTracks.CreateUpload` and `AudioTracks.FinalizeUpload`.
- BREAKING: an Upload Session's plan is in its attributes: `UploadSession.PresignedURLs` and `UploadSession.CompletedParts`. `UploadSessionDocument` and `UploadPlan` are gone.
- BREAKING: a preview returns a `*CostEstimate`, the model the spec names for a dry run, in place of `*OperationCost`.
- BREAKING: a query parameter is sent as the spec writes it. A filter that takes several values (`Tags`, `Origin`, `CustomFieldsMissing`, `Tiers`) is one comma-separated string, and `VideosListParams.Status` is a string.
- BREAKING: `Include` is a `[]string` of relationship names on every operation whose answer can carry related records, and the records are read from the answer's `Included`. The `Include...` constants and the accessors (`Subfolders()`, `Videos()`, `IncludedFolder()`, `Renditions()` and the like) are gone.
- BREAKING: `UploadOptions.ContentType` is a `VideoMimeType` and `UploadOptions.SourceMetadata` is an `UploadsFinalizeParamsSourceMetadata`.
- BREAKING: `Capabilities.List` returns a `*Capability`: `Actions`, `Plan` (whether the Plan has webinars and the Studio) and `TestAccount` (set for a test account's key).
- BREAKING: a Live Event's `Ingest` is a field of the event, set only on the answer that creates an `encoder` event.
- BREAKING: an inline shape or set of words is named after the type and field that hold it, such as `VideoCreatedByType`. The shared names (`CreatedBy`, `CreatedByType` and the like) are gone.
- Every id is a `string`, as the API now writes it: `TeamID`, the `ID` of `CreatedBy` and a transcript segment's `ID` were `int64`.
- A map of stages is a plain `map`: `Operation.Progress.Stages`, a processing job's `Stages` and `Video.ProcessingStages` were a `Dict`.
- A Folder's or Field Schema's id is sent as the text it is.

### Added

- `Video.Meta.AvailableActions`: the actions the Video can take now, each named by the `ID` of a capability.
- `Folder.Meta.VideosCount`: the Videos directly in a Folder.

### Removed

- BREAKING: `Operations.Wait`, `WithMaxPolls`, `DefaultMaxPolls` and the operation errors. Read the Operation again with `Operations.Get` until its status is final.
- BREAKING: `Exports.Video`, `Exports.Library`, `ExportOptions` and the export errors. `Exports.ManifestForVideo` and `Exports.Get` give the URLs; download them yourself.
- BREAKING: `WithTraceID`, `TraceIDHeader` and the trace id the SDK sent. `Error.TraceID` is the id of the answer.
- BREAKING: `WebhookHandler`, `WebhookEvents` and the `Event...` constants. `VerifyWebhookSignature` stays.
- BREAKING: `Uploads.Preview` (use `Uploads.PreviewCreateSession`), `Folders.TopLevel` and `Folders.Inside` (use `Folders.List` with `ParentID`), and every other second name for one request.
- BREAKING: `IdempotencyKey` on `LiveStreamsReserveParams` and `ScreeningsCreateParams`. Each write still carries a fresh key, shared by its tries.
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
