# Lakeview Go SDK

The Lakeview Go SDK is a typed client for the [Lakeview](https://withlakeview.com) API. It covers every operation in the API: videos, uploads, operations, live streams, screenings, exports, webhooks and the rest. You pass a file path or an id and get back plain structs. It sends your API token, adds an idempotency key to every write, retries what is safe to retry, and turns each API error into an error you can test with `errors.Is` and read with `errors.As`.

## Requirements

- Go 1.24 or newer
- A Lakeview API token, made in the Lakeview dashboard, with the abilities your calls need

The SDK uses the standard library only; it adds no dependency to your module.

## Install

```sh
go get github.com/withlakeview/lakeview-go-sdk
```

The package is named `lakeview`:

```go
package main

import (
	"os"

	lakeview "github.com/withlakeview/lakeview-go-sdk"
)

func main() {
	client := lakeview.New(os.Getenv("LAKEVIEW_TOKEN"))
	_ = client
}
```

| Option | Purpose |
|---|---|
| `lakeview.WithBaseURL(url)` | The API address, version included. Defaults to `https://withlakeview.com/api/v1`. |
| `lakeview.WithHTTPClient(client)` | Your own `*http.Client` for API requests. The default allows 3 seconds to connect and 8 seconds for an answer. |
| `lakeview.WithStorageHTTPClient(client)` | Your own `*http.Client` for uploads and downloads. The default allows 10 seconds to connect and 300 seconds to upload a part. A download has no limit on its whole time: it fails when no byte arrives for 60 seconds. |

No account yet? `lakeview.New("").TestAccounts.Create(ctx)` returns a key for a short-lived test account. Its Videos carry a TEST mark and play only in embeds on localhost. Open the claim link it returns to keep the account as a Free Team; otherwise it is deleted with its Videos.

## Quick start

```go
// Upload a file. The SDK splits it into parts and finishes the upload.
result, err := client.Uploads.Start(ctx, "intro.mp4", lakeview.UploadOptions{})
if err != nil {
	return err
}

// Read it back, with its renditions and assets. result.Video is nil only
// when you paused the upload.
video, err := client.Videos.Get(ctx, result.Video.ID, lakeview.VideosGetParams{
	Include: []string{lakeview.IncludeRenditions, lakeview.IncludeAssets},
})
if err != nil {
	return err
}
fmt.Println(video.Title, video.Status, len(video.Renditions()), "renditions")

// List every video. List reads every page.
for video, err := range client.Videos.List(ctx, lakeview.VideosListParams{}) {
	if err != nil {
		return err
	}
	fmt.Println(video.ID, video.Title)
}
```

Every call takes a `context.Context` first, and stops when it is cancelled. Each answer is a struct (`Video`, `LiveStream`, `Operation`, ...) with the API's fields in Go's casing, such as `video.CreatedAt`.

## Guide

Each part of the API has its own entry point on the client: `Videos`, `Uploads`, `Imports`, `Operations`, `Folders`, `Search`, `LiveStreams`, `Screenings`, `Exports`, `WebhookEndpoints`, `Stats`, `Team`, `APITokens`, `Assets`, `AudioTracks`, `Renditions`, `FieldSchemas`, `Capabilities` and `TestAccounts`. A method takes the ids of its path first, then one params struct when the operation has a body or a query. Names are the API's, spelled the Go way: `APITokens`, `HLSLinks`, `CreateFromURL`.

### Optional and nullable fields

In an answer, a field the API always sends is a plain value; a field that may be absent or null is a pointer, a slice or a map, and is nil then.

In a params struct, a required field is a plain value. An optional field is a pointer, a slice or a map, left out of the request while nil; `lakeview.Ptr` makes the pointer. An optional field that can also be cleared is a `lakeview.Nullable`: its zero value leaves the field out, `lakeview.Value(v)` sends a value and `lakeview.Null[T]()` sends null.

```go
_, err := client.Screenings.Update(ctx, screeningID, lakeview.ScreeningsUpdateParams{
	Title: lakeview.Ptr("Launch day"),     // change the title
	Label: lakeview.Null[string](),        // clear the label
	// Loops is left out, so it stays as it is
})
if err != nil {
	return err
}
```

### Included records

`Videos.Get` and `Folders.Get` take an `Include` list that asks for related records in the same answer. Read them through the answer's methods: `Renditions()`, `Assets()`, `AudioTracks()`, `IncludedFolder()` and `LatestProcessingJob()` on a video, `Subfolders()` and `Videos()` on a folder. The raw list is in `Included`.

```go
folder, err := client.Folders.Get(ctx, folderID, lakeview.FoldersGetParams{
	Include: []string{lakeview.IncludeSubfolders, lakeview.IncludeVideos},
})
if err != nil {
	return err
}
for _, video := range folder.Videos() {
	fmt.Println(video.Title)
}
```

### Lists

A list method returns an iterator (`iter.Seq2`) over every item, so you range over it as in the quick start; an error arrives as the second value and ends the loop. A page-numbered list is read whole before the first item is handed out, because a list that changes while it is read is read again; a cursor list (`Stats.DailyRows`, `Stats.LiveRows`, `Stats.Viewers`) is read page by page. For one page and its meta, each list has a page method: `Videos.Page`, `Stats.DailyRowsPage` and so on.

### Uploads

`Uploads.Start` calls `UploadOptions.OnProgress` with an `UploadProgress` after each part. Return `false` from it to pause; continue later with `Uploads.Resume`. `Uploads.Preview` tells you whether a file fits your quota and what it will cost, without uploading anything. When an upload fails partway, `Start` returns the error together with a result whose `Session.ID` you can pass to `Resume`.

```go
result, err := client.Uploads.Start(ctx, "intro.mp4", lakeview.UploadOptions{
	OnProgress: func(p lakeview.UploadProgress) bool {
		fmt.Printf("%d of %d bytes\n", p.BytesUploaded, p.TotalBytes)
		return true
	},
})
if err != nil {
	return err
}
if result.Video == nil {
	result, err = client.Uploads.Resume(ctx, result.Session.ID, "intro.mp4", lakeview.UploadOptions{})
}
```

### Operations

Slow changes, such as reprocessing a video, return an `Operation`. `Operations.Wait` polls it at the pace the server asks for and returns once it has succeeded:

```go
operation, err := client.Videos.Reprocess(ctx, videoID)
if err != nil {
	return err
}
done, err := client.Operations.Wait(ctx, operation.ID)
if err != nil {
	return err
}
fmt.Println(done.Status)
```

It returns an `*OperationFailedError` when the operation ends `failed` or `cancelled`, and an `*OperationTimedOutError` when it is still running after its last poll (600 by default; `lakeview.WithMaxPolls` sets another number).

### Live streams

`LiveStreams.Reserve` returns a `LiveStreamCredential` with `Ingest.ServerURL` and `Ingest.StreamKey` for your encoder. Only this answer carries them, so store them. `GoLive`, `End` and `Playback` take the stream's id.

```go
stream, err := client.LiveStreams.Reserve(ctx, lakeview.LiveStreamsReserveParams{Title: "Town hall"})
if err != nil {
	return err
}
fmt.Println(stream.Ingest.ServerURL)
```

### Exports

`Exports.Library` asks Lakeview for an export of the whole library, waits for it, and downloads every file into the folder. `Exports.Video` does the same for one video. Set `ExportOptions.Tiers` to include more, such as the encoded renditions.

```go
exported, err := client.Exports.Video(ctx, videoID, "backup", lakeview.ExportOptions{Tiers: []string{"renditions"}})
if err != nil {
	return err
}
fmt.Println(len(exported.DownloadedKeys), "files")
```

### Webhooks

Lakeview signs each webhook with HMAC-SHA256 over the raw body, in a `Signature` header. Wrap your handler with `lakeview.WebhookHandler`:

```go
handle := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	// r.Body is the verified delivery.
})
http.Handle("/webhooks/lakeview", lakeview.WebhookHandler([]string{os.Getenv("LAKEVIEW_WEBHOOK_SECRET")}, handle))
```

It answers 403 when the header is missing, no secret is set, or the signature does not match. The signature covers only the body, so a delivery sent twice passes both times: make your handler ignore an event it has already handled. To rotate the secret without refusing deliveries already queued under the old one, pass both secrets, and remove the old one once those deliveries stop. Outside `net/http`, `lakeview.VerifyWebhookSignature(secrets, body, signature)` is the same check. The event names are constants, such as `lakeview.EventOperationSucceeded`.

### Trace ids

Every API request carries an `X-Trace-Id` header, so one call can be followed through your logs and Lakeview's. Set your own id for a call through its context; without one, each call gets a fresh ULID, the same on every request and every retry of that call. Storage uploads and downloads never carry it.

```go
ctx = lakeview.WithTraceID(ctx, "checkout-7f3a")
_, err := client.Videos.Get(ctx, videoID, lakeview.VideosGetParams{})

var apiError *lakeview.APIError
if errors.As(err, &apiError) {
	log.Println("quote this to support:", apiError.TraceID)
}
```

An `*APIError` has the id in `TraceID`, as the API answered it, and its message names it. A `*TransportError` has the id that was sent.

### Testing your app

Point a client at an `httptest.Server` with `lakeview.WithBaseURL`, or give it an `*http.Client` with your own `RoundTripper` through `lakeview.WithHTTPClient` and `lakeview.WithStorageHTTPClient`. The services are plain struct fields, so your own code can depend on a small interface with just the methods it calls.

## Errors and retries

Every error from this package has a kind, and each kind is a value you can test for:

```go
_, err := client.Videos.Get(ctx, videoID, lakeview.VideosGetParams{})
switch {
case errors.Is(err, lakeview.ErrResourceNotFound):
	fmt.Println("no such video")
case errors.Is(err, lakeview.ErrRateLimited):
	fmt.Println("slow down")
case err != nil:
	return err
}
```

Each API error code has its own kind (`ErrRateLimited`, `ErrValidationFailed`, `ErrFeatureNotOnPlan`, ...; `ErrUnknown` for a code this version does not know). The error itself is an `*APIError`, which carries the server's `Code`, `Category`, `Title`, `Detail`, `Remediation`, `Retryable`, `RetryAfterSeconds`, `DocsURL` and `TraceID`, and the `Cost` estimate of a quota or budget error.

A few errors are not an API answer and have their own types: `*OperationFailedError` and `*OperationTimedOutError` from `Wait`, the export and storage errors (`*ExportManifestMissingError`, `*ExportObjectMissingError`, `*UnsafeExportKeyError`, `*StorageError`), `*InvalidArgumentError` for input that cannot work, and `*TransportError` when no answer arrived.

The SDK retries an error the server marks as retryable (a 429 or a 5xx when the server says nothing), up to 3 tries in all, waiting as long as the server asks, at most 300 seconds. Only the last failure is returned. A request that never gets an answer (Lakeview unreachable, a timeout) is tried 3 times too, and then returns a `*TransportError`. Every write sends one idempotency key for all its tries, so a retry never applies a change twice.

`*MissingFieldError` means a successful answer left out a field the API always sends. The request may still have succeeded on the server, so read the resource again before you repeat a write. `*ListPagingError` means a list could not be read whole; when its `Retryable` is true the list kept changing while it was read, so call the list again.

The API token never appears in an error, a log line or the output of printing a client, and neither does the signature of a presigned storage URL.

## Versioning and support

Releases follow [Semantic Versioning](https://semver.org) and are listed in [CHANGELOG.md](CHANGELOG.md). While the version is 0.x, a breaking change raises the minor version (0.1 to 0.2). The SDK speaks version 1 of the Lakeview API.

Report a bug or ask a question in [GitHub issues](https://github.com/withlakeview/lakeview-go-sdk/issues). For your Lakeview account, write to support@withlakeview.com.

## Documentation

- Package reference: [pkg.go.dev/github.com/withlakeview/lakeview-go-sdk](https://pkg.go.dev/github.com/withlakeview/lakeview-go-sdk)
- API reference: [withlakeview.com/docs/api](https://withlakeview.com/docs/api)
- All docs: [withlakeview.com/docs](https://withlakeview.com/docs)

## Development

```sh
go generate ./...        # write the generated files again from openapi/v1.json and names.json
bash scripts/check.sh    # gofmt, go vet, staticcheck, the module check and the tests with -race
```

`openapi/v1.json`, `names.json` and `conformance/` are copies from the SDKs' shared hub; they are never edited here. `lefthook install` sets up the maintainers' pre-push hook, which runs `scripts/check.sh`.

## Licence

MIT. See [LICENSE](LICENSE).
