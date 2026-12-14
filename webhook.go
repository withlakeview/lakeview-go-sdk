package lakeview

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
)

// SignatureHeader is the header that carries a webhook delivery's signature.
const SignatureHeader = "Signature"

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
