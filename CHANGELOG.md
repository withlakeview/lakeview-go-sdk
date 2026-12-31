# Changelog

All notable changes to this package are listed here. Releases follow [Semantic Versioning](https://semver.org).

## [0.8.2] - 2026-12-31

### Added

- Set `ReplaceVideoID` in `Uploads.CreateSession` to replace a Video's Source. The Upload Session's purpose is `replace_source`. Only the change in size counts against your storage Quota.
- An Export can skip a Video with the reason `trim_pending`. Read the Export again once the Video's cut plays.

### Fixed

- The agent guide now explains that since 0.6.0, `VerifyWebhook` refuses deliveries without `Lakeview-Signature` by default.

## [0.8.1] - 2026-12-30

0.8.1 reads answers from older Lakeview servers. A field an older Lakeview does not send yet reads as the Go zero value instead of failing the call with `ErrMissingField`. A Video's `SearchListing` is then `false` and an Export Manifest's `Skipped` is empty. Only an answer without required `data`, a resource without `id` or `attributes`, or a list page without its paging fields still fails for a missing field.

### Fixed

- A write that returns a Video without `search_listing` now returns the Video. Do not repeat the write to get that field.
- Writes and Export reads now have 30 seconds per try by default. If Lakeview never answers, a write now takes about 90 seconds to fail instead of about 25 (three 30-second tries plus waits). Set a context deadline for a shorter limit. Requests carrying a file still have 300 seconds.

## [0.8.0] - 2026-12-30

One rule in every Lakeview SDK for dry runs, uploads and error categories. Five lines start with "Breaking"; each says what to change.

The deployed Lakeview does not yet send a Video's `search_listing` or `search_markup`. Without `search_listing`, every read or write that returns a Video fails with `lakeview.ErrMissingField`. This includes `Videos.Get` and `Videos.Update`. One Video without that field makes the whole page fail in `Videos.List`.

A write may still have taken effect. When an upload returns a Video without `search_listing`, the SDK reports the error after Lakeview has created the Video.

Use 0.8.1, which reads a missing `search_listing`, `search_markup` or `skipped` as empty and works with any Lakeview, or stay on 0.6.0 until Lakeview sends these fields (see 0.7.0 below).

### Changed

- Breaking: a dry run is named after its call. `Uploads.PreviewCreateSession` is `Uploads.CreateSessionDryRun`, and on `Videos`, `PreviewReprocess`, `PreviewRetranscribe`, `PreviewTranscribeAnyway`, `PreviewRetryFailed` and `PreviewRequestCaptionTranslations` are `ReprocessDryRun`, `RetranscribeDryRun`, `TranscribeAnywayDryRun`, `RetryFailedDryRun` and `RequestCaptionTranslationsDryRun`. The arguments and the answer are the same.
- Breaking: `Uploads.Start` and `AudioTracks.Upload` take the file's content type as an argument, after the file path: `Uploads.Start(ctx, path, lakeview.VideoMimeTypeVideoMp4, options)` and `AudioTracks.Upload(ctx, videoID, path, lakeview.AudioTrackMimeTypeAudioMpeg, durationSeconds)`. The SDK no longer reads a type from the file ending, and `UploadOptions.ContentType` is gone. An empty content type is refused with `ErrInvalidArgument`; any other is sent as it is, and Lakeview says whether it takes it.
- Breaking: `UploadOptions.OnProgress` returns nothing (was `bool`), and an upload can no longer be paused from it. Cancel the context to stop an upload. `Uploads.Resume` continues it with the session id from the result beside the error, or from `Uploads.CreateSession` when you need the id before the first part goes up.
- Breaking: `Error.Category` is the answer's `meta.category` and nothing else. An error answer without it has an empty `Category`; before, the SDK filled in a category of its own for the code. Lakeview sends the category on every error.

### Added

- A Video has `SearchListing`, the switch that lets search engines list it, and `SearchMarkup`, the schema.org `VideoObject` and the key moments a page that embeds the Video prints, or `nil` while the Video is not listed. `Videos.Update` takes `SearchListing`; only the owner or an admin may send it.

### Removed

- Breaking: `DefaultBaseURL`. A client without `WithBaseURL` still uses Lakeview's address; write the address yourself if you need it.

## [0.7.0] - 2026-12-30

The videos an Export skipped, and the error kind for the Overage limit.

This version needs a Lakeview that sends `skipped` in an Export Manifest, and Lakeview does not send it yet. Until it does, `Exports.Get` for a finished Export and `Exports.ManifestForVideo` fail with error kind `lakeview.ErrMissingField`. Use 0.8.1, which reads a missing `skipped` as empty, or stay on 0.6.0 for exports until Lakeview sends it.

### Added

- `Skipped` on an Export Manifest: each video whose requested files were refused on this read, with its `VideoID`, `Title` and `Reason` (`video_archived`, `no_edition` or `video_deleted`), each with a doc comment.
- `ErrOverageLimitReached`, the kind of a 402 error answer (category `quota`): the action would pass the most Overage the plan allows in a billing period. Lakeview support can raise that limit, or it resets with the next period.

## [0.6.0] - 2026-12-29

A webhook delivery without `Lakeview-Signature` is now refused by default. See the line that starts with "Breaking".

### Changed

- Breaking: `VerifyWebhook` now refuses deliveries without `Lakeview-Signature` by default. `RequireTimestamp` is deprecated because the default already requires a timestamp. If a proxy drops `Lakeview-Signature` or your test fixtures use only `Signature`, pass `WebhookCheck{AllowMissingTimestamp: true}` until you fix the proxy or fixtures. This option will be removed in a later release.

## [0.5.0] - 2026-12-28

Your own idempotency key, a registrant's link again, deleting a viewer, and more time for a call that finishes an upload. One type changed; see the line that starts with "Breaking".

### Added

- `WithIdempotencyKey` gives a write your own idempotency key, so the same call made again, from another process too, is not applied twice.
- `LiveEvents.SendRegistrationLink` emails a registrant their join link again. `Viewers.Delete` removes one person from the record of who watched.
- `Operation.Relationships`: with `Include: []string{"subject"}`, the id of the Video the work is for.
- `RegistrationLimit` on a Live Event, and `ParticipantsTold` when a meeting is booked: you confirm that the people in the call know that it is recorded and shown live.
- `AllowsDownload` on `VideosCreateWatchLinkParams` and `FoldersCreateShareLinkParams`: anyone who has the link can also save the source file. It is off unless you set it, and needs a paid plan. Every Watch Link and Folder Share Link the API returns has the field.
- `Videos.UpdateWatchLink` and `Folders.UpdateShareLink` turn downloads on or off for an existing link. Its address stays the same.

### Fixed

- A call that finalizes an upload or replaces a Video's Source now has 30 seconds for its answer instead of 8. Lakeview can take 25 seconds to finalize a large file, and the SDK could report a failure although the Video was made. The time limit of a client you set with `WithHTTPClient` still holds for every call.

### Changed

- Breaking: `OperationDocument.Included` is a `[]Video` instead of a list of maps.
- `MeetingURL` and `ImportsCreateFromURLParams.URL` are hidden when the params are printed: a meeting link can hold the passcode, and an import address its signature.

## [0.4.0] - 2026-12-26

Event Files, a planned length for events, preparing a live stream early, and a webhook check that refuses an old delivery. One error kind is gone; see "Removed".

### Added

- `VerifyWebhook` checks a delivery by its `Lakeview-Signature` header (`TimestampedSignatureHeader`), which carries the time of sending and a signature over that time and the body. A delivery that has it passes only on that signature, and only while its time is within 5 minutes of the clock (`WebhookCheck.Tolerance`), so a captured delivery cannot be sent again later. A delivery without it passes on `Signature` alone unless `WebhookCheck.RequireTimestamp` is set. `VerifyWebhookSignature` is unchanged: it checks `Signature` alone and gives no protection against a replay.
- `LiveStreams.Prepare` asks Lakeview to prepare a scheduled stream for its encoder now instead of 30 minutes before its start, so the encoder can connect early. It returns the Live Stream.
- `LiveStream.Preparation` and `LiveStreamCredential.Preparation`: `state` (`not_prepared`, `preparing`, `ready` or `unable`), `reason` and `prepares_at`, as the API sends them, or nil once the stream has a feed or ended, and for a stream on a server that needs no preparing.
- `ErrUploadSizeUnverified`, in the `server` category: storage could not report the size of an uploaded file, so the Upload Session failed; start a new upload.
- `ExpectedViewers` on `LiveEventsCreateParams`, `LiveEventsRescheduleParams` and `LiveStreamsMeetingParams`: the expected number of concurrent viewers, up to your Team's realtime limit.
- `LiveStream.IngestServerURL` and `LiveStreamCredential.IngestServerURL`: the RTMP server address to enter in your encoder. Read it again after moving the scheduled start.
- `RecordingSource` on `LiveStreamBridge` and `LiveStreamCredentialBridge`: which recording the replay came from. `OperationError.Message`: a short explanation for the customer.
- `RestreamDestination.Delivery` (`applied`, `pending` or `refused`): whether Lakeview's current settings for the destination reached the live server, and `RestreamDestination.DeliveryRefusal` (`stale`, `too_many_destinations` or nil), the reason for a refusal.
- Event Files, the PDFs an event shares with its viewers: `LiveEvents.Files`, `AddFile`, `ShareFile`, `ReplaceFile` and `DeleteFile`. Their error kinds are `ErrLiveEventNotLive`, `ErrEventFileWrongType`, `ErrEventFileTooLarge`, `ErrEventFileLimitReached`, `ErrEventFileInfected` and `ErrEventFileCheckUnavailable`.
- `LiveEvent.EmbedOnly`, and `ExternalID` on a registration.
- `PlannedMinutes` on `LiveEventsCreateParams`, `LiveEventsRescheduleParams` and `LiveEvent`: how long you plan the event to last. It sets the end of the entry in registrants' calendars.
- The `registration.cancelled` webhook event.

### Changed

- A request that carries a file, such as captions, now has 300 seconds for its answer instead of 8. The time limit of a client set with `WithHTTPClient` still holds for every request.
- `LiveEvents.DeleteRegistration`: removing a registration works however the person registered. Before the event starts, Lakeview now emails them that it is cancelled, unless they were added with `Notify` false.

### Removed

- BREAKING: `ErrLiveDisabled` is gone. The API no longer returns the code `live_disabled`; an error that still carried it would have the kind `ErrUnknown`.

## [0.3.0] - 2026-12-16

The SDK is cut to its core and follows version 0.7.0 of the API description. Everything but connecting, sending with retries, the one error type, paging, the multipart upload and the webhook signature check is generated from the API description, and every generated method is one request of the API. Most programs written for 0.2.0 need changes; each line below says what to change.

### Changed

Errors

- BREAKING: every error is a `*Error`. `APIError`, `TransportError`, `StorageError`, `MissingFieldError`, `ListPagingError` and `InvalidArgumentError` are gone; their fields are on `Error` (`Field` for a missing field, `Err` for the cause). Change `errors.As` targets to `*lakeview.Error`; `errors.Is` with a `Kind` such as `ErrResourceNotFound` works as before. `APIErrorEntry` is `ErrorEntry`.

Ids and maps

- BREAKING: every id is a `string`, as the API now writes it. `TeamID` on every resource, the `ID` of a `created_by` and a transcript segment's `ID` (also in `VideosCorrectTranscriptParamsSegment`) were `int64`. A Folder's or Field Schema's id is sent as text.
- BREAKING: a map of stages is a plain `map`. `Operation.Progress.Stages`, `ProcessingJob.Stages` and `Video.ProcessingStages` were a `Dict`; read them as maps. `Dict` is gone.

What a call returns

- BREAKING: an answer with nothing beside its record is the record itself. `Exports.Create` and `Exports.Get` return `*ExportOperation`, the `Imports` calls `*ImportOperation`, `LiveEvents.Create` `*LiveEvent`, `Uploads.CreateSession`, `Uploads.ResumeSession` and `AudioTracks.CreateUpload` `*UploadSession`, `Videos.ReplaceSource` `*OperationDocument`, and `Videos.RequestCaptionTranslations` `[]CaptionTranslation`. Their `...Document` and `...Result` types are gone.
- BREAKING: what was in an answer's `Meta` is on the record. `Operation.PollAfterSeconds`, `Operation.Partial`, `Operation.Cost` and `Operation.PreservedCaptionCount` replace `OperationDocument.Meta` and `ReplaceSourceOperationMeta`; `ExportOperation.PollAfterSeconds` and `ExportOperation.Manifest`, and `ImportOperation.PollAfterSeconds`, replace the meta of an export and an import. The cost that came with `Videos.RequestCaptionTranslations` is no longer sent; ask for it first with `Videos.PreviewRequestCaptionTranslations`.
- BREAKING: `Folders.Get` returns a `*FolderDocument` (was `*FoldersGetResult`). The counts are in the Folder's own `Meta`: `Folder.Meta.VideosCount` and `Folder.Meta.SubfoldersCount`.
- BREAKING: a Live Event's `Ingest` is a field of the event (was `Meta.Ingest` of the answer), set only on the answer that creates an `encoder` event.
- BREAKING: an Upload Session's plan is in its attributes: `UploadSession.PresignedURLs` and `UploadSession.CompletedParts`. `UploadSessionDocument` and `UploadPlan` are gone.
- BREAKING: a preview (`PreviewReprocess`, `PreviewRetranscribe` and the like) returns a `*CostEstimate` in place of `*OperationCost`. The fields have the same names.
- BREAKING: `Capabilities.List` returns one `*Capability` (was `[]Capability`): `Actions` holds what was the list, `Plan` says whether the Plan has webinars and the Studio, and `TestAccount` is set for a test account's key. The types of an action are named `CapabilityAction...` (`CapabilityAbility` is `CapabilityActionAbility`, and so on).
- BREAKING: `Search.Query` returns a `*Search`: `Moments` (was `Data`), `IndexStatus` (a `SearchIndexStatus`) and `Overage` (a `bool`). `Count` and `RequestID` are gone; use `len(Moments)`.
- BREAKING: an export manifest's objects are `ExportManifestObject` (was `ExportObject`), and their `Kind` has its own type with constants.
- BREAKING: `OperationResult.Partial`, `Stages`, `Renditions` and `Assets` are plain values, no longer pointers.

Lists

- BREAKING: the method for one page of a list is `ListPage` (was `Page`) on `Videos`, `Folders`, `LiveEvents`, `LiveStreams` and `Screenings`, and the page types are `VideosListPage`, `FoldersListPage` and so on. A page's meta is `PagesMeta` (was `PageMeta`, and `VideosPageMeta` for Videos). `ReadyTotal` is gone from the Videos list; the API no longer sends it.
- BREAKING: `VideosListParams.Status` is a `*string` (was `*VideoStatus`): write `lakeview.Ptr("ready")`.
- A filter that takes several values (`Tags`, `Origin`, `CustomFieldsMissing`, `Tiers`) is still a list. It is now sent as one comma-separated value, which is what the API reads, and an empty list is left out.

Related records

- BREAKING: `Include` is a list of relationship names: `[]VideoInclude` on the Video calls, `[]FolderInclude` on `Folders.Get`, `[]UploadInclude` on `Uploads.Finalize`, and a `[]string` where the API knows one name only. The old `Include...` constants are gone; use `VideoIncludeFolder`, `FolderIncludeSubfolders` and the like.
- BREAKING: the included records are read from the answer's `Included`, a list in which each entry has the field for its kind set (`Folder`, `Video`, `Rendition`, ...). The accessors `Subfolders()`, `Videos()`, `IncludedFolder()`, `Renditions()`, `Assets()`, `AudioTracks()` and `LatestProcessingJob()` are gone.
- BREAKING: every call whose answer can carry related records takes a params struct for `Include`, so these gained an argument: `Operations.Get` and `Operations.Cancel` (`OperationsGetParams`, `OperationsCancelParams`), `Videos.Archive`, `Videos.Reprocess`, `Videos.RetryFailed`, `Videos.TranscribeAnyway` and their previews. Pass the empty struct, such as `lakeview.OperationsGetParams{}`, to keep what you had.

Names of types

- BREAKING: who made a record is a `*Maker` with a `MakerType` (was `CreatedBy` and `CreatedByType`).
- BREAKING: a webhook subscription is a `WebhookSubscription`, with constants such as `WebhookSubscriptionVideoCreated`: `WebhookEndpointsCreateParams.Subscriptions` and `WebhookEndpointsUpdateParams.Subscriptions` were a `[]string`.
- BREAKING: a set of words the API lists for one field is named after the type and field that hold it. `LinkStatus` is `WatchLinkStatus`, `HLSLinkStatus`, `FolderShareLinkStatus`, `CreatedWatchLinkStatus` or `CreatedFolderShareLinkStatus`; `OverageBudgetState` is `TeamOverageBudgetState` or `TeamUsageBudgetState`; an export's and import's status is `ExportOperationStatus` and `ImportOperationStatus` (was `OperationStatus`); a Live Stream credential has `LiveStreamCredentialStatus` and `LiveStreamCredentialFeederKind`; `ExportsCreateParams.Tiers` is a `[]ExportsCreateParamsTier`. The words themselves are unchanged.
- BREAKING: `VideosRetranscribeParams.Language` is a `Nullable[VideosRetranscribeParamsLanguage]` (was `Nullable[string]`): write `lakeview.Value(lakeview.VideosRetranscribeParamsLanguage("it"))` or use a constant.
- BREAKING: `UploadOptions.ContentType` is a `VideoMimeType` (was `string`) and `UploadOptions.SourceMetadata` is an `UploadsFinalizeParamsSourceMetadata` (was a `map[string]any`).

### Added

- A struct that holds a credential never prints it with `fmt`, whatever the verb; `[hidden]` stands in its place: a `TestAccount`'s token, claim link and MCP command, a stream key, a webhook signing secret, the addresses of a `Playback` and a `LivePlayback`, a watch, share, HLS, join or guest link. The field itself still holds the real value, and `encoding/json` writes it, also in a JSON log. The API description marks these fields; the SDK keeps no list of names.
- `Video.Meta.AvailableActions`: the actions the Video can take now, each named by the `ID` of a capability.
- `Folder.Meta.VideosCount`: the Videos directly in a Folder, also on a listed Folder.
- `Include` on the calls that create, update, move or list Videos and Folders, and on `Uploads.Finalize`.

### Removed

- BREAKING: `Operations.Wait`, `WaitOption`, `WithMaxPolls`, `DefaultMaxPolls` and the errors `ErrOperationFailed`, `ErrOperationTimedOut` and `ErrUnexpectedOperationStatus`. Read the Operation again with `Operations.Get` until its `Status` is final, waiting `PollAfterSeconds` between reads.
- BREAKING: `Exports.Video`, `Exports.Library`, `ExportOptions`, `ExportProgress`, `ExportResult` and the errors `ErrExportManifestMissing`, `ErrExportObjectMissing` and `ErrUnsafeExportKey`. `Exports.ManifestForVideo` and `Exports.Get` give the URLs; download them yourself, and check each object's `Key` before you use it as a file path.
- BREAKING: `WithTraceID`, `TraceIDHeader` and the trace id the SDK sent. `Error.TraceID` is the id of the answer.
- BREAKING: `WebhookHandler`, `WebhookEvents` and the `Event...` constants. Call `VerifyWebhookSignature` in your own handler; the event names are the `WebhookSubscription...` constants.
- BREAKING: the second names for one request. `Uploads.Preview` (use `Uploads.PreviewCreateSession`), `Folders.TopLevel` and `Folders.Inside` (use `Folders.List` with `ParentID`), `Screenings.RevokeHLSLink` (use `Videos.RevokeWatchLink` with the HLS Link's id: an HLS Link is revoked the same way as a Watch Link).
- BREAKING: `IdempotencyKey` on `LiveStreamsReserveParams` and `ScreeningsCreateParams`. Every write still carries a fresh key, shared by its tries.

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
