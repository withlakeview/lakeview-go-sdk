# Lakeview Go SDK

The Go client for the [Lakeview](https://withlakeview.com) video API. Upload videos, manage your library, run live streams and check webhook signatures. Every call is one request of the API, generated from its spec, and every answer is typed.

## Install

```sh
go get github.com/withlakeview/lakeview-go-sdk
```

It needs Go 1.24 or newer and uses the standard library only.

## Quick start

Save this as `main.go`, next to a video named `intro.mp4`:

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	lakeview "github.com/withlakeview/lakeview-go-sdk"
)

func main() {
	ctx := context.Background()
	client := lakeview.New(os.Getenv("LAKEVIEW_API_TOKEN"))

	// Upload the file. The SDK splits it into parts and finishes the upload.
	upload, err := client.Uploads.Start(ctx, "intro.mp4", lakeview.UploadOptions{})
	if err != nil {
		log.Fatal(err)
	}

	// Lakeview now processes the video. Ask every two seconds until it is done.
	video, err := client.Videos.Get(ctx, upload.Video.ID, lakeview.VideosGetParams{})
	for err == nil && (video.Status == lakeview.VideoStatusPending || video.Status == lakeview.VideoStatusProcessing) {
		time.Sleep(2 * time.Second)
		video, err = client.Videos.Get(ctx, video.ID, lakeview.VideosGetParams{})
	}
	if err != nil {
		log.Fatal(err)
	}

	fmt.Println(video.ID, video.Title, video.Status)
}
```

Run it with an API token from the Lakeview dashboard. It prints the video's id, its title and `ready`.

```sh
LAKEVIEW_API_TOKEN=<your token> go run .
```

## No account yet?

Ask for a test account. The call needs no token: in the quick start, put these lines in place of the one that makes the client, and drop the `os` import.

```go
account, err := lakeview.New("").TestAccounts.Create(ctx)
if err != nil {
	log.Fatal(err)
}
client := lakeview.New(account.Token)
fmt.Println("Keep this account:", account.ClaimURL)
```

A test account lasts 12 hours. Its videos carry a TEST mark and play only in embeds on localhost. Open the claim link to keep the account as a free team; otherwise it is deleted with its videos.

## Common tasks

These snippets use the `client` and `ctx` from the quick start, inside a function that returns an `error`. `videoID` is the id of one of your videos.

### List videos

A list reads every page for you. An error arrives as the second value and ends the loop.

```go
for video, err := range client.Videos.List(ctx, lakeview.VideosListParams{}) {
	if err != nil {
		return err
	}
	fmt.Println(video.ID, video.Title, video.Status)
}
```

### Show upload progress

`OnProgress` is called after each part. Return `false` from it to pause the upload, and continue later with `Uploads.Resume`.

```go
upload, err := client.Uploads.Start(ctx, "intro.mp4", lakeview.UploadOptions{
	OnProgress: func(progress lakeview.UploadProgress) bool {
		fmt.Printf("%d of %d bytes\n", progress.BytesUploaded, progress.TotalBytes)
		return true
	},
})
if err != nil {
	return err
}
fmt.Println(upload.Video.ID)
```

### Handle an error

Every error from the SDK is a `*lakeview.Error`, and its `Kind` can be tested with `errors.Is`. For an error answer from the API the kind is the API's error code, also in `Code`. For a validation error, `Errors` names each field that failed.

```go
video, err := client.Videos.Get(ctx, videoID, lakeview.VideosGetParams{})
if errors.Is(err, lakeview.ErrResourceNotFound) {
	fmt.Println("No such video.")
	return nil
}
if err != nil {
	return err
}
fmt.Println(video.Title)
```

Every kind, and what the error carries, is in the [package reference](https://pkg.go.dev/github.com/withlakeview/lakeview-go-sdk#Kind).

### Go live

`Reserve` returns the address and the stream key for your encoder. Only this answer has the key, so store it.

```go
stream, err := client.LiveStreams.Reserve(ctx, lakeview.LiveStreamsReserveParams{Title: "Town hall"})
if err != nil {
	return err
}
fmt.Println(stream.Ingest.ServerURL, stream.Ingest.StreamKey)

// Once your encoder is sending, open the stream to viewers.
if _, err := client.LiveStreams.GoLive(ctx, stream.ID); err != nil {
	return err
}
fmt.Println("Watch at", stream.WatchURL)
```

### Run a webinar

A Live Event is a webinar with its own page, where people sign up with a form. Create it, add people yourself if they signed up elsewhere, and see afterwards who watched.

```go
event, err := client.LiveEvents.Create(ctx, lakeview.LiveEventsCreateParams{
	Source:           lakeview.BroadcastSourceEncoder,
	Title:            "Product launch",
	ScheduledStartAt: "2027-01-20T15:00:00Z",
})
if err != nil {
	return err
}
if event.PageURL != nil {
	fmt.Println("Sign-up page", *event.PageURL)
}
// An encoder event comes with its server address and stream key, in this answer only.
if event.Ingest != nil {
	fmt.Println(event.Ingest.ServerURL, event.Ingest.StreamKey)
}

// Each person gets their own join link, shown only in the answer that adds them.
// Lakeview emails it to them unless Notify is false.
registration, err := client.LiveEvents.CreateRegistration(ctx, event.ID, lakeview.LiveEventsCreateRegistrationParams{
	FirstName: "Ada",
	LastName:  "Lovelace",
	Email:     "ada@example.com",
})
if err != nil {
	return err
}
fmt.Println("Join at", registration.JoinURL)

// After the event, each registration says who attended and for how long.
for person, err := range client.LiveEvents.Registrations(ctx, event.ID) {
	if err != nil {
		return err
	}
	fmt.Println(person.Email, person.Attended, person.MinutesWatched)
}
```

`Update`, `Reschedule` and `Cancel` change a scheduled event. A `studio` event takes guest speakers backstage through `CreateGuestLink`, and `RevokeGuestLink` turns the link off. The `live_event.*` and `registration.created` webhooks tell you when an event is scheduled, starts, ends, is cancelled or has its replay ready, and when someone signs up.

### Wait for an operation

A long task, such as a reprocess, answers with an Operation. Read it again until its status is final; the SDK does not wait for you.

```go
started, err := client.Videos.Reprocess(ctx, videoID, lakeview.VideosReprocessParams{})
if err != nil {
	return err
}
operation := &started.Operation
for operation.Status == lakeview.OperationStatusQueued || operation.Status == lakeview.OperationStatusRunning {
	time.Sleep(2 * time.Second)
	read, err := client.Operations.Get(ctx, operation.ID, lakeview.OperationsGetParams{})
	if err != nil {
		return err
	}
	operation = &read.Operation
}
fmt.Println(operation.Status)
```

`Videos.PreviewReprocess` asks what the same call would cost and changes nothing.

### Export a video's files

`Exports.ManifestForVideo` lists a video's files, each with a URL you can download for a short time. The SDK does not download them.

```go
manifest, err := client.Exports.ManifestForVideo(ctx, videoID, lakeview.ExportsManifestForVideoParams{Tiers: []lakeview.ExportTier{lakeview.ExportTierRenditions}})
if err != nil {
	return err
}
for _, object := range manifest.Objects {
	fmt.Println(object.Key, object.URL)
}
```

### Check a webhook signature

Lakeview signs each webhook over its raw body, in a `Signature` header. Answer 403 when the signature is not valid.

```go
secrets := []string{os.Getenv("LAKEVIEW_WEBHOOK_SECRET")}
http.HandleFunc("/webhooks/lakeview", func(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil || !lakeview.VerifyWebhookSignature(secrets, body, r.Header.Get(lakeview.SignatureHeader)) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	// The signature is valid. Read the event from body.
	w.WriteHeader(http.StatusNoContent)
})
```

A delivery sent twice passes both times, so ignore an event you have already handled.

### Everything else

Folders, search, screenings, live events, imports, stats and captions work the same way. Each is a field of the client, each method is one request of the API, and the [package reference](https://pkg.go.dev/github.com/withlakeview/lakeview-go-sdk) lists every method. Every id is a string, so an id from one answer goes into the next call as it is.

## Good to know

### Retries

A request is tried up to 3 times when the API says the error can be retried, or when no answer arrives. Every write carries one idempotency key across its tries, so a retry never applies a change twice. Only the last failure is returned.

### Trace ids

A failed call has the answer's `X-Trace-Id` in `Error.TraceID` and in its message: quote it when you write to support.

```go
_, err := client.Videos.Get(ctx, videoID, lakeview.VideosGetParams{})

var failure *lakeview.Error
if errors.As(err, &failure) {
	log.Println("trace id:", failure.TraceID)
}
```

### Optional and null fields

In an answer, a field the API has no value for is a nil pointer, slice or map. In a request, a nil field is left out and stays as it is: `lakeview.Ptr` sets a value, and `lakeview.Null` clears a field that can be cleared.

```go
_, err := client.Screenings.Update(ctx, screeningID, lakeview.ScreeningsUpdateParams{
	Title: lakeview.Ptr("Launch day"),
	Label: lakeview.Null[string](),
})
if err != nil {
	return err
}
```

### Credentials in output

A struct that holds a credential (a token, a stream key, a signing secret, a link that lets its holder in) prints it as `[hidden]` with every `fmt` verb, and `log/slog` records it the same way, so logging a `TestAccount` or a `Playback` does not leak it. The field itself holds the real value: `account.Token` is the token.

Two things still write the real value: `encoding/json`, also when a JSON log handler writes a list or a struct of yours that holds one of these, and `fmt` when the struct sits in an unexported field of your own struct. Log the fields you need, not the whole value, in those cases.

### Client options

| Option | Purpose |
|---|---|
| `lakeview.WithBaseURL(url)` | The API address, version included. Defaults to `https://withlakeview.com/api/v1`. |
| `lakeview.WithHTTPClient(client)` | Your own `*http.Client` for API requests. The default allows 8 seconds for an answer. A redirect is never followed. |
| `lakeview.WithStorageHTTPClient(client)` | Your own `*http.Client` for the parts of an upload. |

Pass them to `lakeview.New` after the token. Every call takes a `context.Context` first and stops when it is cancelled.

### Testing your app

Point a client at an `httptest.Server` with `lakeview.WithBaseURL`, and answer as Lakeview would. No network is used.

## For coding agents

Install the SDK's agent skill into your project with `npx skills add withlakeview/lakeview-go-sdk`.

## Documentation

- Package reference: [pkg.go.dev/github.com/withlakeview/lakeview-go-sdk](https://pkg.go.dev/github.com/withlakeview/lakeview-go-sdk)
- API reference: [withlakeview.com/docs/api](https://withlakeview.com/docs/api)
- All docs: [withlakeview.com/docs](https://withlakeview.com/docs)

## Versioning and support

Releases follow [Semantic Versioning](https://semver.org) and are listed in the [changelog](https://github.com/withlakeview/lakeview-go-sdk/blob/main/CHANGELOG.md). While the version is 0.x, a breaking change raises the minor version, from 0.1 to 0.2.

Report a bug or ask a question in [GitHub issues](https://github.com/withlakeview/lakeview-go-sdk/issues). For your Lakeview account, write to support@withlakeview.com.

## Development

```sh
go generate ./...        # write the generated files again
bash scripts/check.sh    # gofmt, go vet, staticcheck, tests with -race, the snippets in this file
bash scripts/release.sh -n 0.1.0    # every check of a release, without the tag
```

## Licence

MIT. See [LICENSE](https://github.com/withlakeview/lakeview-go-sdk/blob/main/LICENSE).
