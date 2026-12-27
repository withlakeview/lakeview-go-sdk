// Package lakeview is a client for the Lakeview API, generated from its spec.
//
// Make a client with [New] and call the API through its services, such as
// client.Videos. Every method is one request of the API, named as in the
// spec, except Uploads.Start, Uploads.Resume and AudioTracks.Upload, which
// send a file in parts. A failed call returns an [*Error].
//
// A request is sent up to 3 times: again when the server marks the error as
// retryable (a 429 or a 5xx when it says nothing), and again when no answer
// arrives. Between tries the client waits 250 ms, then 500 ms, plus the time
// the server asks for and, when it asks, up to a second more at random. Each
// write carries a fresh idempotency key, shared by its tries. A redirect is
// never followed.
//
// A list method returns an iterator over every item; the method with Page
// at the end of its name returns one page. In an answer, a field that may be
// absent or null is a pointer, a slice or a map. In a params struct, an
// optional field is a pointer ([Ptr]), a slice or a map, left out while nil;
// one that can also be cleared is a [Nullable].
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
const Version = "0.4.0"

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
	token       func() string
	api         *http.Client
	apiFiles    *http.Client // api, with more time for a request that carries a file
	apiFinalize *http.Client // api, with more time for a call that finishes an upload
	storage     *http.Client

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
// allows 3 seconds to connect and 8 seconds for the whole answer, 30 seconds
// when the call finalizes an upload or replaces a Video's Source, or 300
// seconds when the request carries a file. Your client's own time limit holds
// for all of them, so allow at least 30 seconds if you upload: Lakeview can
// take 25 seconds to finalize a large file. An API request never follows a redirect, whatever the client's CheckRedirect
// says: the answer that redirects is returned as an [*Error]. Your client
// itself is not changed.
func WithHTTPClient(client *http.Client) Option {
	return func(c *Client) { c.api = client }
}

// WithStorageHTTPClient sets the HTTP client for uploads to presigned storage
// URLs. The default allows 10 seconds to connect and 300 seconds for the
// upload of a part. A storage request never follows a redirect and never
// carries the API token.
func WithStorageHTTPClient(client *http.Client) Option {
	return func(c *Client) { c.storage = client }
}

// New returns a client that sends token as a bearer token. The token may be
// empty for the one call that needs none, TestAccounts.Create: no
// Authorization header is sent then.
func New(token string, options ...Option) *Client {
	defaultAPI := httpClient(3*time.Second, 8*time.Second)
	c := &Client{
		baseURL: DefaultBaseURL,
		token:   func() string { return token },
		api:     defaultAPI,
		storage: httpClient(10*time.Second, 300*time.Second),
		sleep:   sleepFor,
		jitter:  func() time.Duration { return rand.N(time.Second) },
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
	apiFiles, apiFinalize := api, api
	if c.api == defaultAPI {
		apiFiles.Timeout = 300 * time.Second
		apiFinalize.Timeout = 30 * time.Second
	}
	c.api, c.apiFiles, c.apiFinalize = &api, &apiFiles, &apiFinalize
	storage := *c.storage
	storage.CheckRedirect = stay
	c.storage = &storage
	c.initServices()
	return c
}

// httpClientFor returns the HTTP client for an API request. A request that
// carries a file has more time: the file has to travel, and Lakeview may check
// it before it answers. So has a call that finishes an upload: Lakeview answers
// it when storage has put the parts together, which it waits up to 25 seconds for.
func (c *Client) httpClientFor(r *request) *http.Client {
	switch {
	case strings.HasPrefix(r.contentType, "multipart/form-data"):
		return c.apiFiles
	case r.method == http.MethodPost && (strings.HasSuffix(r.path, "/finalize") || strings.HasSuffix(r.path, "/replace-source")):
		return c.apiFinalize
	default:
		return c.api
	}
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
