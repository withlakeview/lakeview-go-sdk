package lakeview

import (
	"context"
	"crypto/rand"
	"strings"
	"time"
)

// TraceIDHeader is the header that carries a request's trace id to the API
// and back.
const TraceIDHeader = "X-Trace-Id"

type traceKey struct{}

// WithTraceID returns a context whose calls send traceID as the X-Trace-Id
// header, so your own logs and Lakeview's can be matched. The id must be a
// ULID: Lakeview replaces any other value with an id of its own, so a call
// with one fails with an [InvalidArgumentError] and sends nothing. Without an
// id, or with a blank one, each call gets a fresh ULID; every request and
// every try of one call carries the same id. Read it back from
// [APIError.TraceID]. Uploads to and downloads from storage never carry it.
func WithTraceID(ctx context.Context, traceID string) context.Context {
	return context.WithValue(ctx, traceKey{}, traceID)
}

// traced returns ctx with a trace id: the caller's, or a fresh one. Every
// public method calls it first, so the requests it sends share one id.
func traced(ctx context.Context) context.Context {
	if id, _ := ctx.Value(traceKey{}).(string); strings.TrimSpace(id) != "" {
		return ctx
	}
	return WithTraceID(ctx, newULID(time.Now()))
}

// validULID reports whether id is a ULID as Lakeview reads one: 26 characters
// of Crockford base32 in either case, the first at most 7.
func validULID(id string) bool {
	if len(id) != 26 || id[0] > '7' {
		return false
	}
	for i := 0; i < len(id); i++ {
		if !strings.ContainsRune("0123456789ABCDEFGHJKMNPQRSTVWXYZabcdefghjkmnpqrstvwxyz", rune(id[i])) {
			return false
		}
	}
	return true
}

// newULID returns a ULID: 48 bits of milliseconds, then 80 random bits, as 26
// characters of Crockford base32. ULIDs made later sort later.
func newULID(now time.Time) string {
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	var raw [16]byte
	ms := uint64(now.UnixMilli())
	for i := 5; i >= 0; i-- {
		raw[i] = byte(ms)
		ms >>= 8
	}
	// crypto/rand.Read never fails on the platforms Go supports.
	_, _ = rand.Read(raw[6:])

	// 128 bits are written 5 at a time from the low end; the first character
	// holds the 3 bits left over.
	var out [26]byte
	for i := 25; i >= 0; i-- {
		out[i] = alphabet[raw[15]&31]
		carry := byte(0)
		for j := range raw {
			next := raw[j] & 31
			raw[j] = raw[j]>>5 | carry<<3
			carry = next
		}
	}
	return string(out[:])
}
