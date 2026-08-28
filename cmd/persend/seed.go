package main

import (
	"fmt"
	"log/slog"
	"os"

	"github.com/persend/persend/internal/store"
)

// devWebhookSecret is the fixed local-dev signing secret
// (whsec_ + base64 of 24 bytes). The test receiver defaults to the same value
// so `make seed` + `make receiver` verify out of the box.
const devWebhookSecret = "whsec_cGVyc2VuZC1kZXYtc2VjcmV0LTI0Ynl0"

// runSeed creates the dev tenant, application, and endpoint. Idempotent —
// rerunning prints the same ids instead of duplicating rows.
func runSeed(logger *slog.Logger) error {
	ctx := rootContext()

	st, err := store.New(ctx, databaseURL())
	if err != nil {
		return err
	}
	defer st.Close()

	endpointURL := os.Getenv("SEED_ENDPOINT_URL")
	if endpointURL == "" {
		endpointURL = "http://localhost:9090/webhook"
	}

	res, err := st.EnsureSeed(ctx, endpointURL, devWebhookSecret)
	if err != nil {
		return err
	}

	fmt.Printf(`seeded dev data (idempotent):
  tenant_id       %s
  application_id  %s
  endpoint_id     %s
  endpoint_url    %s
  webhook_secret  %s

try it:
  curl -i -X POST localhost:8080/v1/applications/%s/messages \
    -H 'Content-Type: application/json' \
    -H 'Idempotency-Key: demo-1' \
    -d '{"event_type":"order.created","payload":{"order_id":42}}'
`, res.TenantID, res.ApplicationID, res.EndpointID, endpointURL, res.Secret, res.ApplicationID)
	return nil
}
