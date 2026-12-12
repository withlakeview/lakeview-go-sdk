// Package lakeview is a typed client for the Lakeview API.
//
// Make a client with [New] and call the API through its services:
// client.Videos, client.Uploads, client.Operations and the rest. Every call
// takes a context first, sends the API token, adds an idempotency key to each
// write and retries what is safe to retry. A failed call returns an error that
// works with errors.Is and errors.As; see [Kind].
//
// # Retries
//
// A request is sent up to 3 times: again when the server marks the error as
// retryable (a 429 or a 5xx when it says nothing), and again when no answer
// arrives. Between tries the client waits 250 ms, then 500 ms, plus the time
// the server asks for, at most 300 seconds. Only the last failure is
// returned. A request that never gets an answer returns a [*TransportError].
// A redirect is never followed: it comes back as an [*APIError] with its status.
//
// # Lists
//
// A list method returns an iterator over every item. A list the API pages by
// cursor (the stats rows) is read page by page as you range over it. A list
// it pages by number is read whole before the first item is handed out,
// because a list that gets shorter while it is read is read again. For one
// page and its meta, each list has a page method, such as Videos.Page.
//
// # Optional and nullable fields
//
// In an answer, a field the API always sends is a plain value. A field that
// may be absent or null is a pointer, a slice or a map, and is nil then.
//
// In a params struct, a required field is a plain value. An optional field is
// a pointer, a slice or a map, and is left out of the request while nil;
// [Ptr] makes the pointer. An optional field that can also be cleared is a
// [Nullable]: its zero value leaves the field out, [Value] sends a value and
// [Null] sends null.
//
// # Ids and statuses
//
// Every id is a string, in an answer and in a request, so an id read from
// one answer goes into the next call as it is: a Folder's ID is what
// VideosMoveToFolderParams.FolderID takes. Where the API wants such an id as
// a number, the package writes it as one.
//
// A field with a closed set of values, such as a Video's Status, has a type
// of its own with a constant for each value, such as [VideoStatusReady]. The
// type is a string: a value the API adds later is read as it is.
//
// # Idempotency keys
//
// Each write gets a fresh idempotency key, shared by its tries. When a retry
// can come from a new call, such as a queued job that runs twice, send your
// own key: LiveStreamsReserveParams and ScreeningsCreateParams have an
// IdempotencyKey field.
//
// # Included records
//
// Videos.Get and Folders.Get take an Include list that asks for related
// records in the same answer, such as [IncludeRenditions]. Read them through
// the answer's methods, such as [VideoDocument.Renditions].
//
// # Testing
//
// Point a client at an httptest.Server with [WithBaseURL], or give it an
// http.Client with your own RoundTripper through [WithHTTPClient] and
// [WithStorageHTTPClient]. The services are plain struct fields, so your code
// can depend on a small interface with just the methods it calls.
package lakeview

//go:generate go run ./internal/gen/cmd

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"strings"
	"time"
)

// Version is this package's version. Every API request names it in its
// User-Agent header.
const Version = "0.1.0"

const userAgent = "lakeview-go-sdk/" + Version

// DefaultBaseURL is the API address a client uses unless [WithBaseURL] sets another.
const DefaultBaseURL = "https://withlakeview.com/api/v1"

// Client sends requests to the Lakeview API. Make one with [New]; it is safe
// to use from several goroutines.
type Client struct {
	services

	baseURL string
	// token returns the API token. It is a function and not a string so that
	// printing a Client, by pointer or by value, can never show the token.
	token   func() string
	api     *http.Client
	storage *http.Client
	// downloads is storage without a limit on the whole transfer: a download
	// is limited by silence instead, so a large file can finish on a slow line.
	downloads *http.Client

	// newTimer starts the timer that ends a silent download. Tests replace it.
	newTimer func(d time.Duration, f func()) silenceTimer

	// Tests replace these two so that no test really waits.
	sleep  func(ctx context.Context, d time.Duration) error
	jitter func() time.Duration
}

// Option changes how [New] builds a [Client].
type Option func(*Client)

// WithBaseURL sets the API address, version included, such as
// "http://localhost:8000/api/v1".
func WithBaseURL(baseURL string) Option {
	return func(c *Client) { c.baseURL = strings.TrimRight(baseURL, "/") }
}

// WithHTTPClient sets the HTTP client for requests to the API. The default
// allows 3 seconds to connect and 8 seconds for the whole answer. An API
// request never follows a redirect, whatever the client's CheckRedirect
// says: the answer that redirects is returned as an [APIError]. Your client
// itself is not changed.
func WithHTTPClient(client *http.Client) Option {
	return func(c *Client) { c.api = client }
}

// WithStorageHTTPClient sets the HTTP client for uploads to and downloads from
// presigned storage URLs. The default allows 10 seconds to connect and 300
// seconds for the upload of a part. A download has no limit on its whole
// time, whatever the client's Timeout says: it fails when no byte arrives
// for 60 seconds. A storage request never follows a redirect and never
// carries the API token.
func WithStorageHTTPClient(client *http.Client) Option {
	return func(c *Client) { c.storage = client }
}

// New returns a client that sends token as a bearer token. The token may be
// empty for the one call that needs none, TestAccounts.Create: no
// Authorization header is sent then.
func New(token string, options ...Option) *Client {
	c := &Client{
		baseURL:  DefaultBaseURL,
		token:    func() string { return token },
		api:      httpClient(3*time.Second, 8*time.Second),
		storage:  httpClient(10*time.Second, 300*time.Second),
		sleep:    sleepFor,
		newTimer: func(d time.Duration, f func()) silenceTimer { return time.AfterFunc(d, f) },
		jitter:   func() time.Duration { return rand.N(time.Second) },
	}
	for _, option := range options {
		option(c)
	}
	// A redirect is never followed: Go would send the write again, with its
	// body, to wherever the answer points, and the API token with it when
	// the host is the same. Copies, so the caller's clients keep their own rule.
	stay := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	api := *c.api
	api.CheckRedirect = stay
	c.api = &api
	storage := *c.storage
	storage.CheckRedirect = stay
	c.storage = &storage
	downloads := storage
	downloads.Timeout = 0
	c.downloads = &downloads
	c.initServices()
	return c
}

func httpClient(connect, total time.Duration) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: connect, KeepAlive: 30 * time.Second}).DialContext
	return &http.Client{Transport: transport, Timeout: total}
}

func sleepFor(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// String, GoString and LogValue keep the API token out of anything that
// prints or logs a client.
func (c *Client) String() string { return "lakeview.Client(" + c.baseURL + ")" }

// GoString is what %#v prints.
func (c *Client) GoString() string { return c.String() }

// LogValue is what log/slog records.
func (c *Client) LogValue() slog.Value { return slog.StringValue(c.String()) }

// Ptr returns a pointer to v, for the optional fields of a params struct.
func Ptr[T any](v T) *T { return &v }
