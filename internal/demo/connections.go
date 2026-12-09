package demo

import (
	"github.com/mechie/butaca/internal/db"
)

// connections gives Settings an assistant connected without an end, one
// for a year, and two tokens sharing a name (their last characters tell
// them apart), one never used. They show where remote MCP is on (make
// qa); the tokens behind them are none anyone holds.
func (sd *seeder) connections() {
	ctx, d, u := sd.ctx, sd.s.DB, sd.u
	const resource = "https://butaca-mcp.example.ts.net/mcp"
	ts := func(days int) string { return db.Time(sd.now.AddDate(0, 0, days)) }
	sd.do("adding remote MCP connections", func() error {
		if _, err := d.ExecContext(ctx, `INSERT OR IGNORE INTO oauth_clients (id, name, redirect_uris, created_at) VALUES
			('demo-assistant', 'Pocket Assistant', '["https://assistant.example/oauth/callback"]', ?)`, ts(-40)); err != nil {
			return err
		}
		_, err := d.ExecContext(ctx, `INSERT INTO oauth_grants
			(user_id, client_id, name, token_tail, scope, resource, created_at, expires_at, used_at) VALUES
			(?, 'demo-assistant', NULL, NULL, 'library:read', ?, ?, ?, ?),
			(?, NULL, 'Steve laptop', '7Qk2', 'library:read', ?, ?, ?, ?),
			(?, NULL, 'Steve laptop', 'Rb8w', 'library:read', ?, ?, ?, NULL)`,
			u, resource, ts(-40), ts(325), ts(-3),
			u, resource, ts(-20), ts(70), ts(0),
			u, resource, ts(-2), "9999-12-31T23:59:59Z")
		return err
	})
}
