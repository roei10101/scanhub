-- Changing a password revokes every refresh token of one user. Postgres
-- does not index the referencing side of a foreign key by itself, so
-- without this that update, and any user delete, scans the whole table.
CREATE INDEX refresh_tokens_user_idx ON refresh_tokens (user_id);
