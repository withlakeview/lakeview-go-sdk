package lakeview

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// The conformance cases always set the clock. This covers the zero-value
// check, which reads the system clock and the default tolerance.
func TestVerifyWebhookReadsTheSystemClockByDefault(t *testing.T) {
	body := []byte(`{"event":"video.created"}`)
	header := func(sent time.Time) http.Header {
		mac := hmac.New(sha256.New, []byte("s3cret"))
		fmt.Fprintf(mac, "%d.%s", sent.Unix(), body)
		header := http.Header{}
		header.Set(TimestampedSignatureHeader, fmt.Sprintf("t=%d,v1=%s", sent.Unix(), hex.EncodeToString(mac.Sum(nil))))
		return header
	}

	if !VerifyWebhook([]string{"s3cret"}, body, header(time.Now()), WebhookCheck{}) {
		t.Error("a delivery signed now was refused")
	}
	if VerifyWebhook([]string{"s3cret"}, body, header(time.Now().Add(-6*time.Minute)), WebhookCheck{}) {
		t.Error("a delivery signed six minutes ago passed")
	}
}
