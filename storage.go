package lakeview

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// StorageError means a request to a presigned storage URL failed for good.
type StorageError struct {
	// Method is PUT for an upload and GET for a download.
	Method string
	// URL is the storage address without its query string, which holds the signature.
	URL string
	// Status is the HTTP status of the answer that failed the request. It is
	// 0 when no answer arrived, and when a download answered well and was
	// then cut short.
	Status int
	Reason string
}

func (e *StorageError) Error() string {
	return fmt.Sprintf("lakeview: storage %s %s: %s", e.Method, e.URL, e.Reason)
}

// Is reports whether target is [ErrStorage].
func (e *StorageError) Is(target error) bool { return target == ErrStorage }

// retryable: no answer, a server error, a timeout or a rate limit can pass on
// a second try. A 2xx that still failed (a PUT without an ETag) cannot.
func (e *StorageError) retryable() bool {
	return e.Status == 0 || e.Status >= 500 || e.Status == http.StatusRequestTimeout || e.Status == http.StatusTooManyRequests
}

// scrub drops the query string of a presigned URL, which is a credential.
func scrub(address string) string {
	parsed, err := url.Parse(address)
	if err != nil {
		return "(unreadable URL)"
	}
	return parsed.Scheme + "://" + parsed.Host + parsed.EscapedPath()
}

// noAnswer builds the error for a storage request that got no answer. The
// HTTP client's own error repeats the full URL, so only its cause is kept,
// and the URL is scrubbed from that too in case a transport repeats it.
func noAnswer(method, address string, err error) *StorageError {
	var wrapped *url.Error
	if errors.As(err, &wrapped) {
		err = wrapped.Err
	}
	cause := strings.ReplaceAll(err.Error(), address, scrub(address))
	if parsed, parseErr := url.Parse(address); parseErr == nil && parsed.RawQuery != "" {
		cause = strings.ReplaceAll(cause, parsed.RawQuery, "")
	}
	return &StorageError{Method: method, URL: scrub(address), Reason: "no answer: " + cause}
}

// retryingStorage runs a transfer up to three times, waiting 100 ms and then 200 ms.
func (c *Client) retryingStorage(ctx context.Context, transfer func() error) error {
	for attempt := 1; ; attempt++ {
		err := transfer()
		var failure *StorageError
		if err == nil || !errors.As(err, &failure) || !failure.retryable() || attempt >= maxTries {
			return err
		}
		if err := c.sleep(ctx, 100*time.Millisecond<<(attempt-1)); err != nil {
			return err
		}
	}
}

// putPart uploads length bytes of file from offset and returns the part's
// ETag exactly as storage sent it, quotes included: finalize needs it unchanged.
func (c *Client) putPart(ctx context.Context, address string, file io.ReaderAt, offset, length int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, address, io.NewSectionReader(file, offset, length))
	if err != nil {
		return "", &StorageError{Method: http.MethodPut, URL: scrub(address), Reason: "the URL cannot be used"}
	}
	req.ContentLength = length
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := c.storage.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", noAnswer(http.MethodPut, address, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", &StorageError{Method: http.MethodPut, URL: scrub(address), Status: resp.StatusCode, Reason: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}
	etag := resp.Header.Get("ETag")
	if etag == "" {
		return "", &StorageError{Method: http.MethodPut, URL: scrub(address), Status: resp.StatusCode, Reason: "the answer has no ETag"}
	}
	return etag, nil
}

// downloadSilence is how long a download may go without a byte before it
// fails. There is no limit on the whole transfer.
const downloadSilence = 60 * time.Second

// silenceTimer is the part of *time.Timer a download uses.
type silenceTimer interface {
	Reset(d time.Duration) bool
	Stop() bool
}

// watched resets the silence timer each time bytes arrive.
type watched struct {
	body  io.Reader
	timer silenceTimer
}

func (w watched) Read(p []byte) (int, error) {
	n, err := w.body.Read(p)
	if n > 0 {
		w.timer.Reset(downloadSilence)
	}
	return n, err
}

// recordingWriter remembers a failed write, so a full disk is not taken for a
// download cut short by the network.
type recordingWriter struct {
	to  io.Writer
	err error
}

func (w *recordingWriter) Write(p []byte) (int, error) {
	n, err := w.to.Write(p)
	if err != nil {
		w.err = err
	}
	return n, err
}

// download fetches address into destination and returns its size. It writes
// to a temporary file beside the destination and moves it into place when
// complete, so a failed download leaves no partial file.
func (c *Client) download(caller context.Context, address, destination string) (written int64, err error) {
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return 0, err
	}
	// The timer cancels the request when storage goes silent, while waiting
	// for the answer or in the middle of the body.
	ctx, cancel := context.WithCancel(caller)
	defer cancel()
	var silent atomic.Bool
	timer := c.newTimer(downloadSilence, func() {
		silent.Store(true)
		cancel()
	})
	defer timer.Stop()
	// stopped says why a transfer ended early: storage went silent, the
	// caller gave up, or else the reason the request itself gives.
	stopped := func(otherwise error) error {
		switch {
		case silent.Load():
			return &StorageError{Method: http.MethodGet, URL: scrub(address), Reason: "no byte arrived for 60 seconds"}
		case caller.Err() != nil:
			return caller.Err()
		}
		return otherwise
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return 0, &StorageError{Method: http.MethodGet, URL: scrub(address), Reason: "the URL cannot be used"}
	}
	resp, err := c.downloads.Do(req)
	if err != nil {
		return 0, stopped(noAnswer(http.MethodGet, address, err))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return 0, &StorageError{Method: http.MethodGet, URL: scrub(address), Status: resp.StatusCode, Reason: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}
	timer.Reset(downloadSilence)

	temp, err := os.CreateTemp(filepath.Dir(destination), ".lkv-*")
	if err != nil {
		return 0, err
	}
	defer func() {
		if err != nil {
			temp.Close()
			os.Remove(temp.Name())
		}
	}()
	file := &recordingWriter{to: temp}
	written, err = io.Copy(file, watched{body: resp.Body, timer: timer})
	if file.err != nil {
		// The disk refused the bytes. Fetching again cannot help, and the
		// caller needs the real reason, so this is not a storage error.
		err = fmt.Errorf("lakeview: writing the download beside %s: %w", destination, file.err)
		return 0, err
	}
	if err == nil && resp.ContentLength >= 0 && written != resp.ContentLength {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		// Cut short on the way: a fresh try can get the whole object.
		err = stopped(&StorageError{Method: http.MethodGet, URL: scrub(address), Reason: "the download was cut short"})
		return 0, err
	}
	if err = temp.Chmod(0o644); err != nil {
		return 0, err
	}
	if err = temp.Close(); err != nil {
		return 0, err
	}
	if err = os.Rename(temp.Name(), destination); err != nil {
		return 0, err
	}
	return written, nil
}
