package lakeview

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
)

// SignatureHeader is the header that carries a webhook delivery's signature.
const SignatureHeader = "Signature"

// maxWebhookBody is the largest delivery [WebhookHandler] reads. Lakeview's
// deliveries are far smaller; the limit keeps a stranger from filling memory.
const maxWebhookBody = 1 << 20

// VerifyWebhookSignature reports whether signature is the lower-case hex
// HMAC-SHA256 of body under any one of the secrets. Pass the raw body, exactly
// as received. Give two secrets while rotating one, so deliveries signed with
// the old secret still pass. An empty secret never matches.
//
// The signature covers only the body, so a delivery sent twice passes both
// times: make your handler ignore an event it has already handled.
func VerifyWebhookSignature(secrets []string, body []byte, signature string) bool {
	valid := false
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		expected := hex.EncodeToString(mac.Sum(nil))
		// hmac.Equal takes the same time whatever the two values share.
		if hmac.Equal([]byte(expected), []byte(signature)) {
			valid = true
		}
	}
	return valid
}

// WebhookHandler wraps next so that it only sees deliveries Lakeview signed
// with one of the secrets. Anything else is answered 403. next can read the
// body as usual.
func WebhookHandler(secrets []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
		if err != nil || !VerifyWebhookSignature(secrets, body, r.Header.Get(SignatureHeader)) {
			http.Error(w, "invalid webhook signature", http.StatusForbidden)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		next.ServeHTTP(w, r)
	})
}

// The events a webhook endpoint can subscribe to.
const (
	EventVideoCreated                    = "video.created"
	EventVideoUpdated                    = "video.updated"
	EventVideoDeleted                    = "video.deleted"
	EventVideoArchived                   = "video.archived"
	EventVideoSourceReplaced             = "video.source.replaced"
	EventUploadCompleted                 = "upload.completed"
	EventUploadFailed                    = "upload.failed"
	EventProcessingCompleted             = "processing.completed"
	EventProcessingPartial               = "processing.partial"
	EventProcessingFailed                = "processing.failed"
	EventProcessingStageCompleted        = "processing.stage.completed"
	EventProcessingStageFailed           = "processing.stage.failed"
	EventLivestreamCreated               = "livestream.created"
	EventLivestreamFeedConnected         = "livestream.feed_connected"
	EventLivestreamWentLive              = "livestream.went_live"
	EventLivestreamFeedDisconnected      = "livestream.feed_disconnected"
	EventLivestreamFeedReconnected       = "livestream.feed_reconnected"
	EventLivestreamEnded                 = "livestream.ended"
	EventLivestreamCancelled             = "livestream.cancelled"
	EventLivestreamArchived              = "livestream.archived"
	EventLivestreamArchiveFailed         = "livestream.archive_failed"
	EventLivestreamBridgeInCall          = "livestream.bridge.in_call"
	EventLivestreamBridgeAdmissionDenied = "livestream.bridge.admission_denied"
	EventLivestreamBridgeRemovedFromCall = "livestream.bridge.removed_from_call"
	EventLivestreamBridgeNoMedia         = "livestream.bridge.no_media"
	EventLivestreamSchedulingFailed      = "livestream.scheduling_failed"
	EventLivestreamRestreamFailed        = "livestream.restream_failed"
	EventLivestreamRestreamRecovered     = "livestream.restream_recovered"
	EventScreeningStarted                = "screening.started"
	EventScreeningEnded                  = "screening.ended"
	EventLiveEventScheduled              = "live_event.scheduled"
	EventLiveEventStarted                = "live_event.started"
	EventLiveEventEnded                  = "live_event.ended"
	EventLiveEventCancelled              = "live_event.cancelled"
	EventLiveEventReplayReady            = "live_event.replay_ready"
	EventRegistrationCreated             = "registration.created"
	EventOperationSucceeded              = "operation.succeeded"
	EventOperationFailed                 = "operation.failed"
)

// WebhookEvents lists every event above, for a test or a subscribe-to-all.
var WebhookEvents = []string{
	EventVideoCreated, EventVideoUpdated, EventVideoDeleted, EventVideoArchived, EventVideoSourceReplaced,
	EventUploadCompleted, EventUploadFailed,
	EventProcessingCompleted, EventProcessingPartial, EventProcessingFailed, EventProcessingStageCompleted, EventProcessingStageFailed,
	EventLivestreamCreated, EventLivestreamFeedConnected, EventLivestreamWentLive, EventLivestreamFeedDisconnected,
	EventLivestreamFeedReconnected, EventLivestreamEnded, EventLivestreamCancelled, EventLivestreamArchived,
	EventLivestreamArchiveFailed, EventLivestreamBridgeInCall, EventLivestreamBridgeAdmissionDenied,
	EventLivestreamBridgeRemovedFromCall, EventLivestreamBridgeNoMedia, EventLivestreamSchedulingFailed,
	EventLivestreamRestreamFailed, EventLivestreamRestreamRecovered,
	EventScreeningStarted, EventScreeningEnded,
	EventLiveEventScheduled, EventLiveEventStarted, EventLiveEventEnded, EventLiveEventCancelled,
	EventLiveEventReplayReady, EventRegistrationCreated,
	EventOperationSucceeded, EventOperationFailed,
}
