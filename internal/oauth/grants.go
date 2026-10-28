package oauth

import (
	"context"
	"database/sql"
	"time"
)

// GrantInfo is a grant as Settings and the operator's CLI list it.
type GrantInfo struct {
	ID         int64
	UserID     int64
	Login      string
	ClientID   string
	ClientName string
	CreatedAt  time.Time // consent
	ExpiresAt  time.Time // absolute limit
	UsedAt     time.Time // last tokens issued
	RevokedAt  time.Time // zero: not revoked
	RevokedBy  string
	State      string // active, revoked, expired or idle
}

const grantColumns = `g.id, g.user_id, u.auth_subject, g.client_id, c.name, g.created_at, g.expires_at, g.used_at,
	coalesce(g.revoked_at, ''), coalesce(g.revoked_by, '')
	FROM oauth_grants g JOIN users u ON u.id = g.user_id JOIN oauth_clients c ON c.id = g.client_id`

func scanGrants(rows *sql.Rows, now time.Time) ([]GrantInfo, error) {
	defer rows.Close()
	var out []GrantInfo
	for rows.Next() {
		var g GrantInfo
		var created, expires, used, revoked string
		if err := rows.Scan(&g.ID, &g.UserID, &g.Login, &g.ClientID, &g.ClientName, &created, &expires, &used, &revoked, &g.RevokedBy); err != nil {
			return nil, err
		}
		g.CreatedAt, g.ExpiresAt, g.UsedAt = parseTS(created), parseTS(expires), parseTS(used)
		if revoked != "" {
			g.RevokedAt = parseTS(revoked)
		}
		g.State = grantState(g, now)
		out = append(out, g)
	}
	return out, rows.Err()
}

func grantState(g GrantInfo, now time.Time) string {
	switch {
	case !g.RevokedAt.IsZero():
		return "revoked"
	case !now.Before(g.ExpiresAt):
		return "expired"
	case !now.Before(g.UsedAt.Add(IdleLimit)):
		return "idle"
	}
	return "active"
}

// Grants returns the user's live grants, newest first.
func (s *Server) Grants(ctx context.Context, userID int64) ([]GrantInfo, error) {
	now := s.now()
	rows, err := s.db.QueryContext(ctx, `SELECT `+grantColumns+`
		WHERE g.user_id = ? AND g.revoked_at IS NULL AND g.expires_at > ? AND g.used_at > ?
		ORDER BY g.created_at DESC, g.id DESC`, userID, ts(now), ts(now.Add(-IdleLimit)))
	if err != nil {
		return nil, err
	}
	return scanGrants(rows, now)
}

// RevokeGrant ends one of the user's live grants at once: its tokens stop
// working on their next use. ErrNotFound if the user has no such grant.
func (s *Server) RevokeGrant(ctx context.Context, userID, grantID int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE oauth_grants SET revoked_at = ?, revoked_by = 'user'
		WHERE id = ? AND user_id = ? AND revoked_at IS NULL`, ts(s.now()), grantID, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.log.Info("oauth grant revoked", "grant_id", grantID, "user_id", userID, "by", "user")
	return nil
}

// Prune deletes expired codes and tokens, and clients that registered
// over a day ago and never got a grant. Grants are kept.
func (s *Server) Prune(ctx context.Context) (int64, error) { return Prune(ctx, s.db, s.now()) }

// Prune is Server.Prune for a database without a configured server (the
// daily chores run whether or not remote access is on).
func Prune(ctx context.Context, d *sql.DB, now time.Time) (int64, error) {
	var total int64
	for _, q := range []struct {
		sql string
		arg string
	}{
		{`DELETE FROM oauth_tokens WHERE expires_at <= ?`, ts(now)},
		{`DELETE FROM oauth_codes WHERE expires_at <= ?`, ts(now)},
		{`DELETE FROM oauth_clients WHERE created_at <= ?
			AND id NOT IN (SELECT client_id FROM oauth_grants)
			AND id NOT IN (SELECT client_id FROM oauth_codes)`, ts(now.Add(-unusedClientTTL))},
	} {
		res, err := d.ExecContext(ctx, q.sql, q.arg)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}

// AllGrants lists every grant of every user, newest first: for the
// operator (butaca mcp grants), never for the web app.
func AllGrants(ctx context.Context, d *sql.DB, now time.Time) ([]GrantInfo, error) {
	rows, err := d.QueryContext(ctx, `SELECT `+grantColumns+` ORDER BY g.created_at DESC, g.id DESC`)
	if err != nil {
		return nil, err
	}
	return scanGrants(rows, now)
}

// RevokeAnyGrant ends any user's grant: for the operator (butaca mcp
// revoke). ErrNotFound if there is no such grant or it already ended by
// revocation.
func RevokeAnyGrant(ctx context.Context, d *sql.DB, grantID int64, now time.Time) error {
	res, err := d.ExecContext(ctx, `UPDATE oauth_grants SET revoked_at = ?, revoked_by = 'operator'
		WHERE id = ? AND revoked_at IS NULL`, ts(now), grantID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
