// Package sign implements webhook payload signing and verification per the
// Standard Webhooks spec (https://www.standardwebhooks.com/):
//
//	signed content = "<msg_id>.<unix_timestamp>.<raw_body>"
//	signature      = base64(HMAC-SHA256(secret_bytes, signed_content))
//	headers        = webhook-id, webhook-timestamp, webhook-signature: v1,<sig>
package sign

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// SecretPrefix marks a Standard Webhooks signing secret.
const SecretPrefix = "whsec_"

// DefaultTolerance is the allowed clock skew when verifying webhook-timestamp
// (replay protection).
const DefaultTolerance = 5 * time.Minute

// Verification errors.
var (
	ErrBadSecret    = errors.New("secret must start with whsec_ and be valid base64")
	ErrBadTimestamp = errors.New("webhook-timestamp is not a unix-seconds integer")
	ErrExpired      = errors.New("webhook-timestamp outside tolerance window")
	ErrNoSignature  = errors.New("no v1 signature in webhook-signature header")
	ErrMismatch     = errors.New("signature mismatch")
)

// GenerateSecret returns a new signing secret: whsec_<base64(24 random bytes)>.
func GenerateSecret() (string, error) {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate secret: %w", err)
	}
	return SecretPrefix + base64.StdEncoding.EncodeToString(raw), nil
}

func secretBytes(secret string) ([]byte, error) {
	encoded, ok := strings.CutPrefix(secret, SecretPrefix)
	if !ok {
		return nil, ErrBadSecret
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, ErrBadSecret
	}
	return raw, nil
}

// Sign computes the v1 signature (base64, without the "v1," prefix) for a
// message id, timestamp, and raw body.
func Sign(secret, msgID string, ts time.Time, body []byte) (string, error) {
	key, err := secretBytes(secret)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "%s.%d.", msgID, ts.Unix())
	mac.Write(body)
	return base64.StdEncoding.EncodeToString(mac.Sum(nil)), nil
}

// SignatureHeader returns the full webhook-signature header value: "v1,<sig>".
func SignatureHeader(secret, msgID string, ts time.Time, body []byte) (string, error) {
	sig, err := Sign(secret, msgID, ts, body)
	if err != nil {
		return "", err
	}
	return "v1," + sig, nil
}

// Verify checks a received webhook against the shared secret. tsHeader is the
// raw webhook-timestamp header, sigHeader the raw webhook-signature header
// (space-separated list of "v1,<sig>" entries per the spec). now allows tests
// to pin the clock; pass time.Now() in production.
//
// The comparison uses hmac.Equal (constant-time): a plain string == would leak
// how many leading bytes matched through response timing, letting an attacker
// forge a signature byte by byte.
func Verify(secret, msgID, tsHeader string, body []byte, sigHeader string, tolerance time.Duration, now time.Time) error {
	tsSec, err := strconv.ParseInt(tsHeader, 10, 64)
	if err != nil {
		return ErrBadTimestamp
	}
	ts := time.Unix(tsSec, 0)
	if d := now.Sub(ts); d > tolerance || d < -tolerance {
		return ErrExpired
	}

	expected, err := Sign(secret, msgID, ts, body)
	if err != nil {
		return err
	}

	found := false
	for _, part := range strings.Fields(sigHeader) {
		got, ok := strings.CutPrefix(part, "v1,")
		if !ok {
			continue
		}
		found = true
		if hmac.Equal([]byte(got), []byte(expected)) {
			return nil
		}
	}
	if !found {
		return ErrNoSignature
	}
	return ErrMismatch
}
