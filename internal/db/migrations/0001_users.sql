CREATE TABLE users (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    email         text NOT NULL,
    password_hash text NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now()
);

-- Emails are compared case-insensitively; store them as typed but keep
-- the uniqueness check on the lowercased form.
CREATE UNIQUE INDEX users_email_lower_idx ON users (lower(email));
