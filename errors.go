package lakeview

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
)

// Kind names what went wrong. Every error this package makes has one, and
// each Kind is itself an error, so errors.Is(err, lakeview.ErrRateLimited)
// tells the kinds apart. For the details use errors.As with the error's own
// type, such as *[APIError]. Two errors are passed on as they are and have no
// Kind: the context's, when it ends a call, and the file system's, when a
// download cannot be written.
type Kind string

func (k Kind) Error() string { return "lakeview: " + string(k) }

// The kinds of an [APIError]: one for each error code of the API, and
// ErrUnknown for a code this version does not know.
const (
	ErrValidationFailed            Kind = "validation_failed"
	ErrResourceNotFound            Kind = "resource_not_found"
	ErrMethodNotAllowed            Kind = "method_not_allowed"
	ErrIdempotencyKeyReused        Kind = "idempotency_key_reused"
	ErrIdempotencyConflictInFlight Kind = "idempotency_conflict_in_flight"
	ErrLiveStreamStateConflict     Kind = "live_stream_state_conflict"
	ErrConflict                    Kind = "conflict"
	ErrRequestRejected             Kind = "request_rejected"
	ErrForbidden                   Kind = "forbidden"
	ErrMissingAbility              Kind = "missing_ability"
	ErrTeamBlocked                 Kind = "team_blocked"
	ErrUnauthenticated             Kind = "unauthenticated"
	ErrRateLimited                 Kind = "rate_limited"
	ErrStorageQuotaExceeded        Kind = "storage_quota_exceeded"
	ErrFeatureNotOnPlan            Kind = "feature_not_on_plan"
	ErrAllowanceExceeded           Kind = "allowance_exceeded"
	ErrOverageBudgetExceeded       Kind = "overage_budget_exceeded"
	ErrLiveAllowanceExhausted      Kind = "live_allowance_exhausted"
	ErrLiveConcurrencyLimitReached Kind = "live_concurrency_limit_reached"
	ErrProviderBudgetExhausted     Kind = "provider_budget_exhausted"
	ErrLiveCapacityUnavailable     Kind = "live_capacity_unavailable"
	ErrLiveDisabled                Kind = "live_disabled"
	ErrLiveBridgeDispatchFailed    Kind = "live_bridge_dispatch_failed"
	ErrServiceUnavailable          Kind = "service_unavailable"
	ErrServerError                 Kind = "server_error"
	ErrUnknown                     Kind = "unknown"
)

// The kinds of the errors this package raises itself.
const (
	ErrMissingField              Kind = "missing_field"
	ErrListPaging                Kind = "list_paging"
	ErrTransport                 Kind = "transport"
	ErrOperationFailed           Kind = "operation_failed"
	ErrOperationTimedOut         Kind = "operation_timed_out"
	ErrUnexpectedOperationStatus Kind = "unexpected_operation_status"
	ErrStorage                   Kind = "storage"
	ErrUnsafeExportKey           Kind = "unsafe_export_key"
	ErrExportManifestMissing     Kind = "export_manifest_missing"
	ErrExportObjectMissing       Kind = "export_object_missing"
	ErrInvalidArgument           Kind = "invalid_argument"
)

// The categories that group the kinds of an [APIError].
const (
	CategoryInvalidRequest = "invalid_request"
	CategoryAuthentication = "authentication"
	CategoryAuthorization  = "authorization"
	CategoryRateLimit      = "rate_limit"
	CategoryQuota          = "quota"
	CategoryProvider       = "provider"
	CategoryServer         = "server"
)

// The category a kind has when the answer names none.
var kindCategories = map[Kind]string{
	ErrValidationFailed: CategoryInvalidRequest, ErrResourceNotFound: CategoryInvalidRequest,
	ErrMethodNotAllowed: CategoryInvalidRequest, ErrIdempotencyKeyReused: CategoryInvalidRequest,
	ErrIdempotencyConflictInFlight: CategoryInvalidRequest, ErrLiveStreamStateConflict: CategoryInvalidRequest,
	ErrConflict: CategoryInvalidRequest, ErrRequestRejected: CategoryInvalidRequest,
	ErrForbidden: CategoryAuthorization, ErrMissingAbility: CategoryAuthorization, ErrTeamBlocked: CategoryAuthorization,
	ErrUnauthenticated:      CategoryAuthentication,
	ErrRateLimited:          CategoryRateLimit,
	ErrStorageQuotaExceeded: CategoryQuota, ErrFeatureNotOnPlan: CategoryQuota, ErrAllowanceExceeded: CategoryQuota,
	ErrOverageBudgetExceeded: CategoryQuota, ErrLiveAllowanceExhausted: CategoryQuota, ErrLiveConcurrencyLimitReached: CategoryQuota,
	ErrProviderBudgetExhausted: CategoryProvider, ErrLiveCapacityUnavailable: CategoryProvider,
	ErrLiveDisabled: CategoryProvider, ErrLiveBridgeDispatchFailed: CategoryProvider,
	ErrServiceUnavailable: CategoryServer, ErrServerError: CategoryServer,
}

// APIError is an error answer of the API. Text fields are empty when the
// answer did not carry them.
type APIError struct {
	// Kind is the error code when this version knows it, otherwise ErrUnknown.
	Kind Kind
	// Code is the error code exactly as sent, known or not.
	Code        string
	Status      int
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
	// TraceID is the request's trace id as the API answered it. Quote it when
	// you write to support.
	TraceID string
	// Errors holds every entry of the error answer, in the order sent. The
	// fields above describe the first; a validation error has one entry for
	// each field that failed.
	Errors []APIErrorEntry
}

// APIErrorEntry is one entry of an error answer. For a validation error it
// says which field of the request failed and why.
type APIErrorEntry struct {
	Code   string
	Title  string
	Detail string
	// Pointer names the failed field of a request body as a JSON pointer,
	// such as "/title". Empty when the entry is not about a body field.
	Pointer string
	// Parameter names the failed query parameter, such as "filter[status]".
	// Empty when the entry is not about one.
	Parameter string
}

func (e *APIError) Error() string {
	text := e.Title
	if e.Detail != "" {
		text = e.Detail
	}
	return fmt.Sprintf("lakeview: %s (HTTP %d): %s (trace id %s)", string(e.Kind), e.Status, text, e.TraceID)
}

// Is reports whether target is this error's [Kind].
func (e *APIError) Is(target error) bool { return target == e.Kind }

func apiErrorFrom(status int, header http.Header, body []byte) *APIError {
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
	e := &APIError{Kind: ErrUnknown, Status: status, Retryable: status == 429 || status >= 500}
	var hint any
	for _, entry := range document.Errors {
		var source struct {
			Pointer   *string `json:"pointer"`
			Parameter *string `json:"parameter"`
		}
		if len(entry.Source) > 0 && json.Unmarshal(entry.Source, &source) != nil {
			source.Pointer, source.Parameter = nil, nil
		}
		e.Errors = append(e.Errors, APIErrorEntry{
			Code: text(entry.Code), Title: text(entry.Title), Detail: text(entry.Detail),
			Pointer: text(source.Pointer), Parameter: text(source.Parameter),
		})
	}
	if len(document.Errors) > 0 {
		first := document.Errors[0]
		e.Code, e.Title, e.Detail = text(first.Code), text(first.Title), text(first.Detail)
		e.Remediation, e.Category, e.DocsURL = text(first.Meta.Remediation), text(first.Meta.Category), text(first.Links.About)
		if category, known := kindCategories[Kind(e.Code)]; known {
			e.Kind = Kind(e.Code)
			if e.Category == "" {
				e.Category = category
			}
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
		e.RetryAfterSeconds = Ptr(clampSeconds(seconds))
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

// clampSeconds rounds a wait the server asked for up to whole seconds and
// keeps it between 1 and 300, so a wrong hint can neither spin nor stall a caller.
func clampSeconds(seconds float64) int {
	return int(math.Max(1, math.Min(300, math.Ceil(seconds))))
}

// MissingFieldError means a successful answer left out, or sent as null, a
// field the API always sends. The request may still have succeeded on the
// server, so read the resource again before repeating a write.
type MissingFieldError struct {
	// Field is the field's name, without its parents.
	Field  string
	Status int
}

func (e *MissingFieldError) Error() string {
	return fmt.Sprintf("lakeview: the answer (HTTP %d) has no %q, a field the API always sends", e.Status, e.Field)
}

// Is reports whether target is [ErrMissingField].
func (e *MissingFieldError) Is(target error) bool { return target == ErrMissingField }

// ListPagingError means a list could not be read whole. When Retryable is
// true the list kept changing while it was read: ask for it again.
type ListPagingError struct {
	Reason    string
	Retryable bool
}

func (e *ListPagingError) Error() string { return "lakeview: " + e.Reason }

// Is reports whether target is [ErrListPaging].
func (e *ListPagingError) Is(target error) bool { return target == ErrListPaging }

// TransportError means no answer arrived on any try of an API request.
type TransportError struct {
	Err error
	// TraceID is the trace id the request was sent with.
	TraceID string
}

func (e *TransportError) Error() string {
	return "lakeview: no answer from the API: " + e.Err.Error() + " (trace id " + e.TraceID + ")"
}
func (e *TransportError) Unwrap() error { return e.Err }

// Is reports whether target is [ErrTransport].
func (e *TransportError) Is(target error) bool { return target == ErrTransport }

// InvalidArgumentError means the caller's input cannot work, such as a
// missing or empty file.
type InvalidArgumentError struct {
	Reason string
}

func (e *InvalidArgumentError) Error() string { return "lakeview: " + e.Reason }

// Is reports whether target is [ErrInvalidArgument].
func (e *InvalidArgumentError) Is(target error) bool { return target == ErrInvalidArgument }
