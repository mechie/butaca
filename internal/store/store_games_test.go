package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/fuzzy"
)

var storeAt = time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)

// libraryText is what the user's untracked games are, a line each.
func libraryText(t *testing.T, s *Store, u int64, service string) string {
	t.Helper()
	var out []string
	for _, g := range must[[]UntrackedGame](t)(s.UntrackedGames(t.Context(), u, service)) {
		out = append(out, fmt.Sprintf("%s %s %d %s", g.Name, strings.Join(g.Services, "+"), g.Minutes, g.Show()))
	}
	return strings.Join(out, "\n")
}

// rowOf is a store game's row.
func rowOf(t *testing.T, s *Store, u int64, service, id string) int64 {
	t.Helper()
	var row int64
	check(t, s.DB.QueryRowContext(t.Context(), `SELECT id FROM store_games WHERE user_id = ? AND service = ? AND game_id = ?`, u, service, id).Scan(&row))
	return row
}

// asked is a store's game as IGDB would be asked about it now.
func asked(t *testing.T, s *Store, u int64, service, id string) StoreUnmatched {
	t.Helper()
	g := StoreUnmatched{Service: service}
	var uids string
	check(t, s.DB.QueryRowContext(t.Context(), `SELECT id, name, igdb_uids, coalesce(igdb_id, 0) FROM store_games WHERE user_id = ? AND service = ? AND game_id = ?`, u, service, id).
		Scan(&g.ID, &g.Name, &uids, &g.IGDBID))
	check(t, json.Unmarshal([]byte(uids), &g.IGDBUIDs))
	return g
}

// matchAs says which IGDB games a store's are.
func matchAs(t *testing.T, s *Store, u int64, service string, games map[string]int64) {
	t.Helper()
	var list []StoreMatch
	for id, game := range games {
		list = append(list, StoreMatch{Asked: asked(t, s, u, service, id), Game: game})
	}
	check(t, s.SetStoreMatches(t.Context(), u, list, storeAt))
}

// What an account lists is what's owned there, down to nothing, and only
// while it's the one connected.
func TestStoreSync(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, other := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	keep := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Lantern Keep", ExternalIDs: map[string]any{"gog": "11"}}))
	tide := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Tidebound", ExternalIDs: map[string]any{"igdb": 7012}}))
	theirs := must[int64](t)(s.AddEntry(ctx, other, NewEntry{Type: "game", Title: "Lantern Keep", ExternalIDs: map[string]any{"gog": 11}}))
	is := func(what string, entry int64, want string) {
		t.Helper()
		if got := ownedText(t, s, u, entry); got != want {
			t.Errorf("%s: owned on %q, want %q", what, got, want)
		}
	}
	save := func(at time.Time, games ...StoreOwned) {
		t.Helper()
		check(t, s.SaveStoreGames(ctx, u, "gog", "one", games, at))
	}
	all := []StoreOwned{{ID: "11", Name: "Lantern Keep", Minutes: 90, LastPlayed: storeAt}, {ID: "12", Name: "Tidebound", IGDBUIDs: []string{"b", "a"}},
		{ID: "13", Name: "Moss Circuit"}, {Name: "No ID"}}

	check(t, s.ConnectStore(ctx, u, "gog", "alex", "one"))
	if a := must[StoreAccount](t)(s.StoreAccount(ctx, u, "gog")); a != (StoreAccount{Service: "gog", Name: "alex", Connected: true}) {
		t.Errorf("connected %+v", a)
	}
	save(storeAt, all...)
	matchAs(t, s, u, "gog", map[string]int64{"12": 7012, "13": 0})
	is("by the store's ID", keep, "gog s")
	is("by IGDB's", tide, "gog s")
	if o := must[[]Owned](t)(s.OwnedOn(ctx, other, theirs)); len(o) != 0 {
		t.Errorf("another user owns %+v", o)
	}
	check(t, s.SetOwned(ctx, u, keep, OwnedEdit{Remove: []string{"gog"}}))
	is("unticked", keep, "gog s")
	if p := must[[]StorePlay](t)(s.StorePlays(ctx, u, keep)); !slices.Equal(p, []StorePlay{{Service: "gog", Hours: 1.5, LastPlayed: storeAt}}) {
		t.Errorf("play %+v", p)
	}
	if p := must[[]StorePlay](t)(s.StorePlays(ctx, u, tide)); len(p) != 0 {
		t.Errorf("play of an unplayed game %+v", p)
	}

	// Another secret isn't this account's: nothing changes.
	for _, secret := range []string{"two", ""} {
		if err := s.SaveStoreGames(ctx, u, "gog", secret, nil, storeAt.Add(time.Hour)); !errors.Is(err, ErrNotFound) {
			t.Errorf("saved with secret %q: %v", secret, err)
		}
	}
	is("after a stale sync", keep, "gog s")

	// A lower total is a bad answer; a game that left the list isn't owned.
	save(storeAt.Add(time.Hour), StoreOwned{ID: "11", Minutes: 30})
	is("still listed", keep, "gog s")
	is("no longer", tide, "")
	if p := must[[]StorePlay](t)(s.StorePlays(ctx, u, keep)); len(p) != 1 || p[0].Hours != 1.5 || !p[0].LastPlayed.Equal(storeAt) {
		t.Errorf("play after a lower total %+v", p)
	}
	save(storeAt.Add(2 * time.Hour))
	is("an empty library", keep, "")
	if a := must[StoreAccount](t)(s.StoreAccount(ctx, u, "gog")); !a.Synced.Equal(storeAt.Add(2 * time.Hour)) {
		t.Errorf("synced %v", a.Synced)
	}
	save(storeAt.Add(3*time.Hour), all...)
	is("back", tide, "gog s")

	// The same account signed in again keeps its games; another's haven't
	// been read yet.
	check(t, s.ConnectStore(ctx, u, "gog", "alex", "two"))
	is("signed in again", keep, "gog s")
	check(t, s.ConnectStore(ctx, u, "gog", "sam", "three"))
	is("another account", keep, "")
	if a := must[StoreAccount](t)(s.StoreAccount(ctx, u, "gog")); !a.Synced.IsZero() {
		t.Errorf("another account synced %v", a.Synced)
	}
	check(t, s.SaveStoreGames(ctx, u, "gog", "three", all[:1], storeAt))
	is("its games", keep, "gog s")

	if got := must[string](t)(s.DisconnectStore(ctx, u, "gog")); got != "three" {
		t.Errorf("the secret it had: %q", got)
	}
	if got := must[string](t)(s.DisconnectStore(ctx, u, "gog")); got != "" {
		t.Errorf("disconnected twice: %q", got)
	}
	is("disconnected", keep, "")
	if _, err := s.StoreSecret(ctx, u, "gog"); !errors.Is(err, ErrNotFound) {
		t.Errorf("secret after disconnecting: %v", err)
	}
	if _, err := s.StoreAccount(ctx, u, "gog"); !errors.Is(err, ErrNotFound) {
		t.Errorf("account after disconnecting: %v", err)
	}
	for _, service := range []string{"steam", "nowhere"} {
		if s.ConnectStore(ctx, u, service, "x", "y") == nil || s.ImportStoreGames(ctx, u, service, nil, storeAt) == nil {
			t.Errorf("connected %s", service)
		}
	}
	if s.ConnectStore(ctx, u, "gog", "x", "") == nil {
		t.Error("connected without a secret")
	}
}

// A file only adds, and the user has the last word on what it says.
func TestStoreImport(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	id := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Lantern Keep", ExternalIDs: map[string]any{"battlenet": "keep"}}))
	is := func(what, want string) {
		t.Helper()
		if got := ownedText(t, s, u, id); got != want {
			t.Errorf("%s: owned on %q, want %q", what, got, want)
		}
	}
	bring := func(at time.Time, ids ...string) {
		t.Helper()
		var games []StoreOwned
		for _, id := range ids {
			games = append(games, StoreOwned{ID: id, Name: "Game " + id})
		}
		check(t, s.ImportStoreGames(ctx, u, "battlenet", games, at))
	}
	bring(storeAt, "keep", "old")
	is("imported", "battlenet")
	if o := must[[]Owned](t)(s.OwnedOn(ctx, u, id)); len(o) != 1 || !o[0].Listed || o[0].Synced {
		t.Errorf("owned %+v", o)
	}
	bring(storeAt.Add(time.Hour), "new")
	is("missing from the next file", "battlenet")
	if n := len(must[[]UntrackedGame](t)(s.UntrackedGames(ctx, u, "battlenet"))); n != 2 {
		t.Errorf("%d untracked games", n)
	}
	if a := must[StoreAccount](t)(s.StoreAccount(ctx, u, "battlenet")); a.Connected || !a.Synced.Equal(storeAt.Add(time.Hour)) {
		t.Errorf("account %+v", a)
	}
	check(t, s.SetOwned(ctx, u, id, OwnedEdit{Remove: []string{"battlenet"}}))
	is("unticked", "")
	bring(storeAt.Add(2*time.Hour), "keep")
	is("unticked and brought again", "")
	check(t, s.SetOwned(ctx, u, id, OwnedEdit{Add: []string{"battlenet"}}))
	is("ticked", "battlenet")
	if due := must[[]UserStore](t)(shared(s).StoresToSync(ctx, storeAt.AddDate(1, 0, 0))); len(due) != 0 {
		t.Errorf("a file to sync: %+v", due)
	}
	if got := must[string](t)(s.DisconnectStore(ctx, u, "battlenet")); got != "" {
		t.Errorf("a file's secret: %q", got)
	}
	is("removed", "")
}

// A backup leaves the secret out: there's none to sync with.
func TestStoreSecretLeftOut(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	check(t, s.ConnectStore(ctx, u, "epic", "alex", db.NoSignIn))
	if secret, err := s.StoreSecret(ctx, u, "epic"); secret != "" || !errors.Is(err, ErrNotFound) {
		t.Errorf("secret %q, %v", secret, err)
	}
	if got := must[string](t)(s.DisconnectStore(ctx, u, "epic")); got != db.NoSignIn {
		t.Errorf("disconnected with %q", got)
	}
	if l := must[[]StoreAccount](t)(s.StoreAccounts(ctx, u)); len(l) != 0 {
		t.Errorf("accounts %+v", l)
	}
}

func TestStoreAccounts(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, other := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	check(t, s.ConnectStore(ctx, u, "itch", "alex", "i"))
	check(t, s.ConnectStore(ctx, u, "gog", "alex", "g"))
	check(t, s.ConnectStore(ctx, other, "gog", "robin", "g"))
	if l := must[[]StoreAccount](t)(s.StoreAccounts(ctx, u)); len(l) != 2 || l[0].Service != "gog" || l[1].Service != "itch" {
		t.Errorf("accounts %+v", l)
	}
	check(t, s.ImportStoreGames(ctx, other, "battlenet", []StoreOwned{{ID: "a", Name: "Saltpan"}}, storeAt))
	check(t, s.ConnectStore(ctx, other, "epic", "robin", "e"))
	var order []string
	for _, a := range must[[]StoreAccount](t)(s.StoreAccounts(ctx, other)) {
		order = append(order, a.Service)
	}
	if want := []string{"gog", "epic", "battlenet"}; !slices.Equal(order, want) {
		t.Errorf("stores in the order %q, want %q", order, want)
	}
	must[string](t)(s.DisconnectStore(ctx, other, "epic"))
	due := func(want ...UserStore) {
		t.Helper()
		if got := must[[]UserStore](t)(shared(s).StoresToSync(ctx, storeAt)); !slices.Equal(got, want) {
			t.Errorf("due %+v, want %+v", got, want)
		}
	}
	due(UserStore{u, "gog"}, UserStore{u, "itch"}, UserStore{other, "gog"})
	check(t, s.SaveStoreGames(ctx, u, "itch", "i", nil, storeAt))
	due(UserStore{u, "gog"}, UserStore{other, "gog"})

	check(t, s.RenewStoreSecret(ctx, u, "gog", "g", "g2"))
	if err := s.RenewStoreSecret(ctx, u, "gog", "g", "g3"); !errors.Is(err, ErrNotFound) {
		t.Errorf("renewed from an old secret: %v", err)
	}
	if got := must[string](t)(s.StoreSecret(ctx, other, "gog")); got != "g" {
		t.Errorf("another user's secret became %q", got)
	}
	if err := s.SetStoreSignedOut(ctx, u, "gog", "g"); !errors.Is(err, ErrNotFound) {
		t.Errorf("signed out with an old secret: %v", err)
	}
	check(t, s.SetStoreSignedOut(ctx, u, "gog", "g2"))
	due(UserStore{other, "gog"})
	signedOut := func(want bool) {
		t.Helper()
		if a := must[StoreAccount](t)(s.StoreAccount(ctx, u, "gog")); a.SignedOut != want || !a.Connected {
			t.Errorf("account %+v, want signed out %v", a, want)
		}
	}
	signedOut(true)
	check(t, s.SaveStoreGames(ctx, u, "gog", "g2", nil, storeAt.Add(-time.Hour))) // it was a hiccup
	signedOut(false)
	check(t, s.SetStoreSignedOut(ctx, u, "gog", "g2"))
	check(t, s.ConnectStore(ctx, u, "gog", "alex", "g4"))
	signedOut(false)
}

// One entry has each game: the one whose work names it, else the first
// with its IGDB game.
func TestStoreGameLinks(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	add := func(title string, ids map[string]any) int64 {
		return must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: title, ExternalIDs: ids}))
	}
	byGame := add("Fog Lamp", map[string]any{"igdb": 7001})
	add("Fog Lamp again", map[string]any{"igdb": 7001})
	named := add("Fog Lamp Deluxe", map[string]any{"epic": "x2", "igdb": 7002})
	add("Fog Lamp Deluxe again", map[string]any{"epic": "x2"})
	check(t, s.ConnectStore(ctx, u, "epic", "", "k"))
	check(t, s.SaveStoreGames(ctx, u, "epic", "k", []StoreOwned{{ID: "x1", Name: "Fog Lamp"}, {ID: "x2", Name: "Fog Lamp Deluxe"}}, storeAt))
	matchAs(t, s, u, "epic", map[string]int64{"x1": 7001, "x2": 7001})
	links := func() string {
		return strings.Join(must[[]string](t)(queryList(ctx, s.DB, scanOne[string], `SELECT game_id || '=' || entry_id FROM v_store_games ORDER BY 1`)), " ")
	}
	if got, want := links(), fmt.Sprintf("x1=%d x2=%d", byGame, named); got != want {
		t.Errorf("links %s, want %s", got, want)
	}
	check(t, s.TrashEntry(ctx, u, byGame))
	if got := links(); got == fmt.Sprintf("x1=%d x2=%d", byGame, named) || !strings.HasPrefix(got, "x1=") {
		t.Errorf("links after trashing the first %s", got)
	}
	// The IDs follow the work.
	if _, err := s.DB.ExecContext(ctx, `UPDATE works SET external_ids = '{"epic": 5, "gog": ["no"], "igdb_url": "u", "steam": "1"}' WHERE title = 'Fog Lamp Deluxe'`); err != nil {
		t.Fatal(err)
	}
	ids := func() string {
		return strings.Join(must[[]string](t)(queryList(ctx, s.DB, scanOne[string], `SELECT i.service || '=' || i.game_id FROM work_store_ids i JOIN works w ON w.id = i.work_id
			WHERE w.title = 'Fog Lamp Deluxe'`)), " ")
	}
	if got := ids(); got != "epic=5" {
		t.Errorf("store IDs %s", got)
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE works SET type = 'book' WHERE title = 'Fog Lamp Deluxe'`); err != nil {
		t.Fatal(err)
	}
	if got := ids(); got != "" {
		t.Errorf("a book's store IDs %s", got)
	}
}

func TestStoreToMatch(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	check(t, s.ConnectStore(ctx, u, "epic", "", "k"))
	games := []StoreOwned{{ID: "a", Name: "Saltpan", Bundled: true}, {ID: "b", Name: "  Moth\n Hotel "}, {ID: "c", Name: "Kite Season", IGDBID: 7003}, {ID: "d"}}
	save := func() { t.Helper(); check(t, s.SaveStoreGames(ctx, u, "epic", "k", games, storeAt)) }
	due := func(what string, at time.Time, want ...string) []StoreUnmatched {
		t.Helper()
		list := must[[]StoreUnmatched](t)(s.StoreToMatch(ctx, u, at, 10))
		var got []string
		for _, g := range list {
			got = append(got, g.Name)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: due %q, want %q", what, got, want)
		}
		if users := must[[]int64](t)(shared(s).StoreUsersToMatch(ctx, at, at)); (len(users) == 1) != (len(want) > 0) {
			t.Errorf("%s: users due %v", what, users)
		}
		return list
	}
	save()
	list := due("new", storeAt, "Moth Hotel", "Kite Season", "d", "Saltpan")
	if list[1].IGDBID != 7003 || list[0].IGDBID != 0 {
		t.Errorf("known games %+v", list)
	}
	if n := len(must[[]StoreUnmatched](t)(s.StoreToMatch(ctx, u, storeAt, 2))); n != 2 {
		t.Errorf("%d of at most 2", n)
	}
	matchAs(t, s, u, "epic", map[string]int64{"a": 0, "b": 7002, "c": 7003, "d": 0})
	check(t, s.SetStoreMatches(ctx, u, []StoreMatch{{Asked: asked(t, s, u, "epic", "c"), Game: 7003, CoverURL: "https://example.com/c.jpg"}}, storeAt))
	due("asked", storeAt)
	due("a month later", storeAt.Add(time.Second), "Moth Hotel", "d", "Saltpan")
	save()
	due("synced again", storeAt)

	// What IGDB doesn't know is asked about at once under another ID or
	// name, not what it does.
	games[0].IGDBUIDs, games[1].IGDBUIDs, games[3].Name = []string{"u1"}, []string{"u2"}, "Dune Post"
	save()
	if l := due("new IDs and a name", storeAt, "Dune Post", "Saltpan"); len(l[0].IGDBUIDs) != 0 || !slices.Equal(l[1].IGDBUIDs, []string{"u1"}) {
		t.Errorf("their IDs %+v", l)
	}
	matchAs(t, s, u, "epic", map[string]int64{"a": 7001, "d": 0})
	matchAs(t, s, u, "epic", map[string]int64{"a": 7009, "b": 0}) // found games stay
	games[2].IGDBID = 7033
	save()
	due("the connector knows better", storeAt, "Kite Season")
	got := map[string]int64{}
	for _, g := range must[[]StoreGame](t)(s.storeGames(ctx, u)) {
		got[g.GameID] = g.IGDBID
	}
	if got["a"] != 7001 || got["b"] != 7002 || got["c"] != 7033 || got["d"] != 0 {
		t.Errorf("games %v", got)
	}
}

// An answer about what a sync changed meanwhile isn't kept, and the game is
// still to be asked about.
func TestStoreMatchOutdated(t *testing.T) {
	t.Parallel()
	was := StoreOwned{ID: "a", Name: "Saltpan", IGDBUIDs: []string{"u1"}}
	for what, now := range map[string]StoreOwned{
		"another ID":   {ID: "a", Name: "Saltpan", IGDBUIDs: []string{"u2"}},
		"another name": {ID: "a", Name: "Salt Flats", IGDBUIDs: []string{"u1"}},
		"known":        {ID: "a", Name: "Saltpan", IGDBUIDs: []string{"u1"}, IGDBID: 7002},
	} {
		s := newStore(t)
		ctx := t.Context()
		u := user(t, s, "alex@example.com")
		check(t, s.ConnectStore(ctx, u, "epic", "", "k"))
		check(t, s.SaveStoreGames(ctx, u, "epic", "k", []StoreOwned{was}, storeAt))
		old := asked(t, s, u, "epic", "a")
		check(t, s.SaveStoreGames(ctx, u, "epic", "k", []StoreOwned{now}, storeAt))
		check(t, s.SetStoreMatches(ctx, u, []StoreMatch{{Asked: old, Game: 7001, CoverURL: "igdb-a"}}, storeAt))
		if got := must[[]StoreUnmatched](t)(s.StoreToMatch(ctx, u, storeAt, 10)); len(got) != 1 || got[0].IGDBID != now.IGDBID {
			t.Errorf("%s: %+v", what, got)
		}
	}
}

func TestStoreCovers(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, other := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	check(t, s.ConnectStore(ctx, u, "itch", "", "k"))
	games := []StoreOwned{{ID: "a", Name: "Saltpan", CoverURL: "store-a"}, {ID: "b", Name: "Moth Hotel", CoverURL: "store-b"}, {ID: "c", Name: "Kite", CoverURL: "store-c", Bundled: true}, {ID: "d", Name: "Dune"}}
	check(t, s.SaveStoreGames(ctx, u, "itch", "k", games, storeAt))
	a, b := rowOf(t, s, u, "itch", "a"), rowOf(t, s, u, "itch", "b")
	check(t, s.SetStoreMatches(ctx, u, []StoreMatch{{Asked: asked(t, s, u, "itch", "a"), Game: 7001, CoverURL: "igdb-a"}, {Asked: asked(t, s, u, "itch", "b")}}, storeAt))
	todo := func(want ...StoreCover) {
		t.Helper()
		if got := must[[]StoreCover](t)(s.StoreCoversToFetch(ctx, u)); !slices.Equal(got, want) {
			t.Errorf("to fetch %+v, want %+v", got, want)
		}
	}
	todo(StoreCover{ID: a, URL: "igdb-a"}, StoreCover{ID: b, URL: "store-b"})
	set := func(c StoreCover, file string) string {
		t.Helper()
		return must[string](t)(s.SetStoreCover(ctx, u, c, file))
	}
	set(StoreCover{ID: a, URL: "igdb-a"}, "a1.jpg")
	set(StoreCover{ID: b, URL: "store-b"}, "")
	todo()
	if !must[bool](t)(s.CoverVisible(ctx, u, "a1.jpg")) || must[bool](t)(s.CoverVisible(ctx, other, "a1.jpg")) {
		t.Error("the cover is the user's to see, and only theirs")
	}
	if _, err := s.SetStoreCover(ctx, u, StoreCover{ID: a, URL: "store-a"}, "a2.jpg"); !errors.Is(err, ErrStale) {
		t.Errorf("a cover from elsewhere: %v", err)
	}
	if _, err := s.SetStoreCover(ctx, other, StoreCover{ID: a, URL: "igdb-a"}, "a2.jpg"); !errors.Is(err, ErrNotFound) {
		t.Errorf("another user's game: %v", err)
	}
	// Asking IGDB again tries again what couldn't be had; a new cover
	// replaces the old, and no answer leaves it.
	check(t, s.SetStoreMatches(ctx, u, []StoreMatch{{Asked: asked(t, s, u, "itch", "a"), Game: 7001}, {Asked: asked(t, s, u, "itch", "b")}}, storeAt))
	todo(StoreCover{ID: b, URL: "store-b"})
	check(t, s.SetStoreMatches(ctx, u, []StoreMatch{{Asked: asked(t, s, u, "itch", "a"), Game: 7001, CoverURL: "igdb-a2"}}, storeAt))
	todo(StoreCover{ID: a, URL: "igdb-a2"}, StoreCover{ID: b, URL: "store-b"})
	if old := set(StoreCover{ID: a, URL: "igdb-a2"}, "a2.jpg"); old != "a1.jpg" {
		t.Errorf("replaced %q", old)
	}
	if old := set(StoreCover{ID: a, URL: "igdb-a2"}, "a2.jpg"); old != "" {
		t.Errorf("replaced itself: %q", old)
	}
}

func TestOncePerGame(t *testing.T) {
	t.Parallel()
	got := oncePerGame([]StoreOwned{{ID: "a", Bundled: true, Minutes: 5}, {ID: "b", Bundled: true}, {ID: ""}, {ID: "a", LastPlayed: storeAt, Minutes: 3}, {ID: "b", Bundled: true, Minutes: 9}})
	if len(got) != 2 || got[0].Bundled || got[0].Minutes != 5 || !got[0].LastPlayed.Equal(storeAt) || !got[1].Bundled || got[1].Minutes != 9 {
		t.Errorf("%+v", got)
	}
	if got := storeName(" a\x00b \xff " + strings.Repeat("é", 400)); len([]rune(got)) != maxStoreName {
		t.Errorf("a name of %d", len([]rune(got)))
	}
}

func TestUntrackedGames(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	days := func(n int) time.Time { return storeAt.AddDate(0, 0, -n) }
	check(t, s.SetSteamID(ctx, u, "76561190000000001"))
	steam := []SteamOwned{{AppID: 1, Name: "Fog Lamp", Minutes: 60, LastPlayed: days(9)}, {AppID: 2, Name: "Fog Lamp Classic", Minutes: 600, LastPlayed: days(3)},
		{AppID: 3, Name: "Dune Post"}, {AppID: 4, Name: "Kite"}}
	check(t, s.SaveSteamGames(ctx, u, steam, storeAt))
	check(t, s.SetSteamMatches(ctx, u, []int64{1, 2, 3, 4}, map[int64]SteamMatch{1: {Game: 7001}, 2: {Game: 7001}}, storeAt))
	is := func(what, service, want string) {
		t.Helper()
		if got := libraryText(t, s, u, service); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", what, got, want)
		}
	}
	// Steam alone: a game per app, as SteamInbox has them.
	is("Steam alone", "", "Fog Lamp Classic steam 600 played\nFog Lamp steam 60 played\nDune Post steam 0 unplayed\nKite steam 0 unplayed")

	check(t, s.ConnectStore(ctx, u, "gog", "", "g"))
	check(t, s.ConnectStore(ctx, u, "itch", "", "i"))
	gog := []StoreOwned{{ID: "g1", Name: "Fog Lamp GOTY", Minutes: 700, LastPlayed: days(5)}, {ID: "g2", Name: "DUNE Post™", Minutes: 30}, {ID: "g3", Name: "Lighthouse"}}
	check(t, s.SaveStoreGames(ctx, u, "gog", "g", gog, storeAt))
	check(t, s.SaveStoreGames(ctx, u, "itch", "i", []StoreOwned{{ID: "i1", Name: "Lighthouse"}, {ID: "i2", Name: "Lighthouse"}, {ID: "i3", Name: "Only Bundled", Bundled: true},
		{ID: "i4", Name: "Kite", Bundled: true}, {ID: "i5", Name: "???"}, {ID: "i6", Name: "!!"}}, storeAt))
	matchAs(t, s, u, "gog", map[string]int64{"g1": 7001, "g2": 0, "g3": 0})
	is("everywhere", "", "Fog Lamp GOTY steam+gog 1300 played\nFog Lamp steam 60 played\nDUNE Post™ steam+gog 30 played\n!! itch 0 unplayed\n??? itch 0 unplayed\nKite steam+itch 0 unplayed\nLighthouse gog+itch 0 unplayed\nLighthouse itch 0 unplayed")
	is("on GOG", "gog", "Fog Lamp GOTY steam+gog 1300 played\nDUNE Post™ steam+gog 30 played\nLighthouse gog+itch 0 unplayed")
	is("on itch.io", "itch", "!! itch 0 unplayed\n??? itch 0 unplayed\nLighthouse gog+itch 0 unplayed\nLighthouse itch 0 unplayed")

	game := func(id, app int64) UntrackedGame {
		t.Helper()
		return must[UntrackedGame](t)(s.UntrackedGame(ctx, u, id, app))
	}
	g := game(rowOf(t, s, u, "gog", "g1"), 0)
	if g.AppID != 2 || g.IGDBID != 7001 || !g.Matched || !g.LastPlayed.Equal(days(3)) || g.Copies[0].Service != "gog" ||
		g.Play() != (StorePlay{Service: "gog", Hours: 11.67, LastPlayed: days(5)}) {
		t.Errorf("a game on two stores: %+v, play %+v", g, g.Play())
	}
	if ids := g.ExternalIDs(); len(ids) != 2 || ids["gog"] != "g1" || ids["steam"] != "2" {
		t.Errorf("store IDs %v", ids)
	}
	if g := game(0, 4); g.Play() != (StorePlay{}) || g.ID != rowOf(t, s, u, "itch", "i4") {
		t.Errorf("unplayed on two stores: %+v, play %+v", g, g.Play())
	}
	if g := game(0, 1); g.Play() != (StorePlay{Service: "steam", Hours: 1, LastPlayed: days(9)}) {
		t.Errorf("play %+v", g.Play())
	}
	if g := game(rowOf(t, s, u, "itch", "i5"), 0); g.Play().Service != "itch" || g.Matched {
		t.Errorf("on one store, unplayed: %+v", g)
	}

	counts := must[map[string]StoreCounts](t)(s.StoreCounts(ctx, u))
	if counts["steam"] != (StoreCounts{Games: 4, Untracked: 4}) || counts["gog"] != (StoreCounts{Games: 3, Untracked: 3}) || counts["itch"] != (StoreCounts{Games: 4, Untracked: 4, Bundled: 2}) {
		t.Errorf("counts %+v", counts)
	}
	if w := must[Waiting](t)(s.Waiting(ctx, u, fuzzy.DayOf(storeAt), time.UTC)); w.Inbox != 3 {
		t.Errorf("waiting %d", w.Inbox)
	}

	// Ignored everywhere, a copy that turns up later too, one after the
	// first left included.
	dune := rowOf(t, s, u, "gog", "g2")
	check(t, s.SetUntrackedIgnored(ctx, u, 0, 3, true))
	if g := game(dune, 0); !g.Ignored || g.Show() != SteamIgnored {
		t.Errorf("the GOG copy isn't ignored: %+v", g)
	}
	if g := must[SteamGame](t)(s.SteamGame(ctx, u, 3)); !g.Ignored {
		t.Error("the Steam copy isn't ignored")
	}
	must[string](t)(s.DisconnectStore(ctx, u, "gog"))
	check(t, s.SaveSteamGames(ctx, u, steam[:2], storeAt.Add(time.Hour)))
	check(t, s.SaveStoreGames(ctx, u, "itch", "i", []StoreOwned{{ID: "i7", Name: "Dune Post"}}, storeAt.Add(time.Hour)))
	is("a copy that came later", "itch", "Dune Post itch 0 ignored")
	if c := must[map[string]StoreCounts](t)(s.StoreCounts(ctx, u)); c["itch"] != (StoreCounts{Games: 1, Ignored: 1}) || c["gog"] != (StoreCounts{}) {
		t.Errorf("counts %+v", c)
	}
	if _, err := s.UntrackedGame(ctx, u, dune, 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("a game no longer owned: %v", err)
	}
	check(t, s.SetUntrackedIgnored(ctx, u, rowOf(t, s, u, "itch", "i7"), 0, false))
	is("brought back", "itch", "Dune Post itch 0 unplayed")
	check(t, s.ConnectStore(ctx, u, "gog", "", "g"))
	check(t, s.SaveStoreGames(ctx, u, "gog", "g", gog, storeAt.Add(2*time.Hour)))
	is("on GOG again", "gog", "Fog Lamp GOTY steam+gog 1300 played\nDUNE Post™ gog+itch 30 played\nLighthouse gog 0 unplayed")

	// Tracked by one of its stores' IDs, it's gone from the list, and
	// still found.
	entry := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Dune Post", ExternalIDs: game(dune, 0).ExternalIDs()}))
	is("tracked", "itch", "")
	if g := game(dune, 0); g.EntryID != entry || g.Name != "DUNE Post™" || g.ID != dune {
		t.Errorf("tracked %+v", g)
	}
	if c := must[map[string]StoreCounts](t)(s.StoreCounts(ctx, u)); c["itch"].Tracked != 1 || c["gog"] != (StoreCounts{Games: 3, Tracked: 1, Untracked: 2}) {
		t.Errorf("counts %+v", c)
	}
	other := user(t, s, "robin@example.com")
	if _, err := s.UntrackedGame(ctx, other, dune, 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("another user's game: %v", err)
	}
	if err := s.SetUntrackedIgnored(ctx, other, dune, 0, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("another user ignoring it: %v", err)
	}
	// Without a Steam ID its games are left out, as in the inbox.
	check(t, s.SetSteamID(ctx, u, ""))
	is("without Steam", "", "Fog Lamp GOTY gog 700 played\nLighthouse gog 0 unplayed")
}

// Which of several copies counts, where IGDB has them all as one game.
func TestUntrackedCopies(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	day := func(n int) time.Time { return storeAt.AddDate(0, 0, -n) }
	check(t, s.SetSteamID(ctx, u, "76561190000000001"))
	steam := func(at time.Time, apps ...SteamOwned) {
		t.Helper()
		check(t, s.SaveSteamGames(ctx, u, apps, at))
		found := map[int64]SteamMatch{}
		var ids []int64
		for _, a := range apps {
			found[a.AppID], ids = SteamMatch{Game: 7001}, append(ids, a.AppID)
		}
		check(t, s.SetSteamMatches(ctx, u, ids, found, at))
	}
	is := func(what, want string) {
		t.Helper()
		if got := libraryText(t, s, u, ""); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", what, got, want)
		}
	}
	steam(storeAt, SteamOwned{AppID: 1, Name: "Fog Lamp", Minutes: 60, LastPlayed: day(9)}, SteamOwned{AppID: 2, Name: "Fog Lamp Classic", Minutes: 60, LastPlayed: day(3)})
	check(t, s.ConnectStore(ctx, u, "gog", "", "g"))
	gog := []StoreOwned{{ID: "g1", Name: "Fog Lamp Gold", Minutes: 100, IGDBID: 7001, LastPlayed: day(20)}, {ID: "g2", Name: "Fog Lamp Demo", Minutes: 20, IGDBID: 7001}}
	check(t, s.SaveStoreGames(ctx, u, "gog", "g", gog, storeAt))
	is("of two apps as played, the last played", "Fog Lamp Gold steam+gog 180 played\nFog Lamp steam 60 played")
	g := must[UntrackedGame](t)(s.UntrackedGame(ctx, u, 0, 2))
	if g.AppID != 2 || len(g.Copies) != 3 || g.Play() != (StorePlay{Service: "gog", Hours: 2, LastPlayed: day(20)}) {
		t.Errorf("asked for by the first app: %+v, play %+v", g, g.Play())
	}

	// An ignored app that left the account takes no copy from one that's
	// still there, and ignores it when alone.
	check(t, s.SaveStoreGames(ctx, u, "gog", "g", nil, storeAt))
	check(t, s.SetSteamIgnored(ctx, u, 1, true))
	steam(storeAt.Add(time.Hour), SteamOwned{AppID: 3, Name: "Fog Lamp Remake"})
	is("an app that left", "Fog Lamp Remake steam 0 unplayed")
	check(t, s.SaveStoreGames(ctx, u, "gog", "g", gog[:1], storeAt))
	is("beside one still there", "Fog Lamp Gold steam+gog 100 played")
	check(t, s.SaveSteamGames(ctx, u, []SteamOwned{{AppID: 4, Name: "Kite"}}, storeAt.Add(2*time.Hour)))
	is("alone", "Fog Lamp Gold gog 100 ignored\nKite steam 0 unplayed")
	for _, g := range must[[]UntrackedGame](t)(s.UntrackedGames(ctx, u, "")) {
		if f := must[UntrackedGame](t)(s.UntrackedGame(ctx, u, g.ID, g.AppID)); f.Name != g.Name {
			t.Errorf("%s is found as %s", g.Name, f.Name)
		}
		if g.Ignored {
			check(t, s.SetUntrackedIgnored(ctx, u, g.ID, g.AppID, false))
		}
	}
	is("brought back", "Fog Lamp Gold gog 100 played\nKite steam 0 unplayed")
	check(t, s.SetSteamID(ctx, u, ""))
	is("without Steam", "Fog Lamp Gold gog 100 played")

	// Two copies of a tracked game are one game tracked.
	check(t, s.SaveStoreGames(ctx, u, "gog", "g", gog, storeAt))
	must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Fog Lamp", ExternalIDs: map[string]any{"igdb": 7001}}))
	if c := must[map[string]StoreCounts](t)(s.StoreCounts(ctx, u)); c["gog"] != (StoreCounts{Games: 1, Tracked: 1}) {
		t.Errorf("counts %+v", c)
	}
}

// A game ignored on Steam stays ignored on another store while Steam is
// disconnected or another account's, and brought back there, it stays so.
func TestUntrackedSteamAway(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	const first, other = "76561190000000001", "76561190000000002"
	steam := func(at time.Time) {
		t.Helper()
		// Steam says when Moth was played, and 0 minutes: a bad answer, still a game owned.
		check(t, s.SaveSteamGames(ctx, u, []SteamOwned{{AppID: 1, Name: "Kite"}, {AppID: 2, Name: "Moth", LastPlayed: storeAt.AddDate(0, 0, -3)}}, at))
	}
	is := func(what, want string) {
		t.Helper()
		if got := libraryText(t, s, u, ""); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", what, got, want)
		}
	}
	check(t, s.SetSteamID(ctx, u, first))
	steam(storeAt)
	is("on Steam", "Moth steam 0 unplayed\nKite steam 0 unplayed")
	check(t, s.SetSteamIgnored(ctx, u, 1, true))
	check(t, s.ConnectStore(ctx, u, "gog", "", "g"))
	check(t, s.SaveStoreGames(ctx, u, "gog", "g", []StoreOwned{{ID: "g1", Name: "Kite"}}, storeAt))
	is("on both", "Moth steam 0 unplayed\nKite steam+gog 0 ignored")
	check(t, s.SetSteamID(ctx, u, ""))
	is("disconnected", "Kite gog 0 ignored")
	check(t, s.SetSteamID(ctx, u, other))
	is("another account, not read yet", "Kite gog 0 ignored")
	check(t, s.SetSteamID(ctx, u, ""))
	check(t, s.SetUntrackedIgnored(ctx, u, rowOf(t, s, u, "gog", "g1"), 0, false))
	is("brought back", "Kite gog 0 unplayed")
	check(t, s.SetSteamID(ctx, u, first))
	steam(storeAt.Add(time.Hour))
	is("connected again", "Moth steam 0 unplayed\nKite steam+gog 0 unplayed")

	// Two apps of one game, both ignored, are brought back at once; one in
	// the library hides nothing.
	check(t, s.SetSteamMatches(ctx, u, []int64{1, 2}, map[int64]SteamMatch{1: {Game: 7001}, 2: {Game: 7001}}, storeAt))
	check(t, s.SaveStoreGames(ctx, u, "gog", "g", []StoreOwned{{ID: "g1", Name: "Kite", IGDBID: 7001}, {ID: "g2", Name: "Fern"}}, storeAt))
	check(t, s.SetSteamIgnored(ctx, u, 1, true))
	check(t, s.SetSteamIgnored(ctx, u, 2, true))
	check(t, s.SaveSteamGames(ctx, u, []SteamOwned{{AppID: 3, Name: "Fern"}}, storeAt.Add(2*time.Hour)))
	check(t, s.SetSteamIgnored(ctx, u, 3, true))
	must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Fern", ExternalIDs: map[string]any{"steam": 3}}))
	check(t, s.SetSteamID(ctx, u, ""))
	is("two apps ignored, one tracked", "Fern gog 0 unplayed\nKite gog 0 ignored")
	check(t, s.SetUntrackedIgnored(ctx, u, rowOf(t, s, u, "gog", "g1"), 0, false))
	is("both brought back", "Fern gog 0 unplayed\nKite gog 0 unplayed")
}

// A large library is read by its indexes, without statistics.
func TestStoreGamesPlan(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	for _, q := range []string{`SELECT DISTINCT service FROM v_owned WHERE user_id = 1`, `SELECT service FROM v_owned WHERE user_id = 1 AND entry_id IN (1, 2)`,
		`SELECT entry_id, service, game_id FROM v_store_games WHERE user_id = 1`} {
		rows := must[[]string](t)(queryList(t.Context(), s.DB, func(r scanner) (string, error) {
			var id, parent, x int
			var detail string
			return detail, r.Scan(&id, &parent, &x, &detail)
		}, `EXPLAIN QUERY PLAN `+q))
		for _, d := range rows {
			if d == "SCAN g" || d == "SCAN i" || d == "SCAN si" || d == "SCAN w" || d == "SCAN sw" || strings.HasPrefix(d, "SEARCH g ") && !strings.Contains(d, "igdb_id=?") && !strings.Contains(d, "game_id=?") &&
				!strings.Contains(d, "app_id=?") {
				t.Errorf("%s reads a table whole (%s):\n%s", q, d, strings.Join(rows, "\n"))
			}
		}
	}
}

func BenchmarkUntrackedGames(b *testing.B) {
	s, u := storeLibrary(b, 2000)
	for b.Loop() {
		if _, err := s.StoreCounts(b.Context(), u); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkOwnedServices(b *testing.B) {
	s, u := storeLibrary(b, 2000)
	for b.Loop() {
		if _, err := s.OwnedServices(b.Context(), u); err != nil {
			b.Fatal(err)
		}
	}
}

// storeLibrary is a user with n games on each of two stores: a quarter
// tracked by IGDB game, and some by the store's ID.
func storeLibrary(b *testing.B, n int) (*Store, int64) {
	b.Helper()
	s := &Store{DB: dbtest.Migrated(b)}
	ctx := b.Context()
	u, err := shared(s).EnsureUser(ctx, "alex@example.com", "")
	if err != nil {
		b.Fatal(err)
	}
	for _, q := range []string{
		`WITH n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?2) INSERT INTO works (type, title, external_ids, is_custom)
			SELECT 'game', 'Game ' || i, iif(i % 8 = 0, json_object('gog', 'gog' || i), json_object('igdb', i)), i % 8 = 0 FROM n WHERE i % 4 = 0 AND ?1`,
		`INSERT INTO library_entries (user_id, work_id) SELECT ?1, id FROM works WHERE ?2`,
		`WITH n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?2) INSERT INTO store_games (user_id, service, game_id, name, igdb_id)
			SELECT ?1, v.value, v.value || i, 'Game ' || i, iif(i % 3 = 0, NULL, i) FROM n, json_each('["gog", "itch"]') v`,
	} {
		if _, err := s.DB.ExecContext(ctx, q, u.ID, n); err != nil {
			b.Fatal(err)
		}
	}
	return s, u.ID
}

func TestPlayAddsUpAStoresCopies(t *testing.T) {
	g := UntrackedGame{Minutes: 220, Services: []string{"gog", "steam"}, Copies: []StoreGame{
		{Service: "gog", Minutes: 100}, {Service: "steam", Minutes: 60}, {Service: "steam", Minutes: 60, LastPlayed: storeAt}}}
	if p := g.Play(); p != (StorePlay{Service: "steam", Hours: 2, LastPlayed: storeAt}) {
		t.Errorf("play %+v", p)
	}
	g.Copies = g.Copies[:2]
	g.Copies[1].Minutes = 100
	if p := g.Play(); p.Service != "gog" {
		t.Errorf("as much on both: %+v", p)
	}
}

// A custom game made of a store's stays owned there once it's matched to a
// work the catalog already has.
func TestRematchKeepsStoreGame(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, other := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	for _, id := range []int64{u, other} {
		check(t, s.ConnectStore(ctx, id, "gog", "", "k"))
		check(t, s.SaveStoreGames(ctx, id, "gog", "k", []StoreOwned{{ID: "g1", Name: "Fog Lamp GOTY"}}, storeAt))
	}
	matchAs(t, s, u, "gog", map[string]int64{"g1": 0})
	lamp := CatalogWork{Type: "game", Title: "Fog Lamp", Source: "igdb", ExternalIDs: map[string]any{"igdb": 7001}}
	must[Added](t)(s.AddFromCatalog(ctx, other, lamp, false))
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Fog Lamp GOTY", ExternalIDs: map[string]any{"gog": "g1"}}))
	must[Rematched](t)(s.RematchEntry(ctx, u, e, lamp))
	if g := asked(t, s, u, "gog", "g1"); g.IGDBID != 7001 {
		t.Errorf("GOG's game is IGDB's %d", g.IGDBID)
	}
	if g := asked(t, s, other, "gog", "g1"); g.IGDBID != 0 {
		t.Errorf("another user's is IGDB's %d", g.IGDBID)
	}
	if l := libraryText(t, s, u, ""); l != "" {
		t.Errorf("untracked again: %s", l)
	}
	if o := must[map[int64][]Owned](t)(s.OwnedOf(ctx, u, []int64{e})); len(o[e]) != 1 || o[e][0].Service != "gog" {
		t.Errorf("owned %+v", o)
	}
}

// Moving an entry off a wrong match takes the store's game along, and
// undoing that takes it back; syncs leave it there.
func TestRematchMovesStoreGame(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, other := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	for _, id := range []int64{u, other} {
		check(t, s.ConnectStore(ctx, id, "gog", "", "k"))
		check(t, s.SaveStoreGames(ctx, id, "gog", "k", []StoreOwned{{ID: "g1", Name: "Fog Lamp GOTY"}}, storeAt))
		matchAs(t, s, id, "gog", map[string]int64{"g1": 7001})
	}
	game := func(id int, title string) CatalogWork {
		return CatalogWork{Type: "game", Title: title, Source: "igdb", ExternalIDs: map[string]any{"igdb": id}}
	}
	e := must[Added](t)(s.AddFromCatalog(ctx, u, game(7001, "Fog Lamp"), false)).EntryID
	is := func(what string, entry, igdb int64) {
		t.Helper()
		check(t, s.SaveStoreGames(ctx, u, "gog", "k", []StoreOwned{{ID: "g1", Name: "Fog Lamp GOTY", IGDBID: 7001}}, storeAt)) // the store's word for it
		if g := asked(t, s, u, "gog", "g1"); g.IGDBID != igdb {
			t.Errorf("%s: GOG's game is IGDB's %d, want %d", what, g.IGDBID, igdb)
		}
		if got := ownedText(t, s, u, entry); got != "gog s" {
			t.Errorf("%s: owned on %q", what, got)
		}
		if l := libraryText(t, s, u, ""); l != "" {
			t.Errorf("%s: untracked: %s", what, l)
		}
	}
	is("matched wrongly", e, 7001)
	from := must[int64](t)(s.LastChange(ctx, u, e))
	must[Rematched](t)(s.RematchEntry(ctx, u, e, game(7002, "Fog Lantern")))
	is("rematched", e, 7002)
	if g := asked(t, s, other, "gog", "g1"); g.IGDBID != 7001 {
		t.Errorf("another user's is IGDB's %d", g.IGDBID)
	}
	check(t, s.UndoChanges(ctx, u, e, from+1, must[int64](t)(s.LastChange(ctx, u, e))))
	is("undone", e, 7001)

	has := must[Added](t)(s.AddFromCatalog(ctx, u, game(7003, "Fog Light"), false)).EntryID
	must[Rematched](t)(s.RematchEntry(ctx, u, e, game(7003, "Fog Light")))
	is("merged", has, 7003)
}

// A corrected copy stays with its entry when the work it left, which
// names it, comes back to the library.
func TestRematchOutranksStoreIDs(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	check(t, s.ConnectStore(ctx, u, "gog", "", "k"))
	check(t, s.SaveStoreGames(ctx, u, "gog", "k", []StoreOwned{{ID: "g1", Name: "Fog Lamp GOTY"}}, storeAt))
	wrong := CatalogWork{Type: "game", Title: "Fog Lamp", Source: "igdb", ExternalIDs: map[string]any{"igdb": 7001}}
	right := CatalogWork{Type: "game", Title: "Fog Lantern", Source: "igdb", ExternalIDs: map[string]any{"igdb": 7002}}
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Fog Lamp GOTY", ExternalIDs: map[string]any{"gog": "g1"}}))
	must[Rematched](t)(s.RematchEntry(ctx, u, e, wrong))
	must[Rematched](t)(s.RematchEntry(ctx, u, e, right))
	back := must[Added](t)(s.AddFromCatalog(ctx, u, wrong, false))
	if back.Created {
		t.Fatal("not the work that names it")
	}
	if on, off := ownedText(t, s, u, e), ownedText(t, s, u, back.EntryID); on != "gog s" || off != "" {
		t.Errorf("owned on %q, and the one it left on %q", on, off)
	}
}

// Entries that merge own what either did, though one said it wasn't there.
func TestMergeKeepsStoreOwned(t *testing.T) {
	t.Parallel()
	game := func(id int) CatalogWork {
		return CatalogWork{Type: "game", Title: "Fog Lamp", Source: "igdb", ExternalIDs: map[string]any{"igdb": id}}
	}
	for name, add := range map[string]func(t *testing.T, s *Store, u int64) int64{
		"a provider's work": func(t *testing.T, s *Store, u int64) int64 {
			return must[Added](t)(s.AddFromCatalog(t.Context(), u, game(7001), false)).EntryID
		},
		"a custom work": func(t *testing.T, s *Store, u int64) int64 {
			return must[int64](t)(s.AddEntry(t.Context(), u, NewEntry{Type: "game", Title: "Fog Lamp GOTY", ExternalIDs: map[string]any{"gog": "g1"}}))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStore(t)
			ctx := t.Context()
			u := user(t, s, "alex@example.com")
			check(t, s.ImportStoreGames(ctx, u, "gog", []StoreOwned{{ID: "g1", Name: "Fog Lamp GOTY", IGDBID: 7001}, {ID: "g2", Name: "Fog Lantern", IGDBID: 7002}}, storeAt))
			has := must[Added](t)(s.AddFromCatalog(ctx, u, game(7002), false)).EntryID
			check(t, s.SetOwned(ctx, u, has, OwnedEdit{Remove: []string{"gog"}}))
			if on := ownedText(t, s, u, has); on != "" {
				t.Fatalf("unticked, but owned on %q", on)
			}
			must[Rematched](t)(s.RematchEntry(ctx, u, add(t, s, u), game(7002)))
			if on := ownedText(t, s, u, has); on != "gog" {
				t.Errorf("merged, owned on %q", on)
			}
		})
	}
}

// A copy that left the account follows its entry too, there and back.
func TestRematchMovesGoneStoreGame(t *testing.T) {
	t.Parallel()
	game := func(id int) CatalogWork {
		return CatalogWork{Type: "game", Title: "Fog Lamp", Source: "igdb", ExternalIDs: map[string]any{"igdb": id}}
	}
	for name, custom := range map[string]bool{"by its IGDB game": false, "by the work's store ID": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStore(t)
			ctx := t.Context()
			u, other := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
			listed := func(u int64, there bool) {
				t.Helper()
				list := []StoreOwned{{ID: "g2", Name: "Kite Season"}}
				if there {
					list = append(list, StoreOwned{ID: "g1", Name: "Fog Lamp GOTY"})
				}
				check(t, s.SaveStoreGames(ctx, u, "gog", "k", list, storeAt))
			}
			for _, id := range []int64{u, other} {
				check(t, s.ConnectStore(ctx, id, "gog", "", "k"))
				listed(id, true)
				if !custom {
					matchAs(t, s, id, "gog", map[string]int64{"g1": 7001})
				}
			}
			theirs := asked(t, s, other, "gog", "g1").IGDBID
			var e int64
			if custom {
				e = must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Fog Lamp GOTY", ExternalIDs: map[string]any{"gog": "g1"}}))
				must[Rematched](t)(s.RematchEntry(ctx, u, e, game(7001)))
			} else {
				e = must[Added](t)(s.AddFromCatalog(ctx, u, game(7001), false)).EntryID
			}
			is := func(what string, igdb int64) {
				t.Helper()
				if g := asked(t, s, u, "gog", "g1"); g.IGDBID != igdb {
					t.Errorf("%s: IGDB's %d, want %d", what, g.IGDBID, igdb)
				}
				if g := asked(t, s, other, "gog", "g1"); g.IGDBID != theirs {
					t.Errorf("%s: another user's is IGDB's %d, want %d", what, g.IGDBID, theirs)
				}
			}
			from, was := must[int64](t)(s.LastChange(ctx, u, e)), asked(t, s, u, "gog", "g1").IGDBID
			listed(u, false)
			listed(other, false)
			must[Rematched](t)(s.RematchEntry(ctx, u, e, game(7002)))
			is("rematched", 7002)
			check(t, s.UndoChanges(ctx, u, e, from+1, must[int64](t)(s.LastChange(ctx, u, e))))
			is("undone", was)
			listed(u, true)
			if on := ownedText(t, s, u, e); on != "gog s" {
				t.Errorf("back, owned on %q", on)
			}

			// Leaving between the two is the same.
			from = must[int64](t)(s.LastChange(ctx, u, e))
			must[Rematched](t)(s.RematchEntry(ctx, u, e, game(7002)))
			listed(u, false)
			listed(other, false)
			check(t, s.UndoChanges(ctx, u, e, from+1, must[int64](t)(s.LastChange(ctx, u, e))))
			is("left, undone", was)
			listed(u, true)
			if on := ownedText(t, s, u, e); on != "gog s" {
				t.Errorf("left and back, owned on %q", on)
			}
			if g := asked(t, s, u, "gog", "g2"); g.IGDBID != 0 {
				t.Errorf("another game is IGDB's %d", g.IGDBID)
			}
		})
	}
}

// A copy that left the account and is another entry's by its store ID
// stays that one's.
func TestRematchLeavesGoneStoreGameWithItsEntry(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	game := func(id int) CatalogWork {
		return CatalogWork{Type: "game", Title: "Fog Lamp", Source: "igdb", ExternalIDs: map[string]any{"igdb": id}}
	}
	list := []StoreOwned{{ID: "g1", Name: "Fog Lamp"}}
	check(t, s.ConnectStore(ctx, u, "gog", "", "k"))
	check(t, s.SaveStoreGames(ctx, u, "gog", "k", list, storeAt))
	matchAs(t, s, u, "gog", map[string]int64{"g1": 7001})
	a := must[Added](t)(s.AddFromCatalog(ctx, u, game(7001), false)).EntryID
	b := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Fog Lamp GOTY", ExternalIDs: map[string]any{"gog": "g1"}}))
	check(t, s.SaveStoreGames(ctx, u, "gog", "k", nil, storeAt))
	must[Rematched](t)(s.RematchEntry(ctx, u, a, game(7003)))
	check(t, s.SaveStoreGames(ctx, u, "gog", "k", list, storeAt))
	if on, other := ownedText(t, s, u, b), ownedText(t, s, u, a); on != "gog s" || other != "" {
		t.Errorf("the one naming it is owned on %q, the one moved on %q", on, other)
	}
}

// Undoing a correction leaves alone the copy that was the other game's all
// along.
func TestUndoneRematchLeavesTheOtherGame(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	game := func(id int) CatalogWork {
		return CatalogWork{Type: "game", Title: "Fog Lamp", Source: "igdb", ExternalIDs: map[string]any{"igdb": id}}
	}
	for i, gone := range []bool{false, true} {
		u := user(t, s, []string{"alex@example.com", "robin@example.com"}[i])
		moved := StoreOwned{ID: "g1", Name: "Fog Lamp"}
		check(t, s.ConnectStore(ctx, u, "gog", "", "k"))
		check(t, s.SaveStoreGames(ctx, u, "gog", "k", []StoreOwned{moved, {ID: "g3", Name: "Fog Lamp II"}}, storeAt))
		matchAs(t, s, u, "gog", map[string]int64{"g1": 7001, "g3": 7002})
		if gone {
			check(t, s.SaveStoreGames(ctx, u, "gog", "k", []StoreOwned{moved}, storeAt))
		}
		e := must[Added](t)(s.AddFromCatalog(ctx, u, game(7001), false)).EntryID
		from := must[int64](t)(s.LastChange(ctx, u, e))
		must[Rematched](t)(s.RematchEntry(ctx, u, e, game(7002)))
		check(t, s.UndoChanges(ctx, u, e, from+1, must[int64](t)(s.LastChange(ctx, u, e))))
		if g1, g3 := asked(t, s, u, "gog", "g1").IGDBID, asked(t, s, u, "gog", "g3").IGDBID; g1 != 7001 || g3 != 7002 {
			t.Errorf("gone %v: the one moved is IGDB's %d, the other %d", gone, g1, g3)
		}
	}
}

// Each correction undone puts back the copies it moved, as they were, and
// undoing the undo moves them again.
func TestUndoneRematchesPutStoreGamesBack(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	game := func(ids map[string]any) CatalogWork {
		return CatalogWork{Type: "game", Title: "Fog Lamp", Source: "igdb", ExternalIDs: ids}
	}
	check(t, s.ConnectStore(ctx, u, "gog", "", "k"))
	check(t, s.SaveStoreGames(ctx, u, "gog", "k", []StoreOwned{{ID: "g1", Name: "Fog Lamp"}, {ID: "g2", Name: "Fog Lamp II"}, {ID: "g3", Name: "Kite"}}, storeAt))
	matchAs(t, s, u, "gog", map[string]int64{"g1": 7001, "g2": 7002})
	state := func() string {
		return strings.Join(must[[]string](t)(queryList(ctx, s.DB, scanOne[string],
			`SELECT game_id || '=' || coalesce(igdb_id, '-') || iif(igdb_picked, '!', '') FROM store_games ORDER BY 1`)), " ")
	}
	last := func(e int64) (id int64) { // the entry's own, not one of its new work's
		t.Helper()
		check(t, s.DB.QueryRowContext(ctx, `SELECT max(id) FROM change_log WHERE table_name = 'library_entries' AND row_id = ?`, e).Scan(&id))
		return id
	}
	undo := func(e, change int64) {
		t.Helper()
		check(t, s.UndoChanges(ctx, u, e, change, change))
	}
	is := func(what, want string) {
		t.Helper()
		if got := state(); got != want {
			t.Errorf("%s: %s, want %s", what, got, want)
		}
	}
	const before = "g1=7001 g2=7002 g3=-"
	is("at first", before)
	e := must[Added](t)(s.AddFromCatalog(ctx, u, game(map[string]any{"igdb": 7001}), false)).EntryID
	must[Rematched](t)(s.RematchEntry(ctx, u, e, game(map[string]any{"igdb": 7002})))
	first := last(e)
	is("corrected", "g1=7002! g2=7002 g3=-")
	must[Rematched](t)(s.RematchEntry(ctx, u, e, game(map[string]any{"igdb": 7003})))
	is("corrected again", "g1=7003! g2=7003! g3=-")
	covers := func(id string) (n int) {
		t.Helper()
		check(t, s.DB.QueryRowContext(ctx, `SELECT count(igdb_cover) FROM store_games WHERE game_id = ?`, id).Scan(&n))
		return n
	}
	must[any](t)(s.DB.ExecContext(ctx, `UPDATE store_games SET igdb_cover = 'of 7003' WHERE game_id = 'g1'`))
	undo(e, last(e))
	is("undone", "g1=7002! g2=7002 g3=-")
	if covers("g1") != 0 {
		t.Error("g1 keeps the other game's cover")
	}
	undo(e, last(e))
	is("redone", "g1=7003! g2=7003! g3=-")
	undo(e, last(e))
	undo(e, first)
	is("both undone", before)

	// A work IGDB hasn't, as an import can bring, owns its copy by the
	// store's ID alone.
	var kite int64
	check(t, s.DB.QueryRowContext(ctx, `INSERT INTO works (type, title, external_ids) VALUES ('game', 'Kite', '{"steam":99,"gog":"g3"}') RETURNING id`).Scan(&kite))
	check(t, s.DB.QueryRowContext(ctx, `INSERT INTO library_entries (user_id, work_id) VALUES (?, ?) RETURNING id`, u, kite).Scan(&kite))
	must[Rematched](t)(s.RematchEntry(ctx, u, kite, game(map[string]any{"igdb": 7004})))
	is("the import corrected", "g1=7001 g2=7002 g3=7004!")
	undo(kite, last(kite))
	is("the import undone", before)
	var asks int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM store_games WHERE matched_at IS NULL AND game_id = 'g3'`).Scan(&asks))
	if asks != 1 {
		t.Error("IGDB isn't asked for the import's again")
	}
	if on := ownedText(t, s, u, kite); on != "gog s" {
		t.Errorf("the import is owned on %q", on)
	}

	// Matched in between, it has another game than the change left it.
	matchAs(t, s, u, "gog", map[string]int64{"g3": 7005})
	undo(kite, last(kite))
	is("the import redone late", "g1=7001 g2=7002 g3=7005")

	// Its game was right already: the correction only made it the user's pick.
	check(t, s.SaveStoreGames(ctx, u, "gog", "k", []StoreOwned{{ID: "g4", Name: "Tin Boat"}}, storeAt))
	matchAs(t, s, u, "gog", map[string]int64{"g4": 7006})
	boat := must[Added](t)(s.AddFromCatalog(ctx, u, game(map[string]any{"igdb": 7008, "gog": "g4"}), false)).EntryID
	must[Rematched](t)(s.RematchEntry(ctx, u, boat, game(map[string]any{"igdb": 7006, "gog": "g4"})))
	is("made the pick", "g1=7001 g2=7002 g3=7005 g4=7006!")
	must[any](t)(s.DB.ExecContext(ctx, `UPDATE store_games SET igdb_cover = 'of 7006' WHERE game_id = 'g4'`))
	undo(boat, last(boat))
	is("no longer the pick", "g1=7001 g2=7002 g3=7005 g4=7006")
	if covers("g4") != 1 {
		t.Error("g4 lost its cover")
	}
	undo(boat, last(boat))
	is("the pick again", "g1=7001 g2=7002 g3=7005 g4=7006!")
}

// Undoing a correction on a game in the Trash takes its copy back, unless
// another entry has it by now.
func TestUndoneRematchInTheTrash(t *testing.T) {
	t.Parallel()
	for name, taken := range map[string]bool{"still its own": false, "another entry's": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStore(t)
			ctx := t.Context()
			u := user(t, s, "alex@example.com")
			game := func(id int) CatalogWork {
				return CatalogWork{Type: "game", Title: "Fog Lamp", Source: "igdb", ExternalIDs: map[string]any{"igdb": id}}
			}
			check(t, s.ConnectStore(ctx, u, "gog", "", "k"))
			check(t, s.SaveStoreGames(ctx, u, "gog", "k", []StoreOwned{{ID: "g1", Name: "Fog Lamp"}}, storeAt))
			matchAs(t, s, u, "gog", map[string]int64{"g1": 7001})
			e := must[Added](t)(s.AddFromCatalog(ctx, u, game(7001), false)).EntryID
			must[Rematched](t)(s.RematchEntry(ctx, u, e, game(7002)))
			var change int64
			check(t, s.DB.QueryRowContext(ctx, `SELECT max(id) FROM change_log WHERE table_name = 'library_entries' AND row_id = ?`, e).Scan(&change))
			check(t, exec(s, `UPDATE library_entries SET deleted_at = '2026-01-02T00:00:00Z' WHERE id = `+strconv.FormatInt(e, 10)))
			want := int64(7001)
			if taken {
				want = 7002
				other := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Fog Lamp II"}))
				check(t, exec(s, `UPDATE works SET external_ids = '{"igdb":7002}' WHERE id = (SELECT work_id FROM library_entries WHERE id = `+strconv.FormatInt(other, 10)+`)`))
			}
			check(t, s.UndoChanges(ctx, u, e, change, change))
			if g := asked(t, s, u, "gog", "g1"); g.IGDBID != want {
				t.Errorf("the copy is IGDB's %d, want %d", g.IGDBID, want)
			}
		})
	}
}

// A copy an entry has by the store's ID alone, and another would have by
// its IGDB game, goes with the first in a correction undone and redone.
func TestRedoneRematchWithTwoOwners(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	game := func(ids map[string]any) CatalogWork {
		return CatalogWork{Type: "game", Title: "Fog Lamp", Source: "igdb", ExternalIDs: ids}
	}
	check(t, s.ConnectStore(ctx, u, "gog", "", "k"))
	check(t, s.SaveStoreGames(ctx, u, "gog", "k", []StoreOwned{{ID: "g1", Name: "Fog Lamp"}}, storeAt))
	matchAs(t, s, u, "gog", map[string]int64{"g1": 7001})
	byGame := must[Added](t)(s.AddFromCatalog(ctx, u, game(map[string]any{"igdb": 7001}), false)).EntryID
	byID := must[Added](t)(s.AddFromCatalog(ctx, u, game(map[string]any{"igdb": 7005, "gog": "g1"}), false)).EntryID
	is := func(what string, igdb int64) {
		t.Helper()
		if g := asked(t, s, u, "gog", "g1"); g.IGDBID != igdb {
			t.Errorf("%s: IGDB's %d, want %d", what, g.IGDBID, igdb)
		}
		if on, other := ownedText(t, s, u, byID), ownedText(t, s, u, byGame); on != "gog s" || other != "" {
			t.Errorf("%s: owned on %q, the other on %q", what, on, other)
		}
	}
	undo := func() {
		t.Helper()
		var change int64
		check(t, s.DB.QueryRowContext(ctx, `SELECT max(id) FROM change_log WHERE table_name = 'library_entries' AND row_id = ?`, byID).Scan(&change))
		check(t, s.UndoChanges(ctx, u, byID, change, change))
	}
	is("at first", 7001)
	must[Rematched](t)(s.RematchEntry(ctx, u, byID, game(map[string]any{"igdb": 7004})))
	is("corrected", 7004)
	undo()
	is("undone", 7001)
	undo()
	is("redone", 7004)
}

// A list without a game's IDs for IGDB, as when the store wouldn't say,
// keeps those it had and doesn't ask IGDB again.
func TestStoreGamesKeepIGDBUIDs(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	check(t, s.ConnectStore(ctx, u, "epic", "", "k"))
	for _, uids := range [][]string{{"u1"}, nil} {
		check(t, s.SaveStoreGames(ctx, u, "epic", "k", []StoreOwned{{ID: "a", Name: "Saltpan", IGDBUIDs: uids}}, storeAt))
		if g := asked(t, s, u, "epic", "a"); !slices.Equal(g.IGDBUIDs, []string{"u1"}) {
			t.Errorf("listed with %q: %q", uids, g.IGDBUIDs)
		}
		if uids != nil {
			matchAs(t, s, u, "epic", map[string]int64{"a": 0})
		}
	}
	var asks int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM store_games WHERE matched_at IS NULL`).Scan(&asks))
	if asks != 0 {
		t.Error("IGDB is asked again")
	}
}
