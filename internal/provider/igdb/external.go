package igdb

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/titles"
)

// Which IGDB games a store's are: by the store's own IDs, which IGDB keeps
// in external_games, or by title.

// steamSource is Steam's external_game_source.
const steamSource = 1

// StoreSources are the external_game_source of the other stores IGDB
// keeps IDs of, by service (store.Services).
var StoreSources = map[string]int{"gog": 5, "epic": 26, "itch": 30}

// pageSize is IGDB's largest limit, so the most Steam app IDs one
// external_games query maps. Another store's ID can have several rows.
const pageSize, storeBatch = 500, 250

// SteamGame is the IGDB game a Steam app is. CoverURL is "" if IGDB has
// none, Release is when it's out on PC, and Quarter the quarter of Release's year when that's as much as
// is known (else 0).
type SteamGame struct {
	ID       int64
	Name     string
	Release  fuzzy.Date
	Quarter  int
	CoverURL string
}

// StoreGame is the IGDB game a store's is, as SteamGame has it.
type StoreGame struct {
	ID       int64
	CoverURL string
	Release  fuzzy.Date
	Quarter  int
}

// storeFields are the fields of a game or, with a prefix, of one it names
// that a StoreGame is made of.
func storeFields(prefix string) string {
	fields := []string{"cover.image_id", "first_release_date", "release_dates.date", "release_dates.date_format", "release_dates.platform", "release_dates.status"}
	return prefix + strings.Join(fields, ","+prefix)
}

// SteamGames maps Steam app IDs to IGDB games, with their covers, 500 per
// request. Apps IGDB doesn't know (tools, delisted games) are missing
// from the result. Several apps may map to one game (editions,
// re-releases).
func (s *Source) SteamGames(ctx context.Context, appIDs []int64) (map[int64]SteamGame, error) {
	out := map[int64]SteamGame{}
	uids := make([]string, len(appIDs))
	for i, id := range appIDs {
		uids[i] = strconv.FormatInt(id, 10)
	}
	err := s.external(ctx, steamSource, uids, pageSize, "game.id,game.name,game.first_release_date,game.release_dates.date,game.release_dates.date_format,game.release_dates.platform,game.release_dates.status,game.cover.image_id",
		func(uid string, g game) {
			app, err := strconv.ParseInt(uid, 10, 64)
			if err != nil {
				return
			}
			x := SteamGame{ID: g.ID, Name: g.Name, CoverURL: g.coverURL()}
			x.Release, x.Quarter = g.pcReleaseDate()
			out[app] = x
		})
	return out, err
}

// StoreGames maps a store's IDs to IGDB games, with their covers, 250 per
// request; source is one of StoreSources. An edition is the game it's an
// edition of. IDs IGDB doesn't know, or has for several games, are missing
// from the result.
func (s *Source) StoreGames(ctx context.Context, source int, uids []string) (map[string]StoreGame, error) {
	found := map[string][]StoreGame{}
	err := s.external(ctx, source, uids, storeBatch, "game.id,"+storeFields("game.")+",game.version_parent.id,"+storeFields("game.version_parent."),
		func(uid string, g game) { found[uid] = append(found[uid], g.base()) })
	return onlyOne(found), err
}

// external calls each with the rows of external_games of the uids at a
// store, batch of them at a time, with the game's fields.
func (s *Source) external(ctx context.Context, source int, uids []string, batch int, fields string, each func(uid string, g game)) error {
	for chunk := range slices.Chunk(uids, batch) {
		q := fmt.Sprintf("fields uid,%s; where external_game_source = %d & uid = (%s); sort id asc; limit %d;", fields, source, quoted(chunk), pageSize)
		for offset := 0; ; offset += pageSize {
			page := q
			if offset > 0 {
				page += fmt.Sprintf(" offset %d;", offset)
			}
			var rows []struct {
				Game game   `json:"game"`
				UID  string `json:"uid"`
			}
			if _, err := s.query(ctx, "external_games", page, fetchTTL, &rows); err != nil {
				return err
			}
			for _, r := range rows {
				if r.Game.ID > 0 {
					each(r.UID, r.Game)
				}
			}
			if len(rows) < pageSize {
				break
			}
		}
	}
	return nil
}

// GamesByID returns IGDB games, 500 per request.
func (s *Source) GamesByID(ctx context.Context, ids []int64) (map[int64]StoreGame, error) {
	out := map[int64]StoreGame{}
	for chunk := range slices.Chunk(ids, pageSize) {
		list := make([]string, len(chunk))
		for i, id := range chunk {
			list[i] = strconv.FormatInt(id, 10)
		}
		var games []game
		q := fmt.Sprintf("fields %s; where id = (%s); limit %d;", storeFields(""), strings.Join(list, ","), pageSize)
		if _, err := s.query(ctx, "games", q, fetchTTL, &games); err != nil {
			return out, err
		}
		for _, g := range games {
			out[g.ID] = g.store()
		}
	}
	return out, nil
}

// titleBatch is how many titles one query looks up: each takes several
// slugs and may be several games' name.
const titleBatch = 50

// whole are the game_type of games in their own right: main games,
// bundles, standalone expansions, remakes, remasters, expanded games and
// ports. The others are DLC, expansions, mods, episodes, seasons, forks,
// packs and updates.
var whole = []int{0, 3, 4, 8, 9, 10, 11}

// computers are the platforms PC stores sell for: Linux, Windows, DOS,
// Mac, web browsers and Android (itch.io).
var computers = []int{3, windows, 13, 14, 82, 34}

// port is the game_type of ports.
const port = 11

// GamesByTitle maps titles to the IGDB games called exactly that, but for
// case, accents, punctuation and roman numerals: whole games, for
// computers, and only when there's one. Of several, those IGDB lists at
// the store count, if source is one of StoreSources (0: none), and a port
// doesn't beside its game. An edition is the game it's an edition of. 50
// per request.
func (s *Source) GamesByTitle(ctx context.Context, names []string, source int) (map[string]StoreGame, error) {
	type row struct {
		game
		Type      int   `json:"game_type"`
		Parent    int64 `json:"parent_game"`
		Platforms []int `json:"platforms"`
	}
	found := map[string][]StoreGame{}
	for chunk := range slices.Chunk(names, titleBatch) {
		var where, slugs []string
		wanted := map[string][]string{} // by title as compared
		for _, name := range chunk {
			k := titles.Numbered(name)
			if k == "" {
				continue
			}
			wanted[k] = append(wanted[k], name)
			// "~" is "=" whatever the case, and the one that finds names
			// with quotes in them.
			where = append(where, "name ~ "+quote(strings.Join(strings.Fields(marks.Replace(name)), " ")))
			// A slug is the title folded, its numerals as they're written;
			// another game's of the same title ends in a number.
			forms := []string{titles.Plain(name), k, titles.Roman(k)}
			slices.Sort(forms)
			for _, form := range slices.Compact(forms) {
				slug := strings.ReplaceAll(form, " ", "-")
				slugs = append(slugs, slug, slug+"--1", slug+"--2", slug+"--3")
			}
		}
		if len(where) == 0 {
			continue
		}
		var rows []row
		q := fmt.Sprintf("fields name,game_type,platforms,parent_game,%s,version_parent.id,%s,external_games.external_game_source; where slug = (%s) | %s; limit %d;",
			storeFields(""), storeFields("version_parent."), quoted(slugs), strings.Join(where, " | "), pageSize)
		if _, err := s.query(ctx, "games", q, fetchTTL, &rows); err != nil {
			return nil, err
		}
		if len(rows) >= pageSize {
			continue // there may be more of any title
		}
		called := map[string][]row{}
		for _, r := range rows {
			on := func(p int) bool { return slices.Contains(r.Platforms, p) }
			if r.ID > 0 && slices.Contains(whole, r.Type) && (len(r.Platforms) == 0 || slices.ContainsFunc(computers, on)) {
				k := titles.Numbered(r.Name)
				called[k] = append(called[k], r)
			}
		}
		for k, list := range called {
			games := slices.DeleteFunc(slices.Clone(list), func(r row) bool {
				return r.Type == port && slices.ContainsFunc(list, func(g row) bool { return g.ID == r.Parent })
			})
			elsewhere := func(r row) bool {
				return !slices.ContainsFunc(r.ExternalGames, func(e externalID) bool { return e.Source == source })
			}
			if source != 0 && slices.ContainsFunc(games, func(r row) bool { return !elsewhere(r) }) {
				games = slices.DeleteFunc(games, elsewhere)
			}
			for _, name := range wanted[k] {
				for _, g := range games {
					found[name] = append(found[name], g.base())
				}
			}
		}
	}
	return onlyOne(found), nil
}

var marks = strings.NewReplacer("™", "", "®", "", "©", "")

// base is the game or, for an edition, the one it's an edition of.
func (g game) base() StoreGame {
	if g.VersionParent != nil {
		return g.VersionParent.store()
	}
	return g.store()
}

func (g game) store() StoreGame {
	out := StoreGame{ID: g.ID, CoverURL: g.coverURL()}
	out.Release, out.Quarter = g.pcReleaseDate()
	return out
}

// onlyOne leaves out what may be several games.
func onlyOne(found map[string][]StoreGame) map[string]StoreGame {
	out := map[string]StoreGame{}
	for k, games := range found {
		if !slices.ContainsFunc(games, func(g StoreGame) bool { return g.ID != games[0].ID }) {
			out[k] = games[0]
		}
	}
	return out
}

func quoted(list []string) string {
	out := make([]string, len(list))
	for i, v := range list {
		out[i] = quote(v)
	}
	return strings.Join(out, ",")
}
