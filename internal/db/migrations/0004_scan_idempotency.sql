-- POST /v1/scans accepts an Idempotency-Key header so a client can retry
-- after a timeout without starting the same scan twice. The key is scoped
-- to the user and lives as long as the scan row; request_hash lets a reuse
-- of the key with a different body be rejected instead of silently
-- returning the wrong scan.
ALTER TABLE scans
    ADD COLUMN idempotency_key text,
    ADD COLUMN request_hash    bytea;

CREATE UNIQUE INDEX scans_user_idempotency_idx
    ON scans (user_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;
