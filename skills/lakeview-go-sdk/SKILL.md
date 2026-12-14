---
name: lakeview-go-sdk
description: 'Use when writing Go that calls Lakeview through the `github.com/withlakeview/lakeview-go-sdk` module: uploading a video, listing or changing videos and folders, waiting on an Operation, previewing what a call costs, live streams, exports, stats, or verifying a Lakeview webhook in a net/http server. Also when Go code imports that module or a task says to use the Lakeview SDK from Go. Do NOT use for the PHP, TypeScript or Rust SDKs, or for raw HTTP calls to /api/v1 without the SDK.'
license: MIT
metadata:
  author: withlakeview
---

# Lakeview Go SDK

`github.com/withlakeview/lakeview-go-sdk` (package `lakeview`) is the typed client for Lakeview's `/api/v1`. It needs Go 1.24+ and uses the standard library only. Every method takes a `context.Context` first and stops when it is cancelled. Import it as `lakeview "github.com/withlakeview/lakeview-go-sdk"`.

## Client setup

```go
client := lakeview.New(os.Getenv("LAKEVIEW_API_TOKEN"))
// Options come after the token:
//   lakeview.WithBaseURL("http://localhost:8000/api/v1")  API address, version included
//   lakeview.WithHTTPClient(c)          *http.Client for API calls (default: 8 s per answer, no redirects)
//   lakeview.WithStorageHTTPClient(c)   *http.Client for uploads to and downloads from storage
```

The client's services are fields: `APITokens`, `Assets`, `AudioTracks`, `Capabilities`, `Exports`, `FieldSchemas`, `Folders`, `Imports`, `LiveEvents`, `LiveStreams`, `Operations`, `Renditions`, `Screenings`, `Search`, `Stats`, `Team`, `TestAccounts`, `Uploads`, `Videos`, `WebhookEndpoints`. Names follow Go spelling: `APITokens`, `HLSLinks`, `CreateFromURL`.

Rules that hold everywhere:

- Every id is a `string`, in answers and in requests. An id from one answer goes into the next call as it is.
- In an answer, a field the API may leave out or send as null is a pointer, slice or map, and nil then.
- In a params struct, a required field is a plain value; an optional field is a pointer, slice or map, left out while nil (`lakeview.Ptr(v)` makes the pointer). A field that can also be cleared is a `lakeview.Nullable[T]`: zero value leaves it out, `lakeview.Value(v)` sends a value, `lakeview.Null[T]()` sends null.
- A closed set of values has its own string type with constants, such as `lakeview.VideoStatusReady`. A value the API adds later is read as it is.
- Bad input to the SDK itself fails with `*lakeview.InvalidArgumentError` before anything is sent.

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

`Uploads.Start` creates the Upload Session, sends the parts and finalizes it. It takes a file path.

```go
upload, err := client.Uploads.Start(ctx, "intro.mp4", lakeview.UploadOptions{
	FolderID: "", // optional: the folder to put the video in
	OnProgress: func(progress lakeview.UploadProgress) bool {
		fmt.Printf("%d of %d bytes\n", progress.BytesUploaded, progress.TotalBytes)
		return true // false pauses the upload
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
if upload.Video == nil {
	return nil // OnProgress paused it; resume with upload.Session.ID
}
fmt.Println(upload.Video.ID)
```

- `UploadOptions` fields: `ContentType` (empty means taken from the file ending), `SourceMetadata map[string]any`, `FolderID`, `OnProgress`.
- `UploadResult` has `Session UploadSession` and `Video *Video` (nil when paused). On a failure after the session exists the result comes back beside the error, so `Uploads.Resume(ctx, sessionID, path, options)` can continue it.
- Other upload calls: `Uploads.Get(ctx, sessionID)`, `Uploads.Cancel(ctx, sessionID)`, `Uploads.CheckDuplicate(ctx, lakeview.UploadsCheckDuplicateParams{ContentHash: sha256Hex})`. Lower-level steps exist too: `CreateSession`, `ResumeSession`, `Finalize`.
- Import from a URL instead: `Imports.CreateFromURL(ctx, lakeview.ImportsCreateFromURLParams{URL: url})`, then poll `Imports.Get(ctx, id)` (its `Status` is an `OperationStatus`, its `VideoIDs` the new videos); `Imports.Retry(ctx, id)` retries one that failed.
- An audio track: `AudioTracks.Upload(ctx, videoID, path, durationSeconds)`.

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

Webhooks (`upload.completed`, `video.updated`) avoid the polling in a server.

## Operations

Long work (reprocess, retry failed, replace source) returns an `*OperationDocument`. `Operations.Wait` polls at the pace the server asks for and returns the `*Operation` once it has succeeded:

```go
started, err := client.Videos.Reprocess(ctx, videoID)
if err != nil {
	return err
}
operation, err := client.Operations.Wait(ctx, started.ID, lakeview.WithMaxPolls(100))
var failed *lakeview.OperationFailedError
if errors.As(err, &failed) {
	return fmt.Errorf("operation %s ended %s: %s", failed.OperationID, failed.Status, failed.ErrorReason)
}
if errors.Is(err, lakeview.ErrOperationTimedOut) {
	return err // not final after the last poll; call Wait again later
}
if err != nil {
	return err
}
fmt.Println(operation.Status, operation.Progress)
```

- `WithMaxPolls` defaults to `lakeview.DefaultMaxPolls` (600) and must be at least 1.
- `*OperationFailedError` (ended `failed` or `cancelled`): `OperationID`, `OperationType`, `Status`, `ErrorClass`, `ErrorReason`. `*OperationTimedOutError`: `OperationID`, `LastStatus`, `MaxPolls`.
- `Operations.Get(ctx, id)` reads one without waiting; `Operations.Cancel(ctx, id)` cancels it. `Operation` has `Status`, `StatusReason`, `Progress`, `Result`, `Error`, `PollAfterSeconds`.
- Statuses: `OperationStatusQueued`, `Running`, `Succeeded`, `Failed`, `Cancelled`.

## Cost previews (dry runs)

Before work that uses metered quota, ask what it would cost. A preview changes nothing and returns `*lakeview.OperationCost`.

| Preview | Real call |
|---|---|
| `Uploads.Preview(ctx, path, contentType)` | `Uploads.Start` |
| `Uploads.PreviewCreateSession(ctx, params)` | `Uploads.CreateSession` |
| `Videos.PreviewReprocess(ctx, id)` | `Videos.Reprocess` |
| `Videos.PreviewRetryFailed(ctx, id)` | `Videos.RetryFailed` |
| `Videos.PreviewRetranscribe(ctx, id, params)` | `Videos.Retranscribe` |
| `Videos.PreviewTranscribeAnyway(ctx, id)` | `Videos.TranscribeAnyway` |
| `Videos.PreviewRequestCaptionTranslations(ctx, id, params)` | `Videos.RequestCaptionTranslations` |

```go
cost, err := client.Videos.PreviewReprocess(ctx, videoID)
if err != nil {
	return err
}
if cost.Verdict == lakeview.OperationCostVerdictDenied {
	reason := ""
	if cost.Reason != nil {
		reason = *cost.Reason
	}
	return fmt.Errorf("reprocess would be refused: %s", reason)
}
for _, meter := range cost.Meters {
	fmt.Println(meter.Meter, meter.EstimatedQuantity, meter.Unit)
}
if cost.WouldIncurOverage && cost.EstimatedCost != nil {
	fmt.Println("overage, estimated cents:", *cost.EstimatedCost)
}
```

`Verdict` is `OperationCostVerdictAllowed`, `AllowedWithOverage` or `Denied`. Also `WouldCrossBudget`. A quota or budget `*APIError` carries the same estimate in its `Cost` field.

## Errors

Every error the SDK makes has a `lakeview.Kind`, and each Kind is itself an error, so `errors.Is` tells them apart. Use `errors.As` for the details.

```go
video, err := client.Videos.Get(ctx, videoID, lakeview.VideosGetParams{})
if errors.Is(err, lakeview.ErrResourceNotFound) {
	return nil
}
var apiError *lakeview.APIError
if errors.As(err, &apiError) {
	log.Println(apiError.Status, apiError.Code, apiError.Detail, "trace id:", apiError.TraceID)
	for _, entry := range apiError.Errors {
		log.Println(entry.Pointer, entry.Parameter, entry.Detail) // one per failed field
	}
	return err
}
if err != nil {
	return err
}
fmt.Println(video.Title)
```

- `*APIError` fields: `Kind`, `Code` (as sent, known or not), `Status`, `Category`, `Title`, `Detail`, `Remediation`, `DocsURL`, `Retryable`, `RetryAfterSeconds *int`, `Cost *OperationCost`, `TraceID`, `Errors []APIErrorEntry`.
- API kinds include `ErrValidationFailed`, `ErrResourceNotFound`, `ErrUnauthenticated`, `ErrForbidden`, `ErrMissingAbility`, `ErrRateLimited`, `ErrConflict`, `ErrIdempotencyKeyReused`, `ErrIdempotencyConflictInFlight`, `ErrStorageQuotaExceeded`, `ErrFeatureNotOnPlan`, `ErrAllowanceExceeded`, `ErrOverageBudgetExceeded`, `ErrServiceUnavailable`, `ErrServerError`, and `ErrUnknown` for a code this version does not know.
- SDK kinds: `ErrTransport` (`*TransportError`, no answer), `ErrStorage` (`*StorageError`), `ErrListPaging` (`*ListPagingError`), `ErrMissingField`, `ErrInvalidArgument`, `ErrOperationFailed`, `ErrOperationTimedOut`, `ErrUnexpectedOperationStatus`, and the export kinds.
- Categories: `lakeview.CategoryInvalidRequest`, `CategoryAuthentication`, `CategoryAuthorization`, `CategoryRateLimit`, `CategoryQuota`, `CategoryProvider`, `CategoryServer`.
- A cancelled context comes back as the context's own error, with no Kind.

## Retries, trace ids and idempotency

- A request is sent up to 3 times: again when the API marks the error retryable (a 429, or a 5xx that says nothing) or no answer arrives. Waits are 250 ms, then 500 ms, plus what the server asks, at most 300 s. Only the last failure is returned. Do not wrap calls in your own retry loop.
- Every write gets a fresh idempotency key shared by its tries, so a retry never applies a change twice. When a retry can come from a new call (a queued job that runs twice), set your own `IdempotencyKey` on `LiveStreamsReserveParams` or `ScreeningsCreateParams`; Lakeview answers a key seen in the last 24 hours with the first answer.
- Every request carries an `X-Trace-Id` (`lakeview.TraceIDHeader`). Set your own with the context; it must be a ULID, or the call fails with `InvalidArgumentError` before sending:

```go
ctx = lakeview.WithTraceID(ctx, "01JQ8Z5K3V9X2M4N6P8R0T1W3Y")
if _, err := client.Videos.Get(ctx, videoID, lakeview.VideosGetParams{}); err != nil {
	var apiError *lakeview.APIError
	if errors.As(err, &apiError) {
		log.Println("quote to support:", apiError.TraceID)
	}
	return err
}
```

## Lists and pagination

A list method returns an `iter.Seq2[T, error]`. An error arrives as the second value; stop there.

```go
for video, err := range client.Videos.List(ctx, lakeview.VideosListParams{Status: lakeview.Ptr(lakeview.VideoStatusReady)}) {
	if err != nil {
		return err
	}
	fmt.Println(video.ID, video.Title)
}
```

- A page-numbered list is read whole before the first item comes out (a list that shrinks while read is read again; an item seen twice is kept once). If it never settles, the error is a `*ListPagingError` with `Reason` and `Retryable`.
- Cursor lists (`Stats.DailyRows`, `Stats.LiveRows`, `Stats.Viewers`) are read page by page as you range.
- For one page and its meta use the page method:

```go
page, err := client.Videos.Page(ctx, lakeview.VideosListParams{}, 1)
if err != nil {
	return err
}
fmt.Println(len(page.Data), "of", page.Meta.Total, "page", page.Meta.CurrentPage, "of", page.Meta.LastPage, "ready:", page.Meta.ReadyTotal)
```

Page methods: `Videos.Page`, `Folders.Page`, `LiveStreams.Page`, `Screenings.Page`, `WebhookEndpoints.DeadLettersPage`, `WebhookEndpoints.DeliveryAttemptsPage`, and the cursor ones `Stats.DailyRowsPage`, `Stats.LiveRowsPage`, `Stats.ViewersPage`, `LiveEvents.Page`, `LiveEvents.RegistrationsPage` (take a cursor string). `VideosListParams` filters: `FolderID` (`Nullable[string]`), `IncludeSubfolders`, `Tags`, `Search`, `Status`, `Origin`, `CustomFields`, `CustomFieldsMissing`, `NotMatchingFields`.

## Webhook verification

Lakeview signs each delivery's raw body (lower-case hex HMAC-SHA256) in the `Signature` header (`lakeview.SignatureHeader`). In `net/http`, wrap the handler; anything not signed with one of the secrets gets 403:

```go
handle := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	// The signature is valid. Read the event from r.Body.
	w.WriteHeader(http.StatusNoContent)
})
secrets := []string{os.Getenv("LAKEVIEW_WEBHOOK_SECRET")}
http.Handle("/webhooks/lakeview", lakeview.WebhookHandler(secrets, handle))
```

- Elsewhere: `lakeview.VerifyWebhookSignature(secrets, body, signature)` returns a bool. Pass the body exactly as received, before any JSON decoding.
- While rotating a secret, pass both the old and new one. An empty secret never matches.
- The signature covers only the body, so a delivery sent twice passes twice: ignore an event you already handled.
- Manage endpoints with `WebhookEndpoints.Create(ctx, lakeview.WebhookEndpointsCreateParams{URL: url, Subscriptions: []string{lakeview.EventVideoCreated, lakeview.EventUploadCompleted}})`, `List`, `Get`, `Update`, `Delete`, `RotateSecret` (the answer's `SigningSecret` is the new secret), `DeliveryAttempts`, `DeadLetters`, `ReplayDeadLetter`. Event names are the `lakeview.Event*` constants.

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

- Videos: `Get(ctx, id, VideosGetParams{Include: ...})` (read included records with `VideoDocument.Renditions()`, `Assets()`, `AudioTracks()`), `List`, `Page`, `Create`, `Update`, `Delete`, `Archive`, `MoveToFolder`, `Playback`, `Renditions`, `ReplaceSource`, `Reprocess`, `RetryFailed`, `Retranscribe`, `TranscribeAnyway`, `Transcript`, `CorrectTranscript`, `ExportTranscript`, `RequestCaptionTranslations`, `ReplaceChapters`, `PublicLink`/`TurnOnPublicLink`/`TurnOffPublicLink`, `WatchLinks`/`CreateWatchLink`/`RevokeWatchLink`, `Tags`/`RenameTag`/`DeleteTag`.
- Folders: `List`, `Page`, `TopLevel`, `Inside(ctx, parentID)`, `Get`, `Create`, `Update`, `Move`, `Delete`, `ShareLinks`, `CreateShareLink`, `RevokeShareLink`.
- Live: `LiveStreams.Reserve` (returns `Ingest.ServerURL`, `Ingest.StreamKey` once only, and `WatchURL`), `GoLive`, `End`, `Get`, `List`, `Playback`, restream destinations.
- Live Events (webinars): `LiveEvents.Create` (returns the event, and for an `encoder` event its `Meta.Ingest` once only), `Get`, `List`, `Update`, `Reschedule`, `Cancel`; registrations with `CreateRegistration` (its `JoinURL` is shown only in this answer), `GetRegistration`, `Registrations`, `DeleteRegistration`; Studio guest link with `CreateGuestLink`, `RevokeGuestLink`. Webhook events `EventLiveEvent*` and `EventRegistrationCreated`.
- Exports: `Exports.Video(ctx, videoID, destinationDir, lakeview.ExportOptions{Tiers: ...})` and `Exports.Library(ctx, destinationDir, options)` download to a folder and return `DownloadedKeys`.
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
- `client.Capabilities.List(ctx)` reports what the current token's team can do in `Data`, and whether its Plan has webinars and the Studio in `Meta.Plan`.
