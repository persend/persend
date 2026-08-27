-- +goose Up
-- Latest attempt per (message, endpoint). Terminal states: success | exhausted.
-- A 'failed' row is terminal only when it was non-retryable (no retry scheduled);
-- DLQ queries key off 'exhausted'.
CREATE VIEW v_delivery_status AS
SELECT DISTINCT ON (message_id, endpoint_id)
  message_id,
  endpoint_id,
  attempt_no,
  status,
  http_status,
  response_ms,
  error,
  attempted_at
FROM delivery_attempts
ORDER BY message_id, endpoint_id, attempted_at DESC, id DESC;

-- +goose Down
DROP VIEW v_delivery_status;
