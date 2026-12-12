package lakeview

import (
	"context"
	"fmt"
	"time"
)

// DefaultMaxPolls is how many times Wait and Exports.Library ask for an
// Operation before they give up, unless the caller sets another number.
const DefaultMaxPolls = 600

// The statuses of an Operation.
const (
	OperationQueued    = "queued"
	OperationRunning   = "running"
	OperationSucceeded = "succeeded"
	OperationFailed    = "failed"
	OperationCancelled = "cancelled"
)

// OperationFailedError means a waited Operation or Export ended failed or cancelled.
type OperationFailedError struct {
	OperationID   string
	OperationType string
	// Status is "failed" or "cancelled".
	Status string
	// ErrorClass and ErrorReason are empty when the Operation carries no error.
	ErrorClass  string
	ErrorReason string
}

func (e *OperationFailedError) Error() string {
	return fmt.Sprintf("lakeview: operation %s (%s) ended %s: %s", e.OperationID, e.OperationType, e.Status, e.ErrorReason)
}

// Is reports whether target is [ErrOperationFailed].
func (e *OperationFailedError) Is(target error) bool { return target == ErrOperationFailed }

// OperationTimedOutError means a waited Operation or Export was not final
// after the last allowed poll. It may still finish: wait again or read it later.
type OperationTimedOutError struct {
	OperationID string
	LastStatus  string
	MaxPolls    int
}

func (e *OperationTimedOutError) Error() string {
	return fmt.Sprintf("lakeview: operation %s was still %s after %d polls", e.OperationID, e.LastStatus, e.MaxPolls)
}

// Is reports whether target is [ErrOperationTimedOut].
func (e *OperationTimedOutError) Is(target error) bool { return target == ErrOperationTimedOut }

// UnexpectedOperationStatusError means an Operation has a status this version
// of the package does not know.
type UnexpectedOperationStatusError struct {
	OperationID string
	Status      string
}

func (e *UnexpectedOperationStatusError) Error() string {
	return fmt.Sprintf("lakeview: operation %s has the unknown status %q", e.OperationID, e.Status)
}

// Is reports whether target is [ErrUnexpectedOperationStatus].
func (e *UnexpectedOperationStatusError) Is(target error) bool {
	return target == ErrUnexpectedOperationStatus
}

// WaitOption changes how Wait and Exports.Library poll.
type WaitOption func(*waitOptions)

type waitOptions struct{ maxPolls int }

// WithMaxPolls sets how many times to ask before giving up with an
// [OperationTimedOutError]. The default is [DefaultMaxPolls].
func WithMaxPolls(maxPolls int) WaitOption {
	return func(o *waitOptions) { o.maxPolls = maxPolls }
}

// polled is what one poll of an Operation or Export told us.
type polled struct {
	id, kind, status        string
	errorClass, errorReason string
	ownWait, documentWait   *int64
}

// Wait polls an Operation at the pace the server asks for and returns it once
// it has succeeded. It returns an [OperationFailedError] when the Operation
// ends failed or cancelled, and an [OperationTimedOutError] when it is not
// final after the last poll.
func (s *OperationsService) Wait(ctx context.Context, operationID string, options ...WaitOption) (*Operation, error) {
	ctx = traced(ctx)
	var latest *OperationDocument
	err := s.c.pollUntilSucceeded(ctx, operationID, options, func() (polled, error) {
		document, err := s.Get(ctx, operationID)
		if err != nil {
			return polled{}, err
		}
		latest = document
		p := polled{id: document.ID, kind: document.Type, status: document.Status, ownWait: document.PollAfterSeconds, documentWait: document.Meta.PollAfterSeconds}
		if document.Error != nil {
			p.errorClass, p.errorReason = text(document.Error.Class), text(document.Error.Reason)
		}
		return p, nil
	})
	if err != nil {
		return nil, err
	}
	return &latest.Operation, nil
}

func (c *Client) pollUntilSucceeded(ctx context.Context, id string, options []WaitOption, poll func() (polled, error)) error {
	settings := waitOptions{maxPolls: DefaultMaxPolls}
	for _, option := range options {
		option(&settings)
	}
	last := ""
	for attempt := 1; attempt <= settings.maxPolls; attempt++ {
		latest, err := poll()
		if err != nil {
			return err
		}
		switch latest.status {
		case OperationSucceeded:
			return nil
		case OperationFailed, OperationCancelled:
			return &OperationFailedError{OperationID: latest.id, OperationType: latest.kind, Status: latest.status, ErrorClass: latest.errorClass, ErrorReason: latest.errorReason}
		case OperationQueued, OperationRunning:
		default:
			return &UnexpectedOperationStatusError{OperationID: latest.id, Status: latest.status}
		}
		last = latest.status
		if attempt < settings.maxPolls {
			seconds := 2.0
			if latest.ownWait != nil {
				seconds = float64(*latest.ownWait)
			} else if latest.documentWait != nil {
				seconds = float64(*latest.documentWait)
			}
			wait := time.Duration(clampSeconds(seconds))*time.Second + c.jitter()
			if err := c.sleep(ctx, wait); err != nil {
				return err
			}
		}
	}
	return &OperationTimedOutError{OperationID: id, LastStatus: last, MaxPolls: settings.maxPolls}
}
