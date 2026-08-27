package sign

import (
	"strings"
	"testing"
	"time"
)

// Fixed vector, independently computed with Python's hmac/hashlib:
// key = "0123456789abcdef01234567" (24 bytes), msg id msg_2f9a1c8e,
// timestamp 1735689600 (2025-01-01T00:00:00Z), body {"order_id":42}.
const (
	vecSecret = "whsec_MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3"
	vecMsgID  = "msg_2f9a1c8e"
	vecSig    = "koMnUzn+mK9JeRKKGqTRvy/9TOECPdEVFvOWB1NEUHI="
)

var (
	vecTime = time.Unix(1735689600, 0)
	vecBody = []byte(`{"order_id":42}`)
)

func TestSignFixedVector(t *testing.T) {
	got, err := Sign(vecSecret, vecMsgID, vecTime, vecBody)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if got != vecSig {
		t.Errorf("Sign = %q, want %q", got, vecSig)
	}

	header, err := SignatureHeader(vecSecret, vecMsgID, vecTime, vecBody)
	if err != nil {
		t.Fatalf("SignatureHeader: %v", err)
	}
	if header != "v1,"+vecSig {
		t.Errorf("SignatureHeader = %q, want %q", header, "v1,"+vecSig)
	}
}

func TestVerify(t *testing.T) {
	now := vecTime.Add(time.Minute) // within ±5m tolerance

	cases := []struct {
		name      string
		secret    string
		tsHeader  string
		sigHeader string
		now       time.Time
		wantErr   error
	}{
		{"valid", vecSecret, "1735689600", "v1," + vecSig, now, nil},
		{"valid among multiple sigs", vecSecret, "1735689600", "v1,bm90aGluZw== v1," + vecSig, now, nil},
		{"wrong secret", "whsec_d3JvbmdzZWNyZXR3cm9uZ3NlY3JldDEy", "1735689600", "v1," + vecSig, now, ErrMismatch},
		{"old timestamp", vecSecret, "1735689600", "v1," + vecSig, vecTime.Add(6 * time.Minute), ErrExpired},
		{"future timestamp", vecSecret, "1735689600", "v1," + vecSig, vecTime.Add(-6 * time.Minute), ErrExpired},
		{"garbage timestamp", vecSecret, "not-a-number", "v1," + vecSig, now, ErrBadTimestamp},
		{"no v1 entry", vecSecret, "1735689600", "v2,abc", now, ErrNoSignature},
		{"bad secret format", "nope", "1735689600", "v1," + vecSig, now, ErrBadSecret},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := Verify(tc.secret, vecMsgID, tc.tsHeader, vecBody, tc.sigHeader, DefaultTolerance, tc.now)
			if tc.wantErr == nil && err != nil {
				t.Fatalf("Verify: unexpected error %v", err)
			}
			if tc.wantErr != nil && err != tc.wantErr {
				t.Fatalf("Verify error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestGenerateSecret(t *testing.T) {
	s1, err := GenerateSecret()
	if err != nil {
		t.Fatalf("GenerateSecret: %v", err)
	}
	if !strings.HasPrefix(s1, SecretPrefix) {
		t.Errorf("secret %q missing %q prefix", s1, SecretPrefix)
	}
	s2, _ := GenerateSecret()
	if s1 == s2 {
		t.Error("two generated secrets are identical")
	}
	// A generated secret must round-trip through Sign.
	if _, err := Sign(s1, "id", time.Unix(0, 0), []byte("x")); err != nil {
		t.Errorf("Sign with generated secret: %v", err)
	}
}
