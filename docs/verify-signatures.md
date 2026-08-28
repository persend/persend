# Verifying webhook signatures

Persend signs every delivery per the [Standard Webhooks](https://www.standardwebhooks.com/)
spec. Each request carries:

| Header | Meaning |
|---|---|
| `webhook-id` | Message id — **stable across retries**; dedupe on this |
| `webhook-timestamp` | Unix seconds when this attempt was signed |
| `webhook-signature` | `v1,<base64 signature>` (space-separated list if multiple) |

The signature is `base64(HMAC-SHA256(secret, signed_content))` where

```
signed_content = "<webhook-id>.<webhook-timestamp>.<raw request body>"
```

and `secret` is the raw bytes behind your `whsec_...` secret (strip the
prefix, base64-decode the rest).

Two rules that are easy to get wrong:

1. **Verify over the raw body bytes** — before any JSON parsing or
   re-serialization. Re-encoded JSON may not match byte-for-byte.
2. **Compare in constant time** (`hmac.Equal`, `crypto.timingSafeEqual`).
   A plain `==` leaks how many leading bytes matched through response timing,
   which lets an attacker forge a signature byte by byte.

Reject timestamps outside a ±5 minute window — that is the replay protection.

## Go

```go
import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"
)

func Verify(secret, msgID, tsHeader, sigHeader string, body []byte) error {
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	if err != nil {
		return fmt.Errorf("bad secret: %w", err)
	}

	ts, err := strconv.ParseInt(tsHeader, 10, 64)
	if err != nil {
		return fmt.Errorf("bad timestamp: %w", err)
	}
	if d := time.Since(time.Unix(ts, 0)); d > 5*time.Minute || d < -5*time.Minute {
		return fmt.Errorf("timestamp outside tolerance (replay?)")
	}

	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "%s.%d.", msgID, ts)
	mac.Write(body)
	expected := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	for _, part := range strings.Fields(sigHeader) {
		if sig, ok := strings.CutPrefix(part, "v1,"); ok &&
			hmac.Equal([]byte(sig), []byte(expected)) {
			return nil
		}
	}
	return fmt.Errorf("signature mismatch")
}
```

## Node.js

```js
const crypto = require("node:crypto");

function verify(secret, msgId, tsHeader, sigHeader, rawBody) {
  const key = Buffer.from(secret.replace("whsec_", ""), "base64");

  const ts = parseInt(tsHeader, 10);
  if (!Number.isFinite(ts)) throw new Error("bad timestamp");
  const skew = Math.abs(Date.now() / 1000 - ts);
  if (skew > 300) throw new Error("timestamp outside tolerance (replay?)");

  const expected = crypto
    .createHmac("sha256", key)
    .update(`${msgId}.${ts}.`)
    .update(rawBody) // Buffer of the RAW request body
    .digest();

  for (const part of sigHeader.split(" ")) {
    if (!part.startsWith("v1,")) continue;
    const got = Buffer.from(part.slice(3), "base64");
    if (got.length === expected.length && crypto.timingSafeEqual(got, expected)) {
      return true;
    }
  }
  throw new Error("signature mismatch");
}
```

> Express note: use `express.raw({ type: "application/json" })` on the webhook
> route so you get the raw body — `express.json()` re-parses it and the bytes
> you verify must be the bytes on the wire.

## Handling duplicates

Persend is at-least-once (ADR-0002): the same `webhook-id` may arrive more
than once (we observed this happen in chaos testing — see
`docs/failure-modes.md`). Keep a short-lived record of processed ids and make
your handler idempotent.
