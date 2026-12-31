---
name: lakeview-go-sdk
description: 'Use when writing Go that calls Lakeview through the `github.com/withlakeview/lakeview-go-sdk` module: uploading a video, listing or changing videos and folders, polling an Operation, previewing what a call costs, live streams, exports, stats, or verifying a Lakeview webhook signature. Also when Go code imports that module or a task says to use the Lakeview SDK from Go. Do NOT use for the PHP, TypeScript or Rust SDKs, or for raw HTTP calls to /api/v1 without the SDK.'
license: MIT
metadata:
  author: withlakeview
---

# Lakeview Go SDK

`github.com/withlakeview/lakeview-go-sdk` (package `lakeview`) is the typed client for Lakeview's `/api/v1`, generated from the API's spec: every method is one request of the API. The only calls that do more are `Uploads.Start`, `Uploads.Resume` and `AudioTracks.Upload`, which send a file in parts. The SDK does not poll, wait or download for you. It needs Go 1.24+ and uses the standard library only. Every method takes a `context.Context` first and stops when it is cancelled. Import it as `lakeview "github.com/withlakeview/lakeview-go-sdk"`.

## Client setup

```go
client := lakeview.New(os.Getenv("LAKEVIEW_API_TOKEN"))
// Options come after the token:
//   lakeview.WithBaseURL("http://localhost:8000/api/v1")  API address, version included
//   lakeview.WithHTTPClient(c)          *http.Client for API calls (default: 8 s per answer, 30 s to finalize an upload or replace a Source, no redirects)
//   lakeview.WithStorageHTTPClient(c)   *http.Client for the parts of an upload
```

The client's services are fields: `APITokens`, `Assets`, `AudioTracks`, `Capabilities`, `Exports`, `FieldSchemas`, `Folders`, `Imports`, `LiveEvents`, `LiveStreams`, `Operations`, `Renditions`, `Screenings`, `Search`, `Stats`, `Team`, `TestAccounts`, `Uploads`, `Videos`, `Viewers`, `WebhookEndpoints`. Names follow Go spelling: `APITokens`, `HLSLinks`, `CreateFromURL`.

Rules that hold everywhere:

- Every id is a `string`, in answers and in requests. An id from one answer goes into the next call as it is.
- In an answer, a field the API may leave out or send as null is a pointer, slice or map, and nil then.
- If Lakeview leaves out a field it normally sends or sends it as null, the field reads as its Go zero value. A Video's `SearchListing` then reads as `false` and an Export Manifest's `Skipped` has length zero.
- In a params struct, a required field is a plain value; an optional field is a pointer, slice or map, left out while nil (`lakeview.Ptr(v)` makes the pointer). A field that can also be cleared is a `lakeview.Nullable[T]`: zero value leaves it out, `lakeview.Value(v)` sends a value, `lakeview.Null[T]()` sends null.
- A closed set of values in an answer has its own string type with constants, such as `lakeview.VideoStatusReady`. A value the API adds later is read as it is.
- A filter that takes several values is a list, such as `Tags: []string{"demo", "launch"}` or `Origin: []lakeview.VideoOrigin{lakeview.VideoOriginLive}`. It is sent as one comma-separated value, and an empty list is left out.
- `Include` on a params struct names the related records to send along, such as `Include: []lakeview.VideoInclude{lakeview.VideoIncludeFolder}` (a `[]string` where the API knows one name only); they arrive in the answer's `Included`, each entry with one typed field set (`Folder`, `Video`, `Rendition`, ...).
- A struct that holds a credential (`TestAccount.Token`, a stream key, a signing secret, a playback address) prints `[hidden]` in its place with `fmt`; the field holds the real value, and `encoding/json` writes it.
- Every failure is a `*lakeview.Error`. Bad input to the SDK itself has the kind `ErrInvalidArgument` and fails before anything is sent.

## No token yet: test accounts

`TestAccounts.Create` needs no token:

```go
account, err := lakeview.New("").TestAccounts.Create(ctx)
if err != nil {
	return err
}
client := lakeview.New(account.Token)
fmt.Println("Keep this account:", account.ClaimURL, "until", account.ExpiresAt)
```

A test account lasts 12 hours. Its videos carry a TEST mark and play only in embeds on localhost. Opening `ClaimURL` keeps it as a free team; otherwise it is deleted with its videos. `account.MCPURL` and `account.ClaudeMCPAdd` connect it to an MCP client.

## Uploads

`Uploads.Start` creates the Upload Session, sends the parts and finalizes it. It takes a file path and the file's content type; nothing is read from the file's name.

```go
upload, err := client.Uploads.Start(ctx, "intro.mp4", lakeview.VideoMimeTypeVideoMp4, lakeview.UploadOptions{
	FolderID: "", // optional: the folder to put the video in
	OnProgress: func(progress lakeview.UploadProgress) {
		fmt.Printf("%d of %d bytes\n", progress.BytesUploaded, progress.TotalBytes)
	},
})
if err != nil {
	if upload != nil {
		// The session exists: continue later with
		// client.Uploads.Resume(ctx, upload.Session.ID, "intro.mp4", lakeview.UploadOptions{})
		log.Println("upload stopped in session", upload.Session.ID)
	}
	return err
}
fmt.Println(upload.Video.ID)
```

- The content type is a `lakeview.VideoMimeType` (`VideoMimeTypeVideoMp4` and the other constants), sent as it is; an empty one is `ErrInvalidArgument`.
- `UploadOptions` fields: `SourceMetadata` (a `lakeview.UploadsFinalizeParamsSourceMetadata`), `FolderID`, `OnProgress`.
- `UploadResult` has `Session UploadSession` and `Video *Video`. An upload runs to its end or fails; it has no pause, so cancel `ctx` to stop it. On a failure after the session exists the result comes back beside the error with `Video` nil, so `Uploads.Resume(ctx, sessionID, path, options)` can continue it. To hold the session id before any part goes up, call `Uploads.CreateSession` and then `Uploads.Resume` with its id.
- Other upload calls: `Uploads.Get(ctx, sessionID)`, `Uploads.Cancel(ctx, sessionID)`, `Uploads.CheckDuplicate(ctx, lakeview.UploadsCheckDuplicateParams{ContentHash: sha256Hex})`. The single requests exist too: `CreateSession`, `ResumeSession`, `Finalize`; a session's `PresignedURLs` and `CompletedParts` are the plan of its parts.
- Import from a URL instead: `Imports.CreateFromURL(ctx, lakeview.ImportsCreateFromURLParams{URL: url})`, then poll `Imports.Get(ctx, id)` (its `Status` is an `ImportOperationStatus`, its `VideoIDs` the new videos); `Imports.Retry(ctx, id)` retries one that failed.
- An audio track: `AudioTracks.Upload(ctx, videoID, path, lakeview.AudioTrackMimeTypeAudioMpeg, durationSeconds)`.

### Waiting for the video

An upload returns once the file is in; Lakeview then processes it. Poll the video until it leaves `pending` and `processing`:

```go
video, err := client.Videos.Get(ctx, videoID, lakeview.VideosGetParams{})
for err == nil && (video.Status == lakeview.VideoStatusPending || video.Status == lakeview.VideoStatusProcessing) {
	time.Sleep(2 * time.Second)
	video, err = client.Videos.Get(ctx, video.ID, lakeview.VideosGetParams{})
}
if err != nil {
	return err
}
fmt.Println(video.Status) // ready, failed, rejected, ...
```

In a server, the `video.updated` webhook avoids the polling: the video is ready when `data.attributes.status` is `ready`, and `data.id` is its ID. Every later change to the video sends `video.updated` too, so handle repeats. `processing.completed` carries the processing job, not the video's ID.

## Operations

Long work (reprocess, retry failed, replace source) returns an `*OperationDocument`. Read it again with `Operations.Get` until its status is final:

```go
started, err := client.Videos.Reprocess(ctx, videoID, lakeview.VideosReprocessParams{})
if err != nil {
	return err
}
operation := &started.Operation
for operation.Status == lakeview.OperationStatusQueued || operation.Status == lakeview.OperationStatusRunning {
	wait := 2 * time.Second
	if operation.PollAfterSeconds != nil {
		wait = time.Duration(*operation.PollAfterSeconds) * time.Second
	}
	time.Sleep(wait)
	read, err := client.Operations.Get(ctx, operation.ID, lakeview.OperationsGetParams{})
	if err != nil {
		return err
	}
	operation = &read.Operation
}
if operation.Status != lakeview.OperationStatusSucceeded {
	return fmt.Errorf("operation %s ended %s", operation.ID, operation.Status)
}
```

- `Operation` has `Status`, `StatusReason`, `Progress`, `Result`, `Error`, `PollAfterSeconds`. `Operations.Cancel(ctx, id, lakeview.OperationsCancelParams{})` cancels one.
- Statuses: `OperationStatusQueued`, `Running`, `Succeeded`, `Failed`, `Cancelled`.

## Cost previews (dry runs)

Before work that uses metered quota, ask what it would cost. A method that ends in `DryRun` sends the same request as a dry run: it changes nothing and returns a `*lakeview.CostEstimate`. They are `Uploads.CreateSessionDryRun`, `Videos.ReprocessDryRun`, `Videos.RetryFailedDryRun`, `Videos.RetranscribeDryRun`, `Videos.TranscribeAnywayDryRun` and `Videos.RequestCaptionTranslationsDryRun`, each with the arguments of its call.

```go
cost, err := client.Videos.ReprocessDryRun(ctx, videoID, lakeview.VideosReprocessParams{})
if err != nil {
	return err
}
if cost.Verdict == "denied" {
	return fmt.Errorf("reprocess would be refused")
}
for _, meter := range cost.Meters {
	fmt.Println(meter.Meter, meter.EstimatedQuantity, meter.Unit)
}
fmt.Println(cost.WouldIncurOverage, cost.WouldCrossBudget)
```

`Verdict` is `allowed`, `allowed_with_overage` or `denied`. A quota or budget error carries the same estimate in `Error.Cost`.

## Errors

Every error the SDK makes is a `*lakeview.Error`. Its `Kind` is itself an error, so `errors.Is` tells the kinds apart; `errors.As` gives the details.

```go
video, err := client.Videos.Get(ctx, videoID, lakeview.VideosGetParams{})
if errors.Is(err, lakeview.ErrResourceNotFound) {
	return nil
}
var failure *lakeview.Error
if errors.As(err, &failure) {
	log.Println(failure.Status, failure.Code, failure.Detail, "trace id:", failure.TraceID)
	for _, entry := range failure.Errors {
		log.Println(entry.Pointer, entry.Parameter, entry.Detail) // one per failed field
	}
	return err
}
if err != nil {
	return err
}
fmt.Println(video.Title)
```

- `*Error` fields: `Kind`, `Code` (the API's error code as sent, known or not), `Status`, `Category`, `Title`, `Detail`, `Remediation`, `DocsURL`, `Retryable`, `RetryAfterSeconds *int`, `Cost *OperationCost`, `TraceID`, `Errors []ErrorEntry`, `Field`, `Err`.
- API kinds include `ErrValidationFailed`, `ErrResourceNotFound`, `ErrUnauthenticated`, `ErrForbidden`, `ErrMissingAbility`, `ErrRateLimited`, `ErrConflict`, `ErrIdempotencyKeyReused`, `ErrIdempotencyConflictInFlight`, `ErrStorageQuotaExceeded`, `ErrFeatureNotOnPlan`, `ErrAllowanceExceeded`, `ErrOverageBudgetExceeded`, `ErrOverageLimitReached`, `ErrServiceUnavailable`, `ErrServerError`, and `ErrUnknown` for a code this version does not know.
- SDK kinds: `ErrTransport` (no answer from the API), `ErrStorage` (a part of an upload failed for good), `ErrListPaging`, `ErrMissingField` (`Field` names the missing `data`, resource `id`, resource `attributes` or paging field), `ErrInvalidArgument`.
- Categories: `lakeview.CategoryInvalidRequest`, `CategoryAuthentication`, `CategoryAuthorization`, `CategoryRateLimit`, `CategoryQuota`, `CategoryProvider`, `CategoryServer`.
- A cancelled context comes back as the context's own error, with no Kind.

## Retries, trace ids and idempotency

- A request is sent up to 3 times: again when the API marks the error retryable (a 429, or a 5xx that says nothing) or no answer arrives. Waits are 250 ms, then 500 ms, plus what the server asks (at most 300 s) and, when it asks, up to 1 s more at random. Only the last failure is returned. Do not wrap calls in your own retry loop.
- Every write gets a fresh idempotency key shared by its tries, so a retry never applies a change twice. To repeat a write safely from a new call or another process, give it your own: `client.Videos.Delete(lakeview.WithIdempotencyKey(ctx, "remove-"+videoID), videoID)` (1 to 255 printable ASCII characters). One key is for one write; the uploads in parts are several and refuse it.
- The SDK sends no trace id. A failed call has the answer's `X-Trace-Id` in `Error.TraceID` and in its message: quote it to support.

```go
if _, err := client.Videos.Get(ctx, videoID, lakeview.VideosGetParams{}); err != nil {
	var failure *lakeview.Error
	if errors.As(err, &failure) {
		log.Println("quote to support:", failure.TraceID)
	}
	return err
}
```

## Lists and pagination

A list method returns an `iter.Seq2[T, error]`. An error arrives as the second value; stop there.

```go
for video, err := range client.Videos.List(ctx, lakeview.VideosListParams{Status: lakeview.Ptr("ready")}) {
	if err != nil {
		return err
	}
	fmt.Println(video.ID, video.Title)
}
```

- A page-numbered list is read whole before the first item comes out (a list that shrinks while read is read again; an item seen twice is kept once). If it never settles, the error has the kind `ErrListPaging`.
- Cursor lists (`Stats.DailyRows`, `Stats.LiveRows`, `Stats.Viewers`, `LiveEvents.List`, `LiveEvents.Registrations`) are read page by page as you range.
- For one page and its meta use the method with `Page` at the end of its name:

```go
page, err := client.Videos.ListPage(ctx, lakeview.VideosListParams{}, 1)
if err != nil {
	return err
}
fmt.Println(len(page.Data), "of", page.Meta.Total, "page", page.Meta.CurrentPage, "of", page.Meta.LastPage)
```

Page methods: `Videos.ListPage`, `Folders.ListPage`, `LiveStreams.ListPage`, `Screenings.ListPage`, `WebhookEndpoints.DeadLettersPage`, `WebhookEndpoints.DeliveryAttemptsPage`, and the cursor ones `Stats.DailyRowsPage`, `Stats.LiveRowsPage`, `Stats.ViewersPage`, `LiveEvents.ListPage`, `LiveEvents.RegistrationsPage` (take a cursor string). `VideosListParams` filters: `FolderID` (`Nullable[string]`), `IncludeSubfolders`, `Tags`, `Search`, `Status`, `Origin`, `CustomFields`, `CustomFieldsMissing`, `NotMatchingFields`. `FoldersListParams{ParentID: lakeview.Null[string]()}` lists the top level.

## Links that allow downloads

A Watch Link (one Video) or a Folder Share Link is for watching only, unless you set `AllowsDownload`. Then anyone who has the link can also save the source file, with no login. You can change the choice later; the link's address stays the same.

```go
link, err := client.Videos.CreateWatchLink(ctx, videoID, lakeview.VideosCreateWatchLinkParams{
	Expiry:         "7d",
	AllowsDownload: lakeview.Ptr(true), // left out: watching only
})
if err != nil {
	return err
}
fmt.Println(link.URL) // shown only in this answer

changed, err := client.Videos.UpdateWatchLink(ctx, link.ID, lakeview.VideosUpdateWatchLinkParams{AllowsDownload: false})
if err != nil {
	return err
}
fmt.Println(changed.AllowsDownload)
```

- For a Folder: `Folders.CreateShareLink` and `Folders.UpdateShareLink`, with the same field. The links that `Videos.WatchLinks` and `Folders.ShareLinks` list have `AllowsDownload` too.
- Allowing downloads needs a paid plan, and a Watch Link with a `ViewerWatermark` cannot have it: both give `ErrValidationFailed`. Turning it off works on every plan.
- A revoked or expired link cannot be changed (`ErrConflict`).
- After you turn it off, a download address that someone already got can work for up to 24 hours.
- A recording whose file can hold more than viewers saw stays for watching only through every link.

## Webhook verification

Lakeview signs each delivery twice with the endpoint's secret: `Lakeview-Signature` (`lakeview.TimestampedSignatureHeader`, `t=<seconds>,v1=<hex>`, the HMAC-SHA256 of the time, a dot and the raw body) and `Signature` (`lakeview.SignatureHeader`, the HMAC-SHA256 of the raw body alone). Check the delivery before you read the event, and answer 403 when it is not valid:

```go
secrets := []string{os.Getenv("LAKEVIEW_WEBHOOK_SECRET")}
http.HandleFunc("/webhooks/lakeview", func(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil || !lakeview.VerifyWebhook(secrets, body, r.Header, lakeview.WebhookCheck{}) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	// The delivery is signed and fresh. Read the event from body.
	w.WriteHeader(http.StatusNoContent)
})
```

- Pass the body exactly as received, before any JSON decoding.
- While rotating a secret, pass both the old and new one. An empty secret never matches.
- By default, `VerifyWebhook` refuses deliveries without `Lakeview-Signature`. When the header is present, `VerifyWebhook` checks it alone and refuses the delivery when its time is more than 5 minutes from your server's clock, earlier or later (`WebhookCheck.Tolerance`).
- Without `Lakeview-Signature`, `WebhookCheck{AllowMissingTimestamp: true}` accepts a valid `Signature` alone. Use it only until you fix a proxy that drops the header or fixtures signed with `Signature` alone. This option is deprecated and will be removed.
- `RequireTimestamp` is deprecated and only overrides `AllowMissingTimestamp`.
- `VerifyWebhookSignature` checks `Signature` alone and gives no replay protection.
- A delivery can arrive twice inside the tolerance: ignore a `meta.event_id` you already handled.
- Manage endpoints with `WebhookEndpoints.Create(ctx, lakeview.WebhookEndpointsCreateParams{URL: url, Subscriptions: ...})` (event names such as `video.created`, with constants named `WebhookSubscription...`), `List`, `Get`, `Update`, `Delete`, `RotateSecret` (the answer's `SigningSecret` is the new secret), `DeliveryAttempts`, `DeadLetters`, `ReplayDeadLetter`.

## Quick reference

```go
_, err := client.Videos.Update(ctx, videoID, lakeview.VideosUpdateParams{
	Title: "Launch",
	Tags:  []string{"launch"}, // Title and Tags are required: Update replaces them
})
if err != nil {
	return err
}
_, err = client.Screenings.Update(ctx, screeningID, lakeview.ScreeningsUpdateParams{
	Title: lakeview.Ptr("Launch day"),
	Label: lakeview.Null[string](), // clears the label
})
if err != nil {
	return err
}
```

- Videos: `Get(ctx, id, VideosGetParams{Include: ...})` (related records arrive in `VideoDocument.Included`), `List`, `ListPage`, `Create`, `Update`, `Delete`, `Archive`, `MoveToFolder`, `Playback`, `Renditions`, `ReplaceSource`, `Reprocess`, `RetryFailed`, `Retranscribe`, `TranscribeAnyway`, `Transcript`, `CorrectTranscript`, `ExportTranscript`, `RequestCaptionTranslations`, `ReplaceChapters`, `PublicLink`/`TurnOnPublicLink`/`TurnOffPublicLink`, `WatchLinks`/`CreateWatchLink`/`UpdateWatchLink`/`RevokeWatchLink`, `Tags`/`RenameTag`/`DeleteTag`.
- Folders: `List`, `ListPage`, `Get`, `Create`, `Update`, `Move`, `Delete`, `ShareLinks`, `CreateShareLink`, `UpdateShareLink`, `RevokeShareLink`.
- Live: `LiveStreams.Reserve` (returns `Ingest.ServerURL`, `Ingest.StreamKey` once only, and `WatchURL`), `Prepare` (Prepare now: readies a scheduled stream for its encoder early; read `Preparation["state"]` until it is `ready`), `GoLive`, `End`, `Get`, `List`, `Playback`, restream destinations.
- Live Events (webinars): `LiveEvents.Create` (returns the event, and for an `encoder` event its `Ingest` once only), `Get`, `List`, `Update`, `Reschedule`, `Cancel`; registrations with `CreateRegistration` (its `JoinURL` is shown only in this answer), `GetRegistration`, `Registrations`, `DeleteRegistration`, `SendRegistrationLink` (emails the join link again); Studio guest link with `CreateGuestLink`, `RevokeGuestLink`; PDFs for the viewers with `AddFile`, `Files`, `ShareFile` (once the event is live), `ReplaceFile`, `DeleteFile`. Webhook events `live_event.*` and `registration.created`.
- `Viewers.Delete(ctx, viewerRef)` removes one person from the record of who watched. It cannot be undone.
- Exports: `Exports.ManifestForVideo(ctx, videoID, params)` lists a video's files with a download URL each (`Objects[i].Key`, `.URL`); `Exports.Create` starts a library export and `Exports.Get(ctx, id)` reads it. Download the URLs yourself.
- Also: `Screenings`, `Search.Query`, `Stats`, `Team` (usage, storage, overage budget, embed origins), `Assets`, `Capabilities.List`, `FieldSchemas.List`, `APITokens`.

The package reference lists every method and type: https://pkg.go.dev/github.com/withlakeview/lakeview-go-sdk

## Testing code that uses the SDK

Point a client at an `httptest.Server` and answer as Lakeview would; no network is used.

```go
server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	// Answer r.Method and r.URL.Path with the JSON Lakeview would send.
	w.WriteHeader(http.StatusNotFound)
}))
defer server.Close()
client := lakeview.New("test-token", lakeview.WithBaseURL(server.URL+"/api/v1"))
```

For a quick start without a real token, use a test account (above).

## When this is not enough

- API reference: https://withlakeview.com/docs/api
- All docs: https://withlakeview.com/docs
- `client.Capabilities.List(ctx)` reports what the current token's team can do.
