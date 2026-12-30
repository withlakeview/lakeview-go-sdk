package lakeview

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"
)

const maxTries = 3

// request is one API request before it is sent.
type request struct {
	method      string
	path        string // below the API address, path parameters already encoded
	query       url.Values
	body        []byte
	contentType string
	dryRun      bool
}

// call sends r and reads a successful answer into out, when out is not nil.
func (c *Client) call(ctx context.Context, r *request, out any) error {
	status, body, err := c.send(ctx, r)
	if err != nil || out == nil {
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return readError(status, err)
	}
	return nil
}

// readError turns a failure to read a successful answer into the error the
// caller gets. A field of the wrong type is as absent as a missing one.
func readError(status int, err error) error {
	var missing *Error
	var mismatch *json.UnmarshalTypeError
	switch {
	case errors.As(err, &missing):
	case errors.As(err, &mismatch) && mismatch.Field != "":
		missing = missingField(mismatch.Field[strings.LastIndexByte(mismatch.Field, '.')+1:])
	default:
		missing = &Error{Kind: ErrMissingField, Detail: "the answer could not be read: " + err.Error()}
	}
	missing.Status = status
	return missing
}

// send sends r up to three times and returns the first successful answer.
// It tries again when no answer arrived or the error says a retry can work.
// Every try of a write carries the same idempotency key, so a retry never
// applies a change twice.
func (c *Client) send(ctx context.Context, r *request) (int, []byte, error) {
	address := c.baseURL + r.path
	if len(r.query) > 0 {
		address += "?" + r.query.Encode()
	}
	key := ""
	if r.method != http.MethodGet {
		var err error
		if key, err = keyFor(ctx); err != nil {
			return 0, nil, err
		}
	}

	var failure error
	var hint time.Duration
	for try := 1; try <= maxTries; try++ {
		if try > 1 {
			backoff := 250 * time.Millisecond << (try - 2)
			if err := c.sleep(ctx, backoff+hint); err != nil {
				return 0, nil, err
			}
		}
		hint = 0

		status, header, body, err := c.sendOnce(ctx, r, address, key)
		if err != nil {
			if ctx.Err() != nil {
				return 0, nil, ctx.Err()
			}
			failure = &Error{Kind: ErrTransport, Detail: "no answer from the API: " + err.Error(), Err: err}
			continue
		}
		if status >= 200 && status < 300 {
			return status, body, nil
		}
		apiError := apiErrorFrom(status, header, body)
		if !apiError.Retryable {
			return 0, nil, apiError
		}
		failure = apiError
		if apiError.RetryAfterSeconds != nil {
			// The random extra keeps many clients from coming back at the same moment.
			hint = time.Duration(*apiError.RetryAfterSeconds)*time.Second + c.jitter()
		}
	}
	return 0, nil, failure
}

func (c *Client) sendOnce(ctx context.Context, r *request, address, key string) (int, http.Header, []byte, error) {
	var body io.Reader
	if r.body != nil {
		body = bytes.NewReader(r.body)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, address, body)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Accept", "application/vnd.api+json")
	req.Header.Set("User-Agent", userAgent)
	if token := c.token(); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if r.contentType != "" {
		req.Header.Set("Content-Type", r.contentType)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	if r.dryRun {
		req.Header.Set("Prefer", "dry-run")
	}
	resp, err := c.httpClientFor(r).Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, nil, err
	}
	return resp.StatusCode, resp.Header, answer, nil
}

type idempotencyKey struct{}

// WithIdempotencyKey returns a context that sends key with a write, in place of
// the one the SDK makes for each call. Make the same call with the same key
// again, from another process too, and Lakeview does not apply it twice:
//
//	client.Videos.Reprocess(lakeview.WithIdempotencyKey(ctx, "reprocess-"+id), id, params)
//
// A key is 1 to 255 printable ASCII characters and not only spaces; any other
// is refused with [ErrInvalidArgument]. Use it for one write: two different ones cannot share a
// key. An upload in parts is more than one write, so it takes none. A read
// ignores it, and so do the few writes that Lakeview reads no key for, such as
// making a test account.
func WithIdempotencyKey(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, idempotencyKey{}, key)
}

// keyFor is the idempotency key of a write: the caller's own or a new one.
func keyFor(ctx context.Context) (string, error) {
	key, given := ctx.Value(idempotencyKey{}).(string)
	if !given {
		return newUUID(), nil
	}
	unprintable := func(r rune) bool { return r < ' ' || r > '~' }
	if len(key) > 255 || strings.TrimSpace(key) == "" || strings.ContainsFunc(key, unprintable) {
		return "", invalidArgument("an idempotency key is 1 to 255 printable ASCII characters")
	}
	return key, nil
}

// refuseOwnKey is for what sends several writes in one call.
func refuseOwnKey(ctx context.Context) error {
	if ctx.Value(idempotencyKey{}) == nil {
		return nil
	}
	return invalidArgument("an upload is more than one write, and one key cannot stand for them all; call it without WithIdempotencyKey")
}

// newUUID returns a random version 4 UUID.
func newUUID() string {
	var b [16]byte
	// crypto/rand.Read never fails on the platforms Go supports.
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// checkID refuses an id that cannot name one resource. An empty id turns the
// path into the one for the whole list, and a server or proxy can read "."
// and ".." as folders and answer for another path.
func checkID(argument, id string) error {
	if id == "" || id == "." || id == ".." {
		return invalidArgument(`%s is %q, which cannot be an id: an id is never empty, "." or ".."`, argument, id)
	}
	return nil
}

// escape percent-encodes a path parameter so that only A-Z a-z 0-9 - _ . ~
// stay as they are. An id with a slash or dots can then never reach another path.
func escape(parameter string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(parameter); i++ {
		ch := parameter[i]
		switch {
		case ch >= 'A' && ch <= 'Z', ch >= 'a' && ch <= 'z', ch >= '0' && ch <= '9',
			ch == '-', ch == '_', ch == '.', ch == '~':
			b.WriteByte(ch)
		default:
			b.WriteByte('%')
			b.WriteByte(hex[ch>>4])
			b.WriteByte(hex[ch&15])
		}
	}
	return b.String()
}

// setQuery adds a query parameter from a params field: a nil pointer, a nil
// slice or a [Nullable] left at its zero value is left out, and each entry of
// a slice is sent under the same name.
func setQuery(query url.Values, name string, value any) {
	if nullable, ok := value.(interface{ queryValue() (any, bool) }); ok {
		inner, sent := nullable.queryValue()
		if !sent {
			return
		}
		value = inner
	}
	v := reflect.ValueOf(value)
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return
		}
		v = v.Elem()
	}
	if v.Kind() == reflect.Slice {
		for i := range v.Len() {
			query.Add(name, queryText(v.Index(i)))
		}
		return
	}
	query.Set(name, queryText(v))
}

// joinWords is a list as the one query value the API reads it from.
func joinWords[T ~string](words []T) string {
	parts := make([]string, len(words))
	for i, word := range words {
		parts[i] = string(word)
	}
	return strings.Join(parts, ",")
}

func queryText(v reflect.Value) string {
	switch v.Kind() {
	case reflect.Bool:
		// Laravel reads 1 and 0 as booleans in a query string, not true and false.
		if v.Bool() {
			return "1"
		}
		return "0"
	case reflect.Int64, reflect.Int:
		return strconv.FormatInt(v.Int(), 10)
	default:
		return v.String()
	}
}

// File is a file sent in a request, such as a captions file.
type File struct {
	// Name is the file's name as the API sees it, such as "captions.vtt".
	Name    string
	Content io.Reader
}

// multipartBody builds a multipart/form-data body from text fields and files.
func multipartBody(fields map[string]string, files map[string]File) ([]byte, string, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for name, value := range fields {
		if err := writer.WriteField(name, value); err != nil {
			return nil, "", err
		}
	}
	for name, file := range files {
		if file.Content == nil {
			return nil, "", invalidArgument("the file for %s has no content", name)
		}
		part, err := writer.CreateFormFile(name, file.Name)
		if err != nil {
			return nil, "", err
		}
		if _, err := io.Copy(part, file.Content); err != nil {
			return nil, "", err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return body.Bytes(), writer.FormDataContentType(), nil
}
