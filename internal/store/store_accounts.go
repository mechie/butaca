package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/mechie/butaca/internal/db"
)

// StoreAccount is a user's account at a store other than Steam, or the
// store's games they brought in a file (Connected is then false).
type StoreAccount struct {
	Service   string
	Name      string    // the account's, "" if not known
	Connected bool      // its games are read again by the sync
	SignedOut bool      // connected, but the store no longer takes the credentials
	Synced    time.Time // when its list was last read whole, or a file brought; zero: never
	Wishlist  bool      // the user wants its wishlist read too
	Unwished  bool      // that wasn't read when the list last was
}

const storeAccountCols = `service, name, connected, connected AND signed_out_at IS NOT NULL, coalesce(synced_at, ''), wishlist IS NOT NULL, wishlist IS NOT NULL AND synced_at IS NOT NULL AND coalesce(wishlist_at, '') < synced_at`

func scanStoreAccount(r scanner) (StoreAccount, error) {
	var a StoreAccount
	var synced string
	err := r.Scan(&a.Service, &a.Name, &a.Connected, &a.SignedOut, &synced, &a.Wishlist, &a.Unwished)
	a.Synced = parseTS(synced)
	return a, err
}

// StoreAccounts are the user's accounts, in the order of Services.
func (s *Store) StoreAccounts(ctx context.Context, userID int64) ([]StoreAccount, error) {
	list, err := queryList(ctx, s.q(ctx), scanStoreAccount, `SELECT `+storeAccountCols+` FROM store_accounts WHERE user_id = ? ORDER BY service`, userID)
	slices.SortStableFunc(list, func(a, b StoreAccount) int {
		return slices.Index(Services, a.Service) - slices.Index(Services, b.Service)
	})
	return list, err
}

// StoreAccount is the user's account at a store. ErrNotFound: they have
// connected none, nor brought a file.
func (s *Store) StoreAccount(ctx context.Context, userID int64, service string) (StoreAccount, error) {
	a, err := scanStoreAccount(s.q(ctx).QueryRowContext(ctx, `SELECT `+storeAccountCols+` FROM store_accounts WHERE user_id = ? AND service = ?`, userID, service))
	return a, notFound(err)
}

// StoreSecret is what a connected account signs in with, for the sync
// alone. ErrNotFound: none is connected, or a restored backup left it out.
func (s *Store) StoreSecret(ctx context.Context, userID int64, service string) (string, error) {
	var secret string
	err := s.q(ctx).QueryRowContext(ctx, `SELECT secret FROM store_accounts WHERE user_id = ? AND service = ? AND connected AND secret <> ?`,
		userID, service, db.NoSignIn).Scan(&secret)
	return secret, notFound(err)
}

// ConnectStore saves the user's account at a store, in place of any there.
// One with another name is another account: the games listed until now
// were the other's, so they go until its own are read.
func (s *Store) ConnectStore(ctx context.Context, userID int64, service, name, secret string) error {
	if !slices.Contains(Services, service) || service == ServiceSteam || secret == "" {
		return invalid("store", "error.service")
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		var another bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM store_accounts WHERE user_id = ? AND service = ? AND name <> '' AND name <> ?)`,
			userID, service, name).Scan(&another); err != nil {
			return err
		}
		if another {
			if err := forgetStoreGames(ctx, tx, userID, service); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO store_accounts (user_id, service, name, secret) VALUES (?, ?, ?, ?)
			ON CONFLICT (user_id, service) DO UPDATE SET name = excluded.name, secret = excluded.secret, signed_out_at = NULL`, userID, service, name, secret)
		return err
	})
}

// DisconnectStore forgets the user's account at a store and how to sign
// in to it, or that they brought its games: they stop counting as owned
// there. Which were ignored is remembered, for when they're listed again.
// It returns the secret, which may still work at the store: db.NoSignIn if
// a restored backup left it out, "" if there was none.
func (s *Store) DisconnectStore(ctx context.Context, userID int64, service string) (secret string, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if err := forgetStoreGames(ctx, tx, userID, service); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx, `DELETE FROM store_accounts WHERE user_id = ? AND service = ? RETURNING coalesce(secret, '')`,
			userID, service).Scan(&secret)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
	return secret, err
}

// forgetStoreGames takes away what a store listed, play and wishlist
// included.
func forgetStoreGames(ctx context.Context, tx *sql.Tx, userID int64, service string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE store_games SET gone_at = coalesce(gone_at, `+nowSQL+`), minutes = 0, last_played = NULL
		WHERE user_id = ? AND service = ?`, userID, service); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE store_accounts SET synced_at = NULL, wishlist_at = NULL WHERE user_id = ? AND service = ?`, userID, service)
	return err
}

// RenewStoreSecret replaces the secret a store has just replaced itself.
// ErrNotFound: old isn't the account's any more, as the user disconnected
// it or signed in again.
func (s *Store) RenewStoreSecret(ctx context.Context, userID int64, service, old, secret string) error {
	return mustAffect(s.q(ctx).ExecContext(ctx, `UPDATE store_accounts SET secret = ? WHERE user_id = ? AND service = ? AND secret = ?`,
		secret, userID, service, old))
}

// SetStoreSignedOut notes that the store no longer takes secret, which
// stops the regular sync. ErrNotFound: it isn't the account's any more.
func (s *Store) SetStoreSignedOut(ctx context.Context, userID int64, service, secret string) error {
	return mustAffect(s.q(ctx).ExecContext(ctx, `UPDATE store_accounts SET signed_out_at = coalesce(signed_out_at, `+nowSQL+`)
		WHERE user_id = ? AND service = ? AND secret = ?`, userID, service, secret))
}

// UserStore is one user's account at a store.
type UserStore struct {
	UserID  int64
	Service string
}

// StoresToSync lists the connected accounts last read before a time, or
// never, for the regular sync: not the signed-out ones.
func (s *Shared) StoresToSync(ctx context.Context, before time.Time) ([]UserStore, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (UserStore, error) {
		var u UserStore
		return u, r.Scan(&u.UserID, &u.Service)
	}, `SELECT user_id, service FROM store_accounts WHERE connected AND signed_out_at IS NULL
		AND (synced_at IS NULL OR synced_at < ?) ORDER BY user_id, service`, ts(before))
}

// StoreUsersToMatch lists the users with store games or wishes IGDB should
// be asked about (StoreToMatch, StoreWishesToAsk).
func (s *Shared) StoreUsersToMatch(ctx context.Context, recheck, daily time.Time) ([]int64, error) {
	return queryList(ctx, s.q(ctx), scanOne[int64], `SELECT user_id FROM store_games WHERE `+storeToMatch+`
		UNION SELECT w.user_id `+wishesToAsk+` ORDER BY user_id`, ts(recheck), ts(recheck), ts(daily))
}
