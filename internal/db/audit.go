package db

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// Every write to a user-editable table is recorded in change_log, in the
// same transaction, by triggers generated here from the live schema. The
// migration runner drops them before each migration (so a migration can
// alter tables freely and its own data fixes aren't logged as user edits)
// and recreates them after it, in the same transaction.

// auditOwners lists the audited tables, each with an SQL expression for
// the user who owns a row; X stands for OLD or NEW.
var auditOwners = map[string]string{
	"users":             "X.id",
	"works":             "X.created_by", // NULL for provider works: shared catalog data
	"people":            "X.user_id",
	"person_aliases":    "X.user_id",
	"library_entries":   "X.user_id",
	"recommendations":   entryOwner,
	"tags":              "X.user_id",
	"entry_tags":        entryOwner,
	"entry_owned":       entryOwner,
	"passes":            entryOwner,
	"pass_people":       "(SELECT e.user_id FROM passes p JOIN library_entries e ON e.id = p.entry_id WHERE p.id = X.pass_id)",
	"activity":          entryOwner,
	"plays":             entryOwner,
	"play_players":      "(SELECT e.user_id FROM plays p JOIN library_entries e ON e.id = p.entry_id WHERE p.id = X.play_id)",
	"collections":       "X.user_id",
	"collection_works":  "(SELECT user_id FROM collections WHERE id = X.collection_id)",
	"saved_views":       "X.user_id",
	"year_ranks":        "X.user_id",
	"series_follows":    "X.user_id",
	"health_dismissals": "X.user_id",
	"steam_playtime":    "X.user_id",
}

// auditUpdatesOnly are audited tables whose rows only the app adds, and
// none deletes: what the user has a say in is what becomes of them.
var auditUpdatesOnly = map[string]bool{"steam_playtime": true}

const entryOwner = "(SELECT user_id FROM library_entries WHERE id = X.entry_id)"

// auditEntries are the audited tables whose rows belong to a library
// entry, each with an SQL expression for it (change_log.entry_id, which
// an entry's history is read by); X stands for OLD or NEW.
var auditEntries = map[string]string{
	"library_entries": "X.id",
	"recommendations": "X.entry_id",
	"entry_tags":      "X.entry_id",
	"entry_owned":     "X.entry_id",
	"passes":          "X.entry_id",
	"pass_people":     "(SELECT entry_id FROM passes WHERE id = X.pass_id)",
	"activity":        "X.entry_id",
	"plays":           "X.entry_id",
	"play_players":    "(SELECT entry_id FROM plays WHERE id = X.play_id)",
	"year_ranks":      "X.entry_id",
	"steam_playtime":  "coalesce(NEW.entry_id, OLD.entry_id)", // only updates are logged
	// The user's say about the health page, not a change to the entry:
	// kept out of its history.
	"health_dismissals": "NULL",
}

// unaudited tables are left out of change_log. A test fails
// on any table in neither list, so each new table gets a decision.
var unaudited = map[string]bool{
	"schema_migrations":  true,
	"change_log":         true,
	"provider_cache":     true, // provider responses, re-fetchable
	"provider_state":     true, // provider tokens; may hold secrets
	"app_secrets":        true, // keys the app made for itself
	"jobs":               true, // background work queue
	"steam_games":        true, // mirror of a Steam library, rewritten by each sync
	"steam_achievements": true, // mirror of what Steam says of a game, shared
	"steam_wishlist":     true, // mirror of a Steam wishlist, rewritten by each sync
	"steam_months":       true, // mirror of Steam's yearly Replay
	"steam_years":        true, // which Replays were asked for
	"steam_unlocks":      true, // mirror of what each user unlocked, as Steam has it
	"store_accounts":     true, // sign-ins at stores; may hold secrets
	"store_games":        true, // mirror of the libraries at other stores, rewritten by each sync
	"store_wishes":       true, // mirror of the wishlists there, rewritten by each sync
	"store_game_moves":   true, // what undoing an entry's change of work puts back
	"work_store_ids":     true, // derived from works' external_ids by triggers
	"matches":            true, // import matching queue: provider candidates; accepting logs on works and entries
	"oauth_clients":      true, // remote MCP credentials (kit/oauth): hashes and their bookkeeping
	"oauth_grants":       true,
	"oauth_codes":        true,
	"oauth_tokens":       true,
	"genre_names":        true, // the genre vocabulary, written by migrations
	"genre_counts":       true, // derived from entries and works by triggers
	"agent_actions":      true, // a log of assistants' changes, which change_log holds already
	"years":              true, // the years a date can hold, written by its migration
}

// auditSkipColumns are left out of the logged JSON: updated_at repeats
// change_log.at, and works.metadata (with its fetch time) and
// works.titles are provider data that can be fetched again (change_log
// rows are kept forever; TMDB's terms allow 6 months). An update that
// changes only these isn't logged.
var auditSkipColumns = map[string]bool{
	"updated_at":  true,
	"created_by":  true, // works: the row's owner, already change_log.user_id
	"metadata":    true,
	"metadata_at": true,
	"titles":      true,
	"links":       true, // IDs at other sites, from Wikidata (CC0)
	"links_at":    true,
	"synced_at":   true, // collections: when a shared one was last read from its provider
	// works: lengths kept from metadata by triggers (0033_work_lengths.sql)
	"minutes":        true,
	"episodes":       true,
	"aired_episodes": true,
	// works: genres kept from metadata by triggers (0035_genres.sql)
	"genres": true,
}

// jsonColumns hold JSON and are logged as JSON rather than as strings.
var jsonColumns = map[string]bool{
	"external_ids":  true,
	"details":       true,
	"custom_genres": true,
}

const auditPrefix = "audit_"

func dropAuditTriggers(ctx context.Context, tx *sql.Tx) error {
	names, err := queryStrings(ctx, tx,
		`SELECT name FROM sqlite_schema WHERE type = 'trigger' AND name GLOB ?`, auditPrefix+"*")
	if err != nil {
		return err
	}
	for _, n := range names {
		if _, err := tx.ExecContext(ctx, `DROP TRIGGER `+QuoteIdent(n)); err != nil {
			return err
		}
	}
	return nil
}

func createAuditTriggers(ctx context.Context, tx *sql.Tx) error {
	tables, err := queryStrings(ctx, tx,
		`SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\' ORDER BY name`)
	if err != nil {
		return err
	}
	logCols, err := queryStrings(ctx, tx, `SELECT name FROM pragma_table_info('change_log')`)
	if err != nil {
		return err
	}
	byEntry := slices.Contains(logCols, "entry_id") // not before its migration
	for _, t := range tables {
		owner, ok := auditOwners[t]
		if !ok {
			continue
		}
		// table_info leaves out generated columns, which can't be written.
		cols, err := queryStrings(ctx, tx, `SELECT name FROM pragma_table_info(?) ORDER BY cid`, t)
		if err != nil {
			return err
		}
		// A schema from before the owner column was added (a migration
		// test stopping early) has no owner yet.
		if c, ok := strings.CutPrefix(owner, "X."); ok && !slices.Contains(cols, c) {
			owner = "NULL"
		}
		entry := ""
		if byEntry && auditEntries[t] != "NULL" {
			entry = auditEntries[t]
		}
		for _, stmt := range auditTriggers(t, owner, entry, cols) {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("audit trigger on %s: %w", t, err)
			}
		}
	}
	return nil
}

// auditTriggers writes table's triggers; entry is "" when its rows belong
// to no entry.
func auditTriggers(table, owner, entry string, cols []string) []string {
	softDelete := false
	for _, c := range cols {
		if c == "deleted_at" {
			softDelete = true
		}
	}
	row := func(x string) string {
		var args []string
		for _, c := range cols {
			if auditSkipColumns[c] {
				continue
			}
			v := x + "." + QuoteIdent(c)
			if jsonColumns[c] {
				v = "json(" + v + ")"
			}
			args = append(args, quoteString(c), v)
		}
		return "json_object(" + strings.Join(args, ", ") + ")"
	}
	insert := `INSERT INTO change_log (user_id, table_name, row_id, op, before, after) VALUES `
	own := func(x string) string { return strings.ReplaceAll(owner, "X.", x+".") }
	if entry != "" {
		insert = `INSERT INTO change_log (user_id, entry_id, table_name, row_id, op, before, after) VALUES `
		own = func(x string) string { return strings.ReplaceAll(owner+", "+entry, "X.", x+".") }
	}
	q := QuoteIdent(table)
	name := func(op string) string { return QuoteIdent(auditPrefix + table + "_" + op) }

	updateOp := "'update'"
	deleteOp := "'delete'"
	if softDelete {
		updateOp = `CASE WHEN OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL THEN 'delete'
			WHEN OLD.deleted_at IS NOT NULL AND NEW.deleted_at IS NULL THEN 'restore'
			ELSE 'update' END`
		deleteOp = "'purge'"
	}
	update := fmt.Sprintf("CREATE TRIGGER %s AFTER UPDATE ON %s WHEN %s IS NOT %s BEGIN\n\t%s(%s, %s, NEW.rowid, %s, %s, %s);\nEND",
		name("update"), q, row("OLD"), row("NEW"), insert, own("NEW"), quoteString(table), updateOp, row("OLD"), row("NEW"))
	if auditUpdatesOnly[table] {
		return []string{update}
	}
	return []string{
		update,
		fmt.Sprintf("CREATE TRIGGER %s AFTER INSERT ON %s BEGIN\n\t%s(%s, %s, NEW.rowid, 'insert', NULL, %s);\nEND",
			name("insert"), q, insert, own("NEW"), quoteString(table), row("NEW")),
		fmt.Sprintf("CREATE TRIGGER %s AFTER DELETE ON %s BEGIN\n\t%s(%s, %s, OLD.rowid, %s, %s, NULL);\nEND",
			name("delete"), q, insert, own("OLD"), quoteString(table), deleteOp, row("OLD")),
	}
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func queryStrings(ctx context.Context, q querier, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// QuoteIdent quotes an SQL identifier.
func QuoteIdent(s string) string  { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
func quoteString(s string) string { return `'` + strings.ReplaceAll(s, `'`, `''`) + `'` }
