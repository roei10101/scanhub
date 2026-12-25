-- API keys let scripts and CI jobs submit scans without the account's
-- password. As with refresh tokens, only the SHA-256 of a key is stored.
-- hint is the start of the key, so its owner can tell which one a row is.
CREATE TABLE api_keys (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id       uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name          text NOT NULL,
    hint          text NOT NULL,
    key_hash      bytea NOT NULL UNIQUE,
    created_at    timestamptz NOT NULL DEFAULT now(),
    expires_at    timestamptz,
    last_used_at  timestamptz
);

CREATE INDEX api_keys_user_idx ON api_keys (user_id);
