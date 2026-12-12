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
	// idempotencyKey is the caller's own key for a write. Empty means a fresh one.
	idempotencyKey string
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
	var missing *MissingFieldError
	if errors.As(err, &missing) {
		return &MissingFieldError{Field: missing.Field, Status: status}
	}
	var mismatch *json.UnmarshalTypeError
	if errors.As(err, &mismatch) && mismatch.Field != "" {
		return &MissingFieldError{Field: mismatch.Field[strings.LastIndexByte(mismatch.Field, '.')+1:], Status: status}
	}
	return fmt.Errorf("lakeview: the answer (HTTP %d) could not be read: %w", status, err)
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
	ctx = traced(ctx)
	traceID, _ := ctx.Value(traceKey{}).(string)
	// Lakeview replaces a trace id that is not a ULID with one of its own,
	// and the caller would then search their logs for an id that never arrived.
	if !validULID(traceID) {
		return 0, nil, &InvalidArgumentError{Reason: fmt.Sprintf("the trace id %q is not a ULID, so Lakeview would not use it", traceID)}
	}
	key := r.idempotencyKey
	switch {
	case r.method == http.MethodGet:
		key = ""
	case key == "":
		key = newUUID()
	case !headerSafe(key):
		return 0, nil, &InvalidArgumentError{Reason: "the idempotency key cannot be sent as a header: use printable ASCII characters only"}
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

		status, header, body, err := c.sendOnce(ctx, r, address, key, traceID)
		if err != nil {
			if ctx.Err() != nil {
				return 0, nil, ctx.Err()
			}
			failure = &TransportError{Err: err, TraceID: traceID}
			continue
		}
		if status >= 200 && status < 300 {
			return status, body, nil
		}
		apiError := apiErrorFrom(status, header, body)
		if apiError.TraceID = header.Get(TraceIDHeader); apiError.TraceID == "" {
			apiError.TraceID = traceID
		}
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

func (c *Client) sendOnce(ctx context.Context, r *request, address, key, traceID string) (int, http.Header, []byte, error) {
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
	req.Header.Set(TraceIDHeader, traceID)
	if r.dryRun {
		req.Header.Set("Prefer", "dry-run")
	}
	resp, err := c.api.Do(req)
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

// newUUID returns a random version 4 UUID.
func newUUID() string {
	var b [16]byte
	// crypto/rand.Read never fails on the platforms Go supports.
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// headerSafe reports whether value is printable ASCII, which every server
// and proxy takes as a header value.
func headerSafe(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] < 0x20 || value[i] > 0x7e {
			return false
		}
	}
	return true
}

// encodeJSON writes a params struct as a request body. A params struct
// refuses what cannot be sent, such as a Folder id that is not a number, and
// that refusal is returned as it is, not wrapped in encoding/json's own error.
func encodeJSON(p any) ([]byte, error) {
	body, err := json.Marshal(p)
	var invalid *InvalidArgumentError
	if errors.As(err, &invalid) {
		return nil, invalid
	}
	return body, err
}

// numericID is an id the API takes as a JSON number. Go holds it as a string,
// as it holds every id, and it is written without its quotes.
type numericID string

func (id numericID) MarshalJSON() ([]byte, error) {
	whole := id != "" && (id[0] != '0' || len(id) == 1)
	for i := 0; i < len(id); i++ {
		whole = whole && id[i] >= '0' && id[i] <= '9'
	}
	if !whole {
		return nil, &InvalidArgumentError{Reason: fmt.Sprintf("the id %q cannot be sent: this id is a whole number, as in the ID of a Folder or a Field Schema", string(id))}
	}
	return []byte(id), nil
}

func numericNullable(n Nullable[string]) Nullable[numericID] {
	return Nullable[numericID]{value: numericID(n.value), state: n.state}
}

// checkID refuses an id that cannot name one resource. An empty id turns the
// path into the one for the whole list, and a server or proxy can read "."
// and ".." as folders and answer for another path.
func checkID(argument, id string) error {
	if id == "" || id == "." || id == ".." {
		return &InvalidArgumentError{Reason: fmt.Sprintf(`%s is %q, which cannot be an id: an id is never empty, "." or ".."`, argument, id)}
	}
	return nil
}

// joined writes a list as the one comma-separated value the API reads.
func joined[T ~string](list []T) string {
	parts := make([]string, len(list))
	for i, entry := range list {
		parts[i] = string(entry)
	}
	return strings.Join(parts, ",")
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
			return nil, "", &InvalidArgumentError{Reason: "the file for " + name + " has no content"}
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
