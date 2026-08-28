package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/persend/persend/internal/store"
)

// fakeIngestor lets handler tests control the service outcome and inspect
// what the handler passed down.
type fakeIngestor struct {
	msg     store.Message
	created bool
	err     error

	gotEventType string
	gotPayload   json.RawMessage
	gotIdemKey   *string
}

func (f *fakeIngestor) Ingest(_ context.Context, _ uuid.UUID, eventType string, payload json.RawMessage, idemKey *string) (store.Message, bool, error) {
	f.gotEventType = eventType
	f.gotPayload = payload
	f.gotIdemKey = idemKey
	return f.msg, f.created, f.err
}

func newTestServer(t *testing.T, ing Ingestor) *httptest.Server {
	t.Helper()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	srv := httptest.NewServer(NewRouter(logger, ing))
	t.Cleanup(srv.Close)
	return srv
}

func post(t *testing.T, srv *httptest.Server, appID, body string, headers map[string]string) (*http.Response, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost,
		srv.URL+"/v1/applications/"+appID+"/messages", strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	t.Cleanup(func() { resp.Body.Close() })

	var decoded map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return resp, decoded
}

func errorCode(t *testing.T, body map[string]any) string {
	t.Helper()
	e, ok := body["error"].(map[string]any)
	if !ok {
		t.Fatalf("no error object in response: %v", body)
	}
	code, _ := e["code"].(string)
	return code
}

func TestCreateMessageValidation(t *testing.T) {
	appID := uuid.NewString()

	cases := []struct {
		name       string
		appID      string
		body       string
		headers    map[string]string
		ingestErr  error
		wantStatus int
		wantCode   string
	}{
		{
			name: "invalid json body", appID: appID, body: `{not json`,
			wantStatus: http.StatusBadRequest, wantCode: CodeInvalidBody,
		},
		{
			name: "missing payload", appID: appID, body: `{"event_type":"order.created"}`,
			wantStatus: http.StatusBadRequest, wantCode: CodeInvalidBody,
		},
		{
			name: "null payload", appID: appID, body: `{"event_type":"order.created","payload":null}`,
			wantStatus: http.StatusBadRequest, wantCode: CodeInvalidBody,
		},
		{
			name: "empty event type", appID: appID, body: `{"event_type":"","payload":{}}`,
			wantStatus: http.StatusBadRequest, wantCode: CodeInvalidEventType,
		},
		{
			name: "uppercase event type", appID: appID, body: `{"event_type":"Order.Created","payload":{}}`,
			wantStatus: http.StatusBadRequest, wantCode: CodeInvalidEventType,
		},
		{
			name: "event type too long", appID: appID,
			body:       `{"event_type":"` + strings.Repeat("a", 65) + `","payload":{}}`,
			wantStatus: http.StatusBadRequest, wantCode: CodeInvalidEventType,
		},
		{
			name: "payload too large", appID: appID,
			body:       `{"event_type":"order.created","payload":{"x":"` + strings.Repeat("a", 300<<10) + `"}}`,
			wantStatus: http.StatusRequestEntityTooLarge, wantCode: CodePayloadTooLarge,
		},
		{
			name: "idempotency key too long", appID: appID,
			body:       `{"event_type":"order.created","payload":{}}`,
			headers:    map[string]string{"Idempotency-Key": strings.Repeat("k", 256)},
			wantStatus: http.StatusBadRequest, wantCode: CodeInvalidBody,
		},
		{
			name: "malformed app id", appID: "not-a-uuid", body: `{"event_type":"order.created","payload":{}}`,
			wantStatus: http.StatusNotFound, wantCode: CodeAppNotFound,
		},
		{
			name: "unknown app id", appID: appID, body: `{"event_type":"order.created","payload":{}}`,
			ingestErr:  ErrAppNotFound,
			wantStatus: http.StatusNotFound, wantCode: CodeAppNotFound,
		},
		{
			name: "internal error", appID: appID, body: `{"event_type":"order.created","payload":{}}`,
			ingestErr:  errors.New("db down"),
			wantStatus: http.StatusInternalServerError, wantCode: CodeInternal,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newTestServer(t, &fakeIngestor{err: tc.ingestErr})
			resp, body := post(t, srv, tc.appID, tc.body, tc.headers)
			if resp.StatusCode != tc.wantStatus {
				t.Errorf("status = %d, want %d", resp.StatusCode, tc.wantStatus)
			}
			if got := errorCode(t, body); got != tc.wantCode {
				t.Errorf("error code = %q, want %q", got, tc.wantCode)
			}
		})
	}
}

func TestCreateMessageAccepted(t *testing.T) {
	msgID := uuid.New()
	ing := &fakeIngestor{msg: store.Message{ID: msgID}, created: true}
	srv := newTestServer(t, ing)

	resp, body := post(t, srv, uuid.NewString(),
		`{"event_type":"order.created","payload":{"order_id":42}}`,
		map[string]string{"Idempotency-Key": "key-1"})

	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", resp.StatusCode)
	}
	if body["id"] != msgID.String() {
		t.Errorf("id = %v, want %s", body["id"], msgID)
	}
	if body["created"] != true {
		t.Errorf("created = %v, want true", body["created"])
	}
	if ing.gotEventType != "order.created" {
		t.Errorf("service got event_type %q", ing.gotEventType)
	}
	if string(ing.gotPayload) != `{"order_id":42}` {
		t.Errorf("service got payload %s", ing.gotPayload)
	}
	if ing.gotIdemKey == nil || *ing.gotIdemKey != "key-1" {
		t.Errorf("service got idempotency key %v", ing.gotIdemKey)
	}
}

func TestCreateMessageReplay(t *testing.T) {
	msgID := uuid.New()
	srv := newTestServer(t, &fakeIngestor{msg: store.Message{ID: msgID}, created: false})

	resp, body := post(t, srv, uuid.NewString(),
		`{"event_type":"order.created","payload":{}}`,
		map[string]string{"Idempotency-Key": "key-1"})

	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", resp.StatusCode)
	}
	if body["created"] != false {
		t.Errorf("created = %v, want false (idempotent replay)", body["created"])
	}
}
