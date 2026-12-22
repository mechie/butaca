package oauth

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Lifetime is how long a connection or token lasts, as its user chose
// when making it.
type Lifetime string

const (
	Days30  Lifetime = "30d"
	Days90  Lifetime = "90d"
	Year    Lifetime = "1y"
	Forever Lifetime = "none"
)

// Lifetimes are the choices, shortest first.
var Lifetimes = []Lifetime{Days30, Days90, Year, Forever}

// NoEnd is the end of a grant that lasts until revoked.
var NoEnd = time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)

// Default lifetimes when the user has made none before: a token is a
// secret pasted somewhere, a connection lives behind an assistant's login.
const (
	DefaultConnection = Year
	DefaultToken      = Days90
)

// ParseLifetime reads a submitted choice.
func ParseLifetime(s string) (Lifetime, bool) {
	for _, l := range Lifetimes {
		if string(l) == s {
			return l, true
		}
	}
	return "", false
}

// End is when a grant made at from with this lifetime ends.
func (l Lifetime) End(from time.Time) time.Time {
	from = from.UTC().Truncate(time.Second)
	switch l {
	case Days30:
		return from.AddDate(0, 0, 30)
	case Days90:
		return from.AddDate(0, 0, 90)
	case Year:
		return from.AddDate(1, 0, 0)
	}
	return NoEnd
}

// LastLifetime is the lifetime of the user's newest connection (or token,
// with token set), so the next one is offered the same; def if none.
func (s *Server) LastLifetime(ctx context.Context, userID int64, token bool, def Lifetime) (Lifetime, error) {
	var created, expires string
	err := s.db.QueryRowContext(ctx, `SELECT created_at, expires_at FROM oauth_grants
		WHERE user_id = ? AND (client_id IS NULL) = ? ORDER BY created_at DESC, id DESC LIMIT 1`, userID, token).
		Scan(&created, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return def, nil
	}
	if err != nil {
		return "", err
	}
	for _, l := range Lifetimes {
		if ts(l.End(parseTS(created))) == expires {
			return l, nil
		}
	}
	return def, nil
}
