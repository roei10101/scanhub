package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ErrEmailTaken is returned by CreateUser when the email is registered.
var ErrEmailTaken = errors.New("email already registered")

// ErrUserGone is returned when a scan is created for an account that was
// deleted. Access tokens are checked without a lookup, so one can
// outlive its account by a few minutes.
var ErrUserGone = errors.New("account no longer exists")

// User is a registered account.
type User struct {
	ID           uuid.UUID
	Email        string
	PasswordHash string
	CreatedAt    time.Time
}

const (
	uniqueViolation     = "23505"
	foreignKeyViolation = "23503"
)

func hasCode(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}

// CreateUser inserts a user. Emails are unique regardless of case.
func (s *Store) CreateUser(ctx context.Context, email, passwordHash string) (User, error) {
	var u User
	err := s.pool.QueryRow(ctx,
		`INSERT INTO users (email, password_hash) VALUES ($1, $2)
		 RETURNING id, email, password_hash, created_at`,
		email, passwordHash,
	).Scan(&u.ID, &u.Email, &u.PasswordHash, &u.CreatedAt)
	if hasCode(err, uniqueViolation) {
		return User{}, ErrEmailTaken
	}
	return u, err
}

// UserByEmail looks a user up case-insensitively.
func (s *Store) UserByEmail(ctx context.Context, email string) (User, error) {
	var u User
	err := s.pool.QueryRow(ctx,
		`SELECT id, email, password_hash, created_at FROM users WHERE lower(email) = lower($1)`,
		email,
	).Scan(&u.ID, &u.Email, &u.PasswordHash, &u.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return u, err
}

// UserByID looks a user up by primary key.
func (s *Store) UserByID(ctx context.Context, id uuid.UUID) (User, error) {
	var u User
	err := s.pool.QueryRow(ctx,
		`SELECT id, email, password_hash, created_at FROM users WHERE id = $1`,
		id,
	).Scan(&u.ID, &u.Email, &u.PasswordHash, &u.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return u, err
}

// ChangePassword replaces a user's password hash and revokes all of
// their refresh tokens in one transaction, so there is no moment where
// the new password is set but an old login can still be extended.
//
// oldHash is the hash the caller verified the current password against.
// If the stored one is different by now, another change won the race and
// ErrNotFound is returned without touching anything.
func (s *Store) ChangePassword(ctx context.Context, userID uuid.UUID, oldHash, newHash string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// FOR UPDATE, not the weaker lock a plain UPDATE takes: it conflicts
	// with the FOR KEY SHARE in RotateRefreshToken, so a refresh cannot
	// slip a new token in behind the revocation below.
	var id uuid.UUID
	err = tx.QueryRow(ctx,
		`SELECT id FROM users WHERE id = $1 AND password_hash = $2 FOR UPDATE`,
		userID, oldHash,
	).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1`, userID, newHash); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE refresh_tokens SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL`,
		userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// DeleteUser removes an account with its scans and refresh tokens. It
// returns the scans that were queued or running, so the caller can tell
// the workers to stop them.
//
// oldHash is the hash the caller verified the password against, as in
// ChangePassword; ErrNotFound means it is no longer the stored one.
func (s *Store) DeleteUser(ctx context.Context, userID uuid.UUID, oldHash string) ([]uuid.UUID, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Locking the user first keeps new scans out: their foreign key check
	// waits for this transaction and then fails, so none can be created
	// after the list below is read.
	var id uuid.UUID
	err = tx.QueryRow(ctx,
		`SELECT id FROM users WHERE id = $1 AND password_hash = $2 FOR UPDATE`,
		userID, oldHash,
	).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx,
		`SELECT id FROM scans WHERE user_id = $1 AND status IN ('queued', 'running')`, userID)
	if err != nil {
		return nil, err
	}
	active, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, err
	}
	// Scans and refresh tokens go with the user through ON DELETE CASCADE.
	if _, err := tx.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID); err != nil {
		return nil, err
	}
	return active, tx.Commit(ctx)
}
