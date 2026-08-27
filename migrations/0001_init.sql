-- +goose Up
CREATE TABLE tenants (
  id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  name       TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE applications (
  id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id  UUID NOT NULL REFERENCES tenants(id),
  name       TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_applications_tenant ON applications (tenant_id);

CREATE TABLE endpoints (
  id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  application_id UUID NOT NULL REFERENCES applications(id),
  url            TEXT NOT NULL,
  secret         TEXT NOT NULL,                -- whsec_... (v1: plaintext; encrypt-at-rest = v2 ADR)
  event_types    TEXT[] NOT NULL DEFAULT '{}', -- empty = subscribe all
  disabled       BOOLEAN NOT NULL DEFAULT false,
  cb_state       TEXT NOT NULL DEFAULT 'closed',  -- closed|open|half_open (Week 4)
  cb_opened_at   TIMESTAMPTZ,
  consecutive_fails INT NOT NULL DEFAULT 0,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_endpoints_app ON endpoints (application_id);

CREATE TABLE messages (
  id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  application_id  UUID NOT NULL REFERENCES applications(id),
  event_type      TEXT NOT NULL,
  payload         JSONB NOT NULL,
  idempotency_key TEXT,
  created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX ux_messages_idem
  ON messages (application_id, idempotency_key)
  WHERE idempotency_key IS NOT NULL;
CREATE INDEX idx_messages_app_created ON messages (application_id, created_at DESC);

CREATE TABLE delivery_attempts (
  id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  message_id   UUID NOT NULL REFERENCES messages(id),
  endpoint_id  UUID NOT NULL REFERENCES endpoints(id),
  attempt_no   INT NOT NULL,
  status       TEXT NOT NULL,        -- success | failed | exhausted
  http_status  INT,
  response_ms  INT,
  error        TEXT,
  attempted_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_attempts_msg_ep ON delivery_attempts (message_id, endpoint_id);
CREATE INDEX idx_attempts_ep_time ON delivery_attempts (endpoint_id, attempted_at DESC);

-- +goose Down
DROP TABLE delivery_attempts; DROP TABLE messages; DROP TABLE endpoints;
DROP TABLE applications; DROP TABLE tenants;
