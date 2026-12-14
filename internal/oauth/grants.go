package oauth

import (
	"context"
	"database/sql"
	"log/slog"
	"slices"
	"strings"
	"time"
)

// GrantInfo is a grant as Settings and the operator's CLI list it: a
// client's connection, or a token the user made.
type GrantInfo struct {
	ID        int64
	UserID    int64
	Login     string
	ClientID  string // "" for a token
	Name      string // the client's name, or the token's
	TokenTail string // a token's last four characters
	CreatedAt time.Time
	ExpiresAt time.Time // NoEnd: until revoked
	UsedAt    time.Time // last seen; zero: never
	RevokedAt time.Time // zero: not revoked
	RevokedBy string
	State     string // active, revoked or expired
	Write     bool   // may change the library
}

// Token reports whether the grant is a token the user made.
func (g GrantInfo) Token() bool { return g.ClientID == "" }

// Ends reports whether the grant has an end other than revocation.
func (g GrantInfo) Ends() bool { return g.ExpiresAt.Before(NoEnd) }

const grantColumns = `g.id, g.user_id, u.auth_subject, coalesce(g.client_id, ''), coalesce(c.name, g.name),
	coalesce(g.token_tail, ''), g.created_at, g.expires_at, coalesce(g.used_at, ''),
	coalesce(g.revoked_at, ''), coalesce(g.revoked_by, ''), g.scope
	FROM oauth_grants g JOIN users u ON u.id = g.user_id LEFT JOIN oauth_clients c ON c.id = g.client_id`

func scanGrants(rows *sql.Rows, now time.Time) ([]GrantInfo, error) {
	defer rows.Close()
	var out []GrantInfo
	for rows.Next() {
		var g GrantInfo
		var created, expires, used, revoked, scope string
		if err := rows.Scan(&g.ID, &g.UserID, &g.Login, &g.ClientID, &g.Name, &g.TokenTail,
			&created, &expires, &used, &revoked, &g.RevokedBy, &scope); err != nil {
			return nil, err
		}
		g.Write = slices.Contains(strings.Fields(scope), ScopeWrite)
		g.CreatedAt, g.ExpiresAt = parseTS(created), parseTS(expires)
		if used != "" {
			g.UsedAt = parseTS(used)
		}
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
	}
	return "active"
}

// Ended reports whether the grant was revoked or expired.
func (g GrantInfo) Ended() bool { return g.State != "active" }

// EndedAt is when the grant was revoked or expired.
func (g GrantInfo) EndedAt() time.Time {
	if !g.RevokedAt.IsZero() {
		return g.RevokedAt
	}
	return g.ExpiresAt
}

// Grants manages users' grants: their list in Settings, revoking and
// deleting them. It needs only the database, so the web app has it
// whether or not remote MCP is on: users can still see, revoke and
// delete what they connected, and undo what it did.
type Grants struct {
	db  *sql.DB
	now func() time.Time
	log *slog.Logger
}

// NewGrants manages the grants in d. now and log may be nil.
func NewGrants(d *sql.DB, now func() time.Time, log *slog.Logger) *Grants {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Grants{db: d, now: now, log: log}
}

// List returns the user's grants they haven't deleted: live ones
// first, then ended ones, each newest first.
func (s *Grants) List(ctx context.Context, userID int64) ([]GrantInfo, error) {
	now := s.now()
	rows, err := s.db.QueryContext(ctx, `SELECT `+grantColumns+`
		WHERE g.user_id = ? AND g.deleted_at IS NULL
		ORDER BY g.revoked_at IS NOT NULL OR g.expires_at <= ?, g.created_at DESC, g.id DESC`, userID, ts(now))
	if err != nil {
		return nil, err
	}
	return scanGrants(rows, now)
}

// Get returns one of the user's grants they haven't deleted, live or
// ended. ErrNotFound if the user has no such grant.
func (s *Grants) Get(ctx context.Context, userID, grantID int64) (GrantInfo, error) {
	now := s.now()
	rows, err := s.db.QueryContext(ctx, `SELECT `+grantColumns+`
		WHERE g.id = ? AND g.user_id = ? AND g.deleted_at IS NULL`, grantID, userID)
	if err != nil {
		return GrantInfo{}, err
	}
	gs, err := scanGrants(rows, now)
	if err != nil {
		return GrantInfo{}, err
	}
	if len(gs) == 0 {
		return GrantInfo{}, ErrNotFound
	}
	return gs[0], nil
}

// NewToken makes a token for the user with this ID, for a
// client that takes a pasted bearer token rather than signing in. It
// reads what a connection reads, and writes if write is set, until it
// ends or is revoked. The token is returned once and stored only as its
// hash.
func (s *Server) NewToken(ctx context.Context, userID int64, name string, l Lifetime, write bool) (token string, grantID int64, err error) {
	now := s.now()
	end := l.End(now)
	token, hash := newSecret(prefixToken)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO oauth_grants (user_id, name, token_tail, scope, resource, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, userID, cleanName(name), token[len(token)-4:], GrantScope(write), s.resource, ts(now), ts(end))
	if err != nil {
		return "", 0, err
	}
	grantID, _ = res.LastInsertId()
	if _, err := tx.ExecContext(ctx, `INSERT INTO oauth_tokens (hash, grant_id, kind, expires_at) VALUES (?, ?, 'access', ?)`,
		hash, grantID, ts(end)); err != nil {
		return "", 0, err
	}
	if err := tx.Commit(); err != nil {
		return "", 0, err
	}
	s.log.Info("oauth token created", "grant_id", grantID, "user_id", userID)
	return token, grantID, nil
}

// Revoke ends one of the user's live grants at once: its tokens stop
// working on their next use. ErrNotFound if the user has no such grant.
func (s *Grants) Revoke(ctx context.Context, userID, grantID int64) error {
	now := ts(s.now())
	res, err := s.db.ExecContext(ctx, `UPDATE oauth_grants SET revoked_at = ?, revoked_by = 'user'
		WHERE id = ? AND user_id = ? AND revoked_at IS NULL AND expires_at > ?`, now, grantID, userID, now)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.log.Info("oauth grant revoked", "grant_id", grantID, "user_id", userID, "by", "user")
	return nil
}

// Delete takes one of the user's ended grants off their list.
// ErrNotFound if the user has no such grant, or it hasn't ended.
func (s *Grants) Delete(ctx context.Context, userID, grantID int64) error {
	now := ts(s.now())
	res, err := s.db.ExecContext(ctx, `UPDATE oauth_grants SET deleted_at = ?
		WHERE id = ? AND user_id = ? AND deleted_at IS NULL AND (revoked_at IS NOT NULL OR expires_at <= ?)`, now, grantID, userID, now)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Prune deletes expired tokens, codes a day after they expire, and clients that registered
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
		// Rotated-out refresh tokens are kept to catch their reuse, for a
		// while; tokens of ended grants work no more.
		{`DELETE FROM oauth_tokens WHERE used_at <= ?`, ts(now.Add(-spentRefreshMemory))},
		{`DELETE FROM oauth_tokens WHERE grant_id IN
			(SELECT id FROM oauth_grants WHERE revoked_at IS NOT NULL OR expires_at <= ?)`, ts(now)},
		{`DELETE FROM oauth_codes WHERE expires_at <= ?`, ts(now.Add(-codeMemory))},
		{`DELETE FROM oauth_clients WHERE created_at <= ?
			AND id NOT IN (SELECT client_id FROM oauth_grants WHERE client_id IS NOT NULL)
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
