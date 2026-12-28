package demo

import (
	"context"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/store"
)

// connections gives Settings an assistant connected for a year that may
// change the library, and two read-only tokens sharing a name (their last
// characters tell them apart), one never used; after them, an assistant
// the user revoked and a token that expired. They show where remote MCP
// is on (make qa); the tokens behind them are none anyone holds. The
// assistant has added a film, finished a season (rated again by the user
// since, so it can't be undone) and dropped a film from the backlog,
// which was undone, and noted who recommended a game; the revoked one
// added a book.
func (sd *seeder) connections() {
	ctx, d, u := sd.ctx, sd.s.DB, sd.u
	const resource = "https://butaca-mcp.example.ts.net/mcp"
	const noEnd = "9999-12-31T23:59:59Z"
	ts := func(days int) string { return db.Time(sd.now.AddDate(0, 0, days)) }
	sd.do("adding remote MCP connections", func() error {
		if _, err := d.ExecContext(ctx, `INSERT OR IGNORE INTO oauth_clients (id, name, redirect_uris, created_at) VALUES
			('demo-assistant', 'Pocket Assistant', '["https://assistant.example/oauth/callback"]', ?),
			('demo-desk', 'Desk Assistant', '["https://desk.example/oauth/callback"]', ?)`, ts(-40), ts(-60)); err != nil {
			return err
		}
		_, err := d.ExecContext(ctx, `INSERT INTO oauth_grants
			(user_id, client_id, name, token_tail, scope, resource, created_at, expires_at, used_at) VALUES
			(?, 'demo-assistant', NULL, NULL, 'library:read library:write', ?, ?, ?, ?),
			(?, NULL, 'Steve laptop', '7Qk2', 'library:read', ?, ?, ?, ?),
			(?, NULL, 'Steve laptop', 'Rb8w', 'library:read', ?, ?, ?, NULL)`,
			u, resource, ts(-40), noEnd, ts(-3),
			u, resource, ts(-20), ts(70), ts(0),
			u, resource, ts(-2), noEnd)
		if err != nil {
			return err
		}
		_, err = d.ExecContext(ctx, `INSERT INTO oauth_grants
			(user_id, client_id, name, token_tail, scope, resource, created_at, expires_at, used_at) VALUES
			(?, 'demo-desk', NULL, NULL, 'library:read library:write', ?, ?, ?, ?),
			(?, NULL, 'Old script', 'P0aa', 'library:read', ?, ?, ?, ?)`,
			u, resource, ts(-60), noEnd, ts(-6),
			u, resource, ts(-120), ts(-30), ts(-35))
		return err
	})
	sd.assistantActions()
	// Its year ends only now that it has acted: whether a connection may
	// still act goes by the real clock, which can be past sd.now's year.
	sd.do("ending the assistant's year", func() error {
		_, err := d.ExecContext(ctx, `UPDATE oauth_grants SET expires_at = ? WHERE user_id = ? AND client_id = 'demo-assistant'`, ts(325), u)
		return err
	})
}

func (sd *seeder) assistantActions() {
	ctx, s, u := sd.ctx, sd.s, sd.u
	var grant int64
	sd.do("finding the assistant's grant", func() error {
		return s.DB.QueryRowContext(ctx, `SELECT id FROM oauth_grants WHERE user_id = ? AND client_id = 'demo-assistant'`, u).Scan(&grant)
	})
	act := func(tool string, fn func(ctx context.Context) (string, error)) int64 {
		var id int64
		sd.do("recording an assistant's "+tool, func() (err error) {
			id, err = s.Record(ctx, u, grant, tool, fn)
			return err
		})
		return id
	}
	act("add_work", func(ctx context.Context) (string, error) {
		_, err := s.AddEntry(ctx, u, store.NewEntry{Type: "movie", Title: "Paper Harbour", Backlog: true})
		return "Paper Harbour", err
	})
	kites := sd.entries["Kites over Lisbon"]
	seasons := sd.seasons(kites)
	if len(seasons) > 0 {
		var pass int64
		act("finish_pass", func(ctx context.Context) (string, error) {
			var err error
			pass, err = s.AddPass(ctx, u, kites, store.PassInput{SeasonID: seasons[0].ID, Status: "done",
				Finished: sd.day(0), Score: 6, Companions: []string{"Alex"}})
			return "Kites over Lisbon", err
		})
		// Rated again by the user since, twice: that action's Undo is
		// gone, and so is the first rating's in the entry's history.
		sd.do("rating the assistant's pass again", func() error { return s.RatePass(ctx, u, pass, store.Rating{Score: 7}, "", "") })
		sd.do("rating the assistant's pass once more", func() error { return s.RatePass(ctx, u, pass, store.Rating{Score: 8}, "", "") })
	}
	ferry := sd.entries["Ferryman's Song"]
	dropped := act("take_off_backlog", func(ctx context.Context) (string, error) {
		return "Ferryman's Song", s.SetBacklog(ctx, u, ferry, false)
	})
	act("set_owned", func(ctx context.Context) (string, error) {
		for _, title := range []string{"Orbit Gardener", "Tidebound"} {
			if err := s.SetOwned(ctx, u, sd.entries[title], store.OwnedEdit{Add: []string{"nintendo"}}); err != nil {
				return "", err
			}
		}
		return "nintendo", nil
	})
	act("add_recommender", func(ctx context.Context) (string, error) {
		_, err := s.AddRecommenders(ctx, u, sd.entries["Clockwork Lighthouse"], []int64{sd.persons["Jordan"]}, "Said to play it in the dark.", "")
		return "Clockwork Lighthouse", err
	})
	sd.do("undoing an assistant's action", func() error { return s.UndoAction(ctx, u, dropped, store.UndoneByUser) })

	sd.do("finding the revoked assistant's grant", func() error {
		return s.DB.QueryRowContext(ctx, `SELECT id FROM oauth_grants WHERE user_id = ? AND client_id = 'demo-desk'`, u).Scan(&grant)
	})
	act("add_work", func(ctx context.Context) (string, error) {
		_, err := s.AddEntry(ctx, u, store.NewEntry{Type: "book", Title: "The Salt Ledger", Backlog: true})
		return "The Salt Ledger", err
	})
	sd.do("revoking an assistant", func() error {
		_, err := s.DB.ExecContext(ctx, `UPDATE oauth_grants SET revoked_at = ?, revoked_by = 'user' WHERE id = ?`,
			db.Time(sd.now.AddDate(0, 0, -5)), grant)
		return err
	})
}
