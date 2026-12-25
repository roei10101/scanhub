package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// MaxAPIKeys is how many API keys one account can have, expired ones
// included.
const MaxAPIKeys = 20

// ErrTooManyAPIKeys is returned by CreateAPIKey at MaxAPIKeys.
var ErrTooManyAPIKeys = errors.New("too many API keys")

// APIKey describes a stored API key. The key itself is not recoverable.
type APIKey struct {
	ID        uuid.UUID
	Name      string
	Hint      string
	CreatedAt time.Time
	// ExpiresAt is nil for a key that does not expire.
	ExpiresAt *time.Time
	// LastUsedAt is nil until the key is used, and up to a minute behind
	// after that; see UseAPIKey.
	LastUsedAt *time.Time
}

// NewAPIKey is what CreateAPIKey stores.
type NewAPIKey struct {
	Name      string
	Hint      string
	Hash      []byte
	ExpiresAt *time.Time
}

const keyColumns = `id, name, hint, created_at, expires_at, last_used_at`

func scanAPIKey(row pgx.CollectableRow) (APIKey, error) {
	var k APIKey
	err := row.Scan(&k.ID, &k.Name, &k.Hint, &k.CreatedAt, &k.ExpiresAt, &k.LastUsedAt)
	return k, err
}

// CreateAPIKey stores a key for a user.
//
// passwordHash is the hash the caller verified the password against, as
// in ChangePassword; ErrNotFound means it is no longer the stored one.
func (s *Store) CreateAPIKey(ctx context.Context, userID uuid.UUID, passwordHash string, key NewAPIKey) (APIKey, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return APIKey{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// The lock makes concurrent calls count one after the other, so they
	// cannot get past the limit together.
	var id uuid.UUID
	err = tx.QueryRow(ctx,
		`SELECT id FROM users WHERE id = $1 AND password_hash = $2 FOR UPDATE`,
		userID, passwordHash,
	).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return APIKey{}, ErrNotFound
	}
	if err != nil {
		return APIKey{}, err
	}
	var n int
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM api_keys WHERE user_id = $1`, userID).Scan(&n); err != nil {
		return APIKey{}, err
	}
	if n >= MaxAPIKeys {
		return APIKey{}, ErrTooManyAPIKeys
	}
	rows, err := tx.Query(ctx,
		`INSERT INTO api_keys (user_id, name, hint, key_hash, expires_at)
		 VALUES ($1, $2, $3, $4, $5)
		 RETURNING `+keyColumns,
		userID, key.Name, key.Hint, key.Hash, key.ExpiresAt)
	if err != nil {
		return APIKey{}, err
	}
	created, err := pgx.CollectExactlyOneRow(rows, scanAPIKey)
	if err != nil {
		return APIKey{}, err
	}
	return created, tx.Commit(ctx)
}

// ListAPIKeys returns a user's keys, newest first.
func (s *Store) ListAPIKeys(ctx context.Context, userID uuid.UUID) ([]APIKey, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+keyColumns+` FROM api_keys
		 WHERE user_id = $1 ORDER BY created_at DESC, id DESC`,
		userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanAPIKey)
}

// DeleteAPIKey removes one of a user's keys. It stops working at once.
func (s *Store) DeleteAPIKey(ctx context.Context, userID, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM api_keys WHERE id = $1 AND user_id = $2`, id, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// UseAPIKey returns the owner of the key with hash and records that it
// was used. An unknown or expired key gives ErrNotFound.
//
// The use is written at most once a minute per key, so a client that
// polls does not turn every read into a write.
func (s *Store) UseAPIKey(ctx context.Context, hash []byte) (uuid.UUID, error) {
	var (
		userID uuid.UUID
		stale  bool
	)
	err := s.pool.QueryRow(ctx,
		`SELECT user_id, last_used_at IS NULL OR last_used_at < now() - interval '1 minute'
		 FROM api_keys
		 WHERE key_hash = $1 AND (expires_at IS NULL OR expires_at > now())`,
		hash,
	).Scan(&userID, &stale)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrNotFound
	}
	if err != nil {
		return uuid.Nil, err
	}
	if stale {
		if _, err := s.pool.Exec(ctx, `UPDATE api_keys SET last_used_at = now() WHERE key_hash = $1`, hash); err != nil {
			return uuid.Nil, err
		}
	}
	return userID, nil
}
