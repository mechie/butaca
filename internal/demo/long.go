package demo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Lengthen makes every name, title and note in the database (the seeded
// library) long, for checking that pages hold whatever length people
// and providers give them (the tour's long setup). Each keeps its own
// text first, so searches for it still find it, and runs on into words
// and one long unbroken one. It rewrites every row, so it takes a
// database where userID is the only user (Fresh), checked again in the
// transaction that rewrites it.
func Lengthen(ctx context.Context, db *sql.DB, userID int64) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := Fresh(ctx, tx, userID); err != nil {
		return err
	}
	for _, c := range longColumns {
		if err := lengthenColumn(ctx, tx, c.table, c.column, func(s string) string { return long(s, c.runes) }); err != nil {
			return err
		}
	}
	for _, c := range longJSON {
		if err := lengthenColumn(ctx, tx, c.table, c.column, lengthenJSON); err != nil {
			return err
		}
	}
	// A saved view finds what it was saved for: its text filters (a
	// gig's city) run on as the values they match do.
	if err := lengthenColumn(ctx, tx, "saved_views", "query", lengthenQuery); err != nil {
		return err
	}
	return tx.Commit()
}

// Fresh says whether userID is the only user in the database, with no
// one else's library in it.
func Fresh(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, userID int64) error {
	var others int
	if err := q.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM users WHERE id != ?) + (SELECT count(*) FROM library_entries WHERE user_id != ?)`,
		userID, userID).Scan(&others); err != nil {
		return err
	}
	if others > 0 {
		return errors.New("the database has other users in it")
	}
	return nil
}

// longColumns are the text columns people or providers fill, with how
// long each gets.
var longColumns = []struct {
	table, column string
	runes         int
}{
	{"works", "title", 160},
	{"works", "original_title", 160},
	{"collections", "name", 120},
	{"collections", "notes", 600},
	{"tags", "name", 60},
	{"people", "name", 60},
	{"people", "notes", 600},
	{"person_aliases", "alias", 60},
	{"saved_views", "name", 60},
	{"steam_games", "name", 160},
	{"steam_wishlist", "name", 160},
	{"store_games", "name", 160},
	{"store_wishes", "name", 160},
	{"store_accounts", "name", 60},
	{"steam_achievements", "name", 120},
	{"steam_achievements", "description", 300},
	{"oauth_clients", "name", 60},
	{"oauth_grants", "name", 60},
	{"users", "display_name", 60},
	{"recommendations", "free_text", 120},
	{"recommendations", "note", 300},
	{"activity", "note", 300},
	{"library_entries", "notes", 600},
	{"passes", "notes", 600},
	{"plays", "notes", 300},
	{"matches", "error", 160},
}

// longJSON are the JSON columns holding provider responses or what an
// import knew; their strings under longKeys are lengthened.
var longJSON = []struct{ table, column string }{
	{"works", "metadata"},
	{"works", "titles"},
	{"passes", "details"},
	{"matches", "hints"},
	{"matches", "candidates"},
	{"matches", "proposal"},
}

// longKeys are the JSON keys whose strings are text a page shows (titles,
// names, descriptions), as against IDs, URLs, dates and codes.
var longKeys = map[string]bool{
	"title": true, "name": true, "original_title": true, "original_name": true,
	"overview": true, "description": true, "deck": true, "value": true,
	"author": true, "creator": true, "author_name": true, "english": true, "romaji": true, "native": true,
	"city": true, "venue": true, "performers": true, "ca": true, "es": true, "local_title": true,
}

func lengthenColumn(ctx context.Context, tx *sql.Tx, table, column string, f func(string) string) error {
	changed, err := lengthened(ctx, tx, table, column, f)
	if err != nil {
		return fmt.Errorf("%s.%s: %w", table, column, err)
	}
	for id, s := range changed {
		// #nosec G202 -- table and column come from the lists above, never from input
		if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET `+column+` = ? WHERE rowid = ?`, s, id); err != nil {
			return fmt.Errorf("%s.%s: %w", table, column, err)
		}
	}
	return nil
}

// lengthened reads a column and returns, by rowid, the values f changes.
// Its rows are closed before lengthenColumn writes in the same
// transaction.
func lengthened(ctx context.Context, tx *sql.Tx, table, column string, f func(string) string) (map[int64]string, error) {
	// #nosec G202 -- as in lengthenColumn
	rows, err := tx.QueryContext(ctx, `SELECT rowid, `+column+` FROM `+table+` WHERE `+column+` IS NOT NULL AND `+column+` != ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	changed := map[int64]string{}
	for rows.Next() {
		var id int64
		var s string
		if err := rows.Scan(&id, &s); err != nil {
			return nil, err
		}
		if t := f(s); t != s {
			changed[id] = t
		}
	}
	return changed, rows.Err()
}

func lengthenQuery(s string) string {
	q, err := url.ParseQuery(s)
	if err != nil {
		return s
	}
	for k, vs := range q {
		if longKeys[k] {
			for i, v := range vs {
				vs[i] = long(v, 160)
			}
		}
	}
	return q.Encode()
}

func lengthenJSON(s string) string {
	var v any
	if json.Unmarshal([]byte(s), &v) != nil {
		return s
	}
	b, err := json.Marshal(lengthenValue("", v))
	if err != nil {
		return s
	}
	return string(b)
}

func lengthenValue(key string, v any) any {
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			v[k] = lengthenValue(k, x)
		}
	case []any:
		for i, x := range v {
			v[i] = lengthenValue(key, x)
		}
	case string:
		if longKeys[key] && !strings.Contains(v, "://") && strings.ContainsFunc(v, func(r rune) bool { return r > '9' }) {
			return long(v, 160)
		}
	}
	return v
}

// longTail runs on after a text: words, and one too long to break.
const longTail = " of the Extraordinarily Unforgettable Fernwehsehnsuchtsmelodienschreiber Chronicles, being a Most Faithful Account of Quiet Evenings and Rainy Sunday Afternoons Spent Far Beyond the Northern Mountains"

// long runs s on to n runes; a longer s stays as it is.
func long(s string, n int) string {
	r := []rune(s)
	if len(r) >= n {
		return s
	}
	for len(r) < n {
		r = append(r, []rune(longTail)...)
	}
	return strings.TrimRight(string(r[:n]), " ,")
}
