package lakeview

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// SignatureHeader is the header that carries a signature over a webhook
// delivery's body alone.
const SignatureHeader = "Signature"

// TimestampedSignatureHeader is the header that carries the time a webhook
// delivery was sent and a signature over that time and the body. Its value is
// "t=<seconds>,v1=<hex>".
const TimestampedSignatureHeader = "Lakeview-Signature"

// DefaultWebhookTolerance is how far the time in the TimestampedSignatureHeader
// may be from the clock, earlier or later, when WebhookCheck sets no Tolerance.
const DefaultWebhookTolerance = 5 * time.Minute

// WebhookCheck says how VerifyWebhook judges a delivery. The zero value requires
// TimestampedSignatureHeader and uses DefaultWebhookTolerance.
type WebhookCheck struct {
	// Tolerance is how far the delivery's time may be from the clock, earlier
	// or later. Zero means DefaultWebhookTolerance.
	Tolerance time.Duration
	// AllowMissingTimestamp lets a delivery without TimestampedSignatureHeader
	// pass on its SignatureHeader alone. There is no way to check its age.
	//
	// Deprecated: Use only until you fix a proxy that drops Lakeview-Signature
	// or test fixtures signed with Signature alone. This option will be
	// removed in a later release.
	AllowMissingTimestamp bool
	// RequireTimestamp requires TimestampedSignatureHeader even when
	// AllowMissingTimestamp is set.
	//
	// Deprecated: The zero value of WebhookCheck already requires the
	// timestamp. This field only overrides AllowMissingTimestamp.
	RequireTimestamp bool
	// Now is the clock. Nil means time.Now; set it in a test.
	Now func() time.Time
}

// VerifyWebhookSignature reports whether signature is the lower-case hex
// HMAC-SHA256 of body under any one of the secrets. Pass the raw body, exactly
// as received. Give two secrets while rotating one. An empty secret never
// matches.
//
// This checks the SignatureHeader alone. It knows nothing of time, so it gives
// no protection against a replay: a captured delivery passes it for ever. Use
// VerifyWebhook, which also reads the TimestampedSignatureHeader.
func VerifyWebhookSignature(secrets []string, body []byte, signature string) bool {
	return matchesUnderASecret(secrets, [][]byte{body}, []string{signature})
}

// VerifyWebhook reports whether a webhook delivery came from Lakeview.
// By default it requires a fresh timestamped signature. Pass the raw body,
// exactly as received, and the request's headers.
//
// A delivery with a TimestampedSignatureHeader is judged by it alone: its
// signature must be the lower-case hex HMAC-SHA256, under one of the secrets,
// of the time, a dot and the body, and its time at most the tolerance from the
// clock. A good SignatureHeader never makes up for a bad one.
//
// By default, VerifyWebhook refuses a delivery without TimestampedSignatureHeader.
// If AllowMissingTimestamp is set and RequireTimestamp is not, it checks
// such a delivery with VerifyWebhookSignature alone.
//
// A captured delivery still passes inside the tolerance, so make your handler
// ignore an event id it has already handled.
func VerifyWebhook(secrets []string, body []byte, header http.Header, check WebhookCheck) bool {
	timestamped := header.Values(TimestampedSignatureHeader)
	if len(timestamped) == 0 {
		return check.AllowMissingTimestamp && !check.RequireTimestamp &&
			VerifyWebhookSignature(secrets, body, header.Get(SignatureHeader))
	}

	var times, signatures []string
	for _, part := range strings.Split(timestamped[0], ",") {
		name, value, _ := strings.Cut(part, "=")
		switch name {
		case "t":
			times = append(times, value)
		case "v1":
			signatures = append(signatures, value)
		}
	}
	if len(times) != 1 || len(times[0]) > 15 || strings.Trim(times[0], "0123456789") != "" {
		return false
	}
	sent, err := strconv.ParseInt(times[0], 10, 64)
	if err != nil {
		return false
	}

	now := time.Now
	if check.Now != nil {
		now = check.Now
	}
	tolerance := check.Tolerance
	if tolerance == 0 {
		tolerance = DefaultWebhookTolerance
	}
	if age := now().Sub(time.Unix(sent, 0)); age > tolerance || age < -tolerance {
		return false
	}

	return matchesUnderASecret(secrets, [][]byte{[]byte(times[0] + "."), body}, signatures)
}

// matchesUnderASecret reports whether one of the candidates is the lower-case
// hex HMAC-SHA256 of the signed parts, joined, under one of the secrets.
func matchesUnderASecret(secrets []string, signed [][]byte, candidates []string) bool {
	valid := false
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		mac := hmac.New(sha256.New, []byte(secret))
		for _, part := range signed {
			mac.Write(part)
		}
		expected := hex.EncodeToString(mac.Sum(nil))
		for _, candidate := range candidates {
			// hmac.Equal takes the same time whatever the two values share.
			if hmac.Equal([]byte(expected), []byte(candidate)) {
				valid = true
			}
		}
	}
	return valid
}
