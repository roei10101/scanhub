package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/roei10101/scanhub/internal/auth"
	"github.com/roei10101/scanhub/internal/config"
	"github.com/roei10101/scanhub/internal/store"
)

func resetPassword(ctx context.Context, cfg config.Config, email string, stdout io.Writer) error {
	pool, err := openPostgres(ctx, cfg)
	if err != nil {
		return err
	}
	defer pool.Close()
	return setTemporaryPassword(ctx, store.New(pool), email, stdout)
}

// setTemporaryPassword gives an account a random password, ends all of its
// logins and prints the password to stdout, never to the log.
//
// The operator does not choose the password: one typed as an argument would
// end up in the shell history and the process list.
func setTemporaryPassword(ctx context.Context, st *store.Store, email string, stdout io.Writer) error {
	u, err := st.UserByEmail(ctx, email)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("no account with the email %q", email)
	}
	if err != nil {
		return err
	}
	password := auth.NewTemporaryPassword()
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	err = st.ChangePassword(ctx, u.ID, u.PasswordHash, hash)
	if errors.Is(err, store.ErrNotFound) {
		return errors.New("the account changed during the reset; nothing was reset, try again")
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, password)
	return err
}
