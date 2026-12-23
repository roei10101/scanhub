package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ErrRefreshReused is returned by RotateRefreshToken when the presented
// token was already rotated or revoked. Its whole family has been
// revoked by the time the error is returned.
var ErrRefreshReused = errors.New("refresh token reused")

// CreateRefreshToken stores the hash of a new refresh token that starts
// family familyID.
func (s *Store) CreateRefreshToken(ctx context.Context, userID, familyID uuid.UUID, hash []byte, expiresAt time.Time) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO refresh_tokens (user_id, family_id, token_hash, expires_at)
		 VALUES ($1, $2, $3, $4)`,
		userID, familyID, hash, expiresAt)
	return err
}

// RotateRefreshToken revokes the token with oldHash and stores newHash as
// its successor in the same family, returning the user it belongs to.
//
// An unknown or expired token gives ErrNotFound. A token that was already
// revoked gives ErrRefreshReused and revokes every token in its family:
// either the client or an attacker holds a stale copy, and the server
// cannot tell which, so both have to log in again.
func (s *Store) RotateRefreshToken(ctx context.Context, oldHash, newHash []byte, newExpiresAt time.Time) (uuid.UUID, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock the user before the token, the same order as ChangePassword.
	// The insert below would take this lock anyway for its foreign key,
	// but only after the token's, and the two could then deadlock.
	if _, err = tx.Exec(ctx,
		`SELECT 1 FROM users
		 WHERE id = (SELECT user_id FROM refresh_tokens WHERE token_hash = $1)
		 FOR KEY SHARE`,
		oldHash); err != nil {
		return uuid.Nil, err
	}

	var (
		id, userID, familyID uuid.UUID
		expired, revoked     bool
	)
	err = tx.QueryRow(ctx,
		`SELECT id, user_id, family_id, expires_at <= now(), revoked_at IS NOT NULL
		 FROM refresh_tokens WHERE token_hash = $1 FOR UPDATE`,
		oldHash,
	).Scan(&id, &userID, &familyID, &expired, &revoked)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrNotFound
	}
	if err != nil {
		return uuid.Nil, err
	}

	switch {
	case revoked:
		if err := revokeFamily(ctx, tx, familyID); err != nil {
			return uuid.Nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return uuid.Nil, err
		}
		return uuid.Nil, ErrRefreshReused
	case expired:
		return uuid.Nil, ErrNotFound
	}

	if _, err := tx.Exec(ctx, `UPDATE refresh_tokens SET revoked_at = now() WHERE id = $1`, id); err != nil {
		return uuid.Nil, err
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO refresh_tokens (user_id, family_id, token_hash, expires_at)
		 VALUES ($1, $2, $3, $4)`,
		userID, familyID, newHash, newExpiresAt); err != nil {
		return uuid.Nil, err
	}
	return userID, tx.Commit(ctx)
}

// RevokeRefreshFamily revokes the token with hash and every other token
// in its family. An unknown hash is not an error, so logging out twice
// succeeds.
func (s *Store) RevokeRefreshFamily(ctx context.Context, hash []byte) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE refresh_tokens SET revoked_at = now()
		 WHERE revoked_at IS NULL
		   AND family_id = (SELECT family_id FROM refresh_tokens WHERE token_hash = $1)`,
		hash)
	return err
}

// DeleteExpiredRefreshTokens removes tokens that expired before cutoff
// and reports how many were deleted.
func (s *Store) DeleteExpiredRefreshTokens(ctx context.Context, cutoff time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM refresh_tokens WHERE expires_at < $1`, cutoff)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func revokeFamily(ctx context.Context, tx pgx.Tx, familyID uuid.UUID) error {
	_, err := tx.Exec(ctx,
		`UPDATE refresh_tokens SET revoked_at = now() WHERE family_id = $1 AND revoked_at IS NULL`,
		familyID)
	if err != nil {
		return fmt.Errorf("revoke family: %w", err)
	}
	return nil
}
