package lakeview

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
)

// Kind names what went wrong. Each Kind is itself an error, so
// errors.Is(err, lakeview.ErrRateLimited) tells the kinds apart; the details
// are on [*Error], through errors.As.
type Kind string

func (k Kind) Error() string { return "lakeview: " + string(k) }

// ErrUnknown is the kind of an error answer whose code this version does not
// know, or that has none. The kinds of the codes it knows are generated from
// the API description, one for each code.
const ErrUnknown Kind = "unknown"

// The kinds of the errors this package raises itself.
const (
	// ErrMissingField means a successful answer lacks required data or has
	// a resource without id or attributes, a list page without its paging
	// fields or a field of the wrong type. The SDK does not retry the call.
	ErrMissingField Kind = "missing_field"
	// ErrListPaging: a list could not be read whole.
	ErrListPaging Kind = "list_paging"
	// ErrTransport: no answer arrived on any try of an API request.
	ErrTransport Kind = "transport"
	// ErrStorage: a request to a presigned storage URL failed for good.
	ErrStorage Kind = "storage"
	// ErrInvalidArgument: the caller's input cannot work; nothing was sent.
	ErrInvalidArgument Kind = "invalid_argument"
)

// Error is every error this package makes. Only a context's own error, when
// it ends a call, is passed on as it is. A field is empty when it does not
// apply or the answer did not carry it.
type Error struct {
	// Kind is the API's error code when this version knows it, ErrUnknown for
	// any other error answer, or one of the package's own kinds.
	Kind Kind
	// Code is the API's error code exactly as sent, known or not.
	Code string
	// Status is the HTTP status of the answer; 0 when no answer arrived.
	Status int
	// Category is the group the API puts the error in, one of the Category
	// constants. It is the answer's own word: empty when the answer has none.
	Category    string
	Title       string
	Detail      string
	Remediation string
	DocsURL     string
	// Retryable says whether sending the same request again can succeed.
	Retryable bool
	// RetryAfterSeconds is how long the server asks to wait, between 1 and
	// 300, or nil when it did not say.
	RetryAfterSeconds *int
	// Cost is the cost estimate a quota or budget error carries, when it has one.
	Cost *OperationCost
	// TraceID is the answer's X-Trace-Id header. Quote it when you write to support.
	TraceID string
	// Errors holds every entry of an error answer, in the order sent. The
	// fields above describe the first; a validation error has one entry for
	// each field that failed.
	Errors []ErrorEntry
	// Field is the missing field's name, without its parents, for ErrMissingField.
	Field string
	// Err is the cause when no answer arrived from the API.
	Err error
}

// ErrorEntry is one entry of an error answer. For a validation error it says
// which field of the request failed and why.
type ErrorEntry struct {
	Code   string
	Title  string
	Detail string
	// Pointer names the failed field of a request body as a JSON pointer,
	// such as "/title"; Parameter names the failed query parameter.
	Pointer   string
	Parameter string
}

func (e *Error) Error() string {
	message := "lakeview: " + string(e.Kind)
	if e.Status != 0 {
		message += fmt.Sprintf(" (HTTP %d)", e.Status)
	}
	if e.Detail != "" {
		message += ": " + e.Detail
	} else if e.Title != "" {
		message += ": " + e.Title
	}
	if e.TraceID != "" {
		message += " (trace id " + e.TraceID + ")"
	}
	return message
}

// Is reports whether target is this error's [Kind].
func (e *Error) Is(target error) bool { return target == e.Kind }

// Unwrap returns the cause, when there is one.
func (e *Error) Unwrap() error { return e.Err }

func invalidArgument(format string, args ...any) *Error {
	return &Error{Kind: ErrInvalidArgument, Detail: fmt.Sprintf(format, args...)}
}

func missingField(field string) *Error {
	return &Error{Kind: ErrMissingField, Field: field, Detail: fmt.Sprintf("the answer has no %q, a field the API always sends", field)}
}

func apiErrorFrom(status int, header http.Header, body []byte) *Error {
	var document struct {
		Errors []struct {
			Code   *string `json:"code"`
			Title  *string `json:"title"`
			Detail *string `json:"detail"`
			// Read on its own below: a source of an unexpected shape must
			// not cost the entry its code and its retry rule.
			Source json.RawMessage `json:"source"`
			Meta   struct {
				Retryable         any     `json:"retryable"`
				RetryAfterSeconds any     `json:"retry_after_seconds"`
				Remediation       *string `json:"remediation"`
				Category          *string `json:"category"`
			} `json:"meta"`
			Links struct {
				About *string `json:"about"`
			} `json:"links"`
		} `json:"errors"`
		Meta struct {
			Cost json.RawMessage `json:"cost"`
		} `json:"meta"`
	}
	// A body that is not an error document leaves everything empty, which
	// reads as an unknown error with the status' own retry rule.
	if json.Unmarshal(body, &document) != nil {
		document.Errors = nil
	}
	e := &Error{Kind: ErrUnknown, Status: status, Retryable: status == 429 || status >= 500, TraceID: header.Get("X-Trace-Id")}
	var hint any
	for _, entry := range document.Errors {
		var source struct {
			Pointer   *string `json:"pointer"`
			Parameter *string `json:"parameter"`
		}
		if len(entry.Source) > 0 && json.Unmarshal(entry.Source, &source) != nil {
			source.Pointer, source.Parameter = nil, nil
		}
		e.Errors = append(e.Errors, ErrorEntry{
			Code: text(entry.Code), Title: text(entry.Title), Detail: text(entry.Detail),
			Pointer: text(source.Pointer), Parameter: text(source.Parameter),
		})
	}
	if len(document.Errors) > 0 {
		first := document.Errors[0]
		e.Code, e.Title, e.Detail = text(first.Code), text(first.Title), text(first.Detail)
		e.Remediation, e.Category, e.DocsURL = text(first.Meta.Remediation), text(first.Meta.Category), text(first.Links.About)
		if apiKinds[Kind(e.Code)] {
			e.Kind = Kind(e.Code)
		}
		if retryable, ok := first.Meta.Retryable.(bool); ok {
			e.Retryable = retryable
		}
		hint = first.Meta.RetryAfterSeconds
	}
	seconds, ok := number(hint)
	if !ok {
		seconds, ok = number(header.Get("Retry-After"))
	}
	if ok {
		// Rounded up to whole seconds and kept between 1 and 300, so a wrong
		// hint can neither spin nor stall a caller.
		e.RetryAfterSeconds = Ptr(int(math.Max(1, math.Min(300, math.Ceil(seconds)))))
	}
	var cost OperationCost
	if len(document.Meta.Cost) > 0 && json.Unmarshal(document.Meta.Cost, &cost) == nil {
		e.Cost = &cost
	}
	return e
}

func text(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func number(v any) (float64, bool) {
	switch v := v.(type) {
	case float64:
		return v, true
	case string:
		f, err := strconv.ParseFloat(v, 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	}
	return 0, false
}
