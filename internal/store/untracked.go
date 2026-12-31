package store

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/titles"
)

// The games the user owns on any store, Steam included, that aren't in
// the library: one per game, however many stores it's owned on.

// UntrackedGame is a game the user owns and doesn't track.
type UntrackedGame struct {
	// ID is one of its copies' StoreGame.ID, and AppID its Steam app: one
	// of them may be 0. Store.UntrackedGame finds it by either.
	ID, AppID  int64
	Name       string
	Cover      string // the downloaded cover; "": none (yet)
	CoverURL   string // where one is from
	Services   []string
	Minutes    int64     // on all of them
	LastPlayed time.Time // zero: never, or no store says
	IGDBID     int64     // 0: no IGDB game (yet)
	Matched    bool      // IGDB has been asked
	Ignored    bool      // any copy was
	Progress   SteamProgress
	Copies     []StoreGame // most played first
	EntryID    int64       // the entry tracking it, for one asked for by ID; the lists have none
	past       []StoreGame // copies no longer owned, which the user ignored
}

// Show is the filter the game is under: SteamPlayed (a store knows of
// some playtime), SteamUnplayed or SteamIgnored.
func (g UntrackedGame) Show() string {
	switch {
	case g.Ignored:
		return SteamIgnored
	case g.Minutes > 0:
		return SteamPlayed
	}
	return SteamUnplayed
}

// Play is what to fill in when logging it: the store it was played most
// on and the hours there, or the only store it's on; else no store.
func (g UntrackedGame) Play() StorePlay {
	if g.Minutes == 0 && len(g.Services) != 1 {
		return StorePlay{}
	}
	minutes := map[string]int64{}
	for _, c := range g.Copies {
		minutes[c.Service] += c.Minutes
	}
	p := StorePlay{Service: g.Copies[0].Service}
	for _, c := range g.Copies {
		if minutes[c.Service] > minutes[p.Service] {
			p.Service = c.Service
		}
	}
	for _, c := range g.Copies {
		if c.Service != p.Service {
			continue
		}
		if c.LastPlayed.After(p.LastPlayed) {
			p.LastPlayed = c.LastPlayed
		}
	}
	p.Hours = exactHours(minutes[p.Service])
	return p
}

// ExternalIDs are what a custom work of the game remembers, so that its
// copies are known to be it.
func (g UntrackedGame) ExternalIDs() map[string]any {
	ids := map[string]any{}
	for _, c := range g.Copies {
		if ids[c.Service] == nil {
			ids[c.Service] = c.GameID
		}
	}
	return ids
}

// on says whether the game is offered for a store, or any (""): a copy
// there isn't only bundled.
func (g UntrackedGame) on(service string) bool {
	return slices.ContainsFunc(g.Copies, func(c StoreGame) bool { return !c.Bundled && (service == "" || c.Service == service) })
}

// UntrackedGames returns the games the user owns but doesn't track, the
// ignored too, on one store or on any (""): last played first, then the
// most played. Copies on several stores are one game when IGDB says so
// or, for those IGDB doesn't have, by title. Two Steam apps never are,
// nor two games of one store that IGDB doesn't have.
func (s *Store) UntrackedGames(ctx context.Context, userID int64, service string) ([]UntrackedGame, error) {
	copies, err := s.ownedCopies(ctx, userID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(untracked(copies), func(g UntrackedGame) bool { return !g.on(service) }), nil
}

// CountUntracked counts games by what they Show.
func CountUntracked(games []UntrackedGame) map[string]int {
	n := map[string]int{}
	for _, g := range games {
		n[g.Show()]++
	}
	return n
}

// ownedCopy is a StoreGame, or a Steam app as one.
type ownedCopy struct {
	StoreGame
	app      int64
	progress SteamProgress
}

func steamCopy(g SteamGame) ownedCopy {
	return ownedCopy{app: g.AppID, progress: g.Progress, StoreGame: StoreGame{
		Service: ServiceSteam, GameID: strconv.FormatInt(g.AppID, 10), Name: g.Name, Minutes: g.Minutes, LastPlayed: g.LastPlayed,
		IGDBID: g.IGDBID, Cover: g.Cover, CoverURL: g.CoverURL, Matched: g.Matched, Ignored: g.Ignored, EntryID: g.EntryID,
	}}
}

// ownedCopies are every game the user owns on a store, tracked or not,
// and those ignored that they no longer own. Steam's come first, in the
// order of steamGames.
func (s *Store) ownedCopies(ctx context.Context, userID int64) ([]ownedCopy, error) {
	steamID, err := s.SteamID(ctx, userID)
	if err != nil {
		return nil, err
	}
	var out []ownedCopy
	if steamID != "" {
		apps, err := s.steamGames(ctx, userID)
		if err != nil {
			return nil, err
		}
		for _, g := range apps {
			out = append(out, steamCopy(g))
		}
	}
	past, err := queryList(ctx, s.q(ctx), scanSteamGame, `SELECT `+steamGameCols+` FROM steam_games
		WHERE user_id = ?1 AND ignored_at IS NOT NULL AND (?2 = '' OR NOT `+steamRead+` OR synced_at < (SELECT max(synced_at) FROM steam_games WHERE user_id = ?1))`, userID, steamID)
	if err != nil {
		return nil, err
	}
	var links steamLinks
	if len(past) > 0 {
		if links, err = loadSteamLinks(ctx, s.q(ctx), userID); err != nil {
			return nil, err
		}
	}
	for _, g := range past {
		g.EntryID = links.entry(g.AppID, g.IGDBID)
		c := steamCopy(g)
		c.gone = true
		out = append(out, c)
	}
	games, err := s.storeGames(ctx, userID)
	for _, g := range games {
		out = append(out, ownedCopy{StoreGame: g})
	}
	return out, err
}

// gameKey is what copies of a game share: its IGDB game or, when IGDB has
// none, its title.
type gameKey struct {
	igdb  int64
	title string
}

func (c ownedCopy) key() gameKey {
	if c.IGDBID != 0 {
		return gameKey{igdb: c.IGDBID}
	}
	return gameKey{title: titles.Numbered(c.Name)}
}

// untracked groups the copies no entry tracks into games. Copies come
// with Steam's first: each app is a game of its own, which other stores'
// copies join.
func untracked(copies []ownedCopy) []UntrackedGame {
	var groups []*UntrackedGame
	byKey := map[gameKey][]*UntrackedGame{}
	for _, c := range copies {
		if c.EntryID != 0 {
			continue
		}
		k := c.key()
		var g *UntrackedGame
		switch {
		case k == (gameKey{}):
		case c.app == 0:
			g = joins(byKey[k], c)
		case c.gone: // with those gone too, or bringing it back would take a try for each
			if i := slices.IndexFunc(byKey[k], func(g *UntrackedGame) bool { return len(g.Copies) == 0 }); i >= 0 {
				g = byKey[k][i]
			}
		}
		if g == nil {
			g = &UntrackedGame{}
			if !c.gone { // or nothing would find the game by it
				g.AppID, g.Progress = c.app, c.progress
			}
			groups = append(groups, g)
			byKey[k] = append(byKey[k], g)
		}
		g.Ignored = g.Ignored || c.Ignored
		if c.gone {
			g.past = append(g.past, c.StoreGame)
		} else {
			g.Copies = append(g.Copies, c.StoreGame)
		}
	}
	out := []UntrackedGame{}
	for _, g := range groups {
		if len(g.Copies) > 0 {
			g.sum()
			out = append(out, *g)
		}
	}
	slices.SortStableFunc(out, func(a, b UntrackedGame) int {
		return cmp.Or(b.LastPlayed.Compare(a.LastPlayed), cmp.Compare(b.Minutes, a.Minutes), strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)))
	})
	return out
}

// joins is which of the games a copy shares its key with it's another
// copy of: of several Steam apps, one still owned, and the most played.
// nil: none.
func joins(games []*UntrackedGame, c ownedCopy) *UntrackedGame {
	var best *UntrackedGame
	rank := func(g *UntrackedGame) int64 {
		if len(g.Copies) == 0 {
			return -1
		}
		return g.Copies[0].Minutes // an app's, which came first
	}
	for _, g := range games {
		if c.IGDBID == 0 && g.has(c.Service) {
			continue
		}
		if best == nil || rank(g) > rank(best) {
			best = g
		}
	}
	return best
}

func (g *UntrackedGame) has(service string) bool {
	on := func(c StoreGame) bool { return c.Service == service }
	return slices.ContainsFunc(g.Copies, on) || slices.ContainsFunc(g.past, on)
}

// sum fills in what a game's copies say of it.
func (g *UntrackedGame) sum() {
	place := func(service string) int { return slices.Index(Services, service) }
	slices.SortStableFunc(g.Copies, func(a, b StoreGame) int {
		return cmp.Or(cmp.Compare(b.Minutes, a.Minutes), cmp.Compare(place(a.Service), place(b.Service)))
	})
	g.Name, g.IGDBID, g.Matched = g.Copies[0].Name, g.Copies[0].IGDBID, true
	for _, c := range g.Copies {
		g.Minutes += c.Minutes
		if c.LastPlayed.After(g.LastPlayed) {
			g.LastPlayed = c.LastPlayed
		}
		if !slices.Contains(g.Services, c.Service) {
			g.Services = append(g.Services, c.Service)
		}
		g.Matched = g.Matched && c.Matched
		g.ID = cmp.Or(g.ID, c.ID)
		g.Cover, g.CoverURL = cmp.Or(g.Cover, c.Cover), cmp.Or(g.CoverURL, c.CoverURL)
	}
	slices.SortFunc(g.Services, func(a, b string) int { return cmp.Compare(place(a), place(b)) })
}

// UntrackedGame finds a game by one of its copies: a StoreGame.ID, or a
// Steam app (0: not by that). One tracked by now has its EntryID, and that
// copy alone. ErrNotFound: the user doesn't own it.
func (s *Store) UntrackedGame(ctx context.Context, userID, id, appID int64) (UntrackedGame, error) {
	copies, err := s.ownedCopies(ctx, userID)
	if err != nil {
		return UntrackedGame{}, err
	}
	i := slices.IndexFunc(copies, func(c ownedCopy) bool { return !c.gone && (id != 0 && c.ID == id || appID != 0 && c.app == appID) })
	if i < 0 {
		return UntrackedGame{}, ErrNotFound
	}
	c := copies[i]
	if c.EntryID != 0 {
		g := UntrackedGame{AppID: c.app, Progress: c.progress, Copies: []StoreGame{c.StoreGame}, Ignored: c.Ignored, EntryID: c.EntryID}
		g.sum()
		return g, nil
	}
	games := untracked(copies)
	return games[slices.IndexFunc(games, func(g UntrackedGame) bool {
		return slices.ContainsFunc(g.Copies, func(x StoreGame) bool { return x.Service == c.Service && x.GameID == c.GameID })
	})], nil
}

// SetUntrackedIgnored hides a game (as UntrackedGame finds it) from the
// untracked ones, or brings it back, on every store at once: a copy that
// turns up later is ignored with the others.
func (s *Store) SetUntrackedIgnored(ctx context.Context, userID, id, appID int64, ignored bool) error {
	return withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error {
		g, err := s.UntrackedGame(ctx, userID, id, appID)
		if err != nil {
			return err
		}
		for _, c := range slices.Concat(g.Copies, g.past) {
			q, args := `UPDATE store_games SET ignored_at = iif(?1, coalesce(ignored_at, `+nowSQL+`), NULL) WHERE user_id = ?2 AND id = ?3`, []any{ignored, userID, c.ID}
			if c.Service == ServiceSteam {
				q, args = `UPDATE steam_games SET ignored_at = iif(?1, coalesce(ignored_at, `+nowSQL+`), NULL) WHERE user_id = ?2 AND app_id = CAST(?3 AS INTEGER)`, []any{ignored, userID, c.GameID}
			}
			if err := mustAffect(tx.ExecContext(ctx, q, args...)); err != nil {
				return err
			}
		}
		return nil
	})
}

// StoreCounts counts what the user has on a store.
type StoreCounts struct {
	Games     int // all but Bundled
	Tracked   int // library entries
	Untracked int // games neither in the library nor ignored
	Ignored   int // games not in the library, ignored
	Bundled   int // copies not in the library, owned only in a bundle, which aren't offered
}

// StoreCounts counts the user's games by store, Steam's too.
func (s *Store) StoreCounts(ctx context.Context, userID int64) (map[string]StoreCounts, error) {
	copies, err := s.ownedCopies(ctx, userID)
	if err != nil {
		return nil, err
	}
	counts := map[string]*StoreCounts{}
	of := func(service string) *StoreCounts {
		if counts[service] == nil {
			counts[service] = &StoreCounts{}
		}
		return counts[service]
	}
	type tracking struct {
		service string
		entry   int64
	}
	seen := map[tracking]bool{}
	for _, c := range copies {
		t := tracking{c.Service, c.EntryID}
		switch {
		case c.gone || seen[t]:
		case c.EntryID != 0:
			seen[t] = true
			of(c.Service).Tracked++
		case c.Bundled:
			of(c.Service).Bundled++
		}
	}
	for _, g := range untracked(copies) {
		for _, service := range g.Services {
			switch {
			case !g.on(service):
			case g.Ignored:
				of(service).Ignored++
			default:
				of(service).Untracked++
			}
		}
	}
	out := map[string]StoreCounts{}
	for service, n := range counts {
		n.Games = n.Tracked + n.Untracked + n.Ignored
		out[service] = *n
	}
	return out, nil
}
