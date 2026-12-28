package store

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/titles"
)

// The games the user wishes for on any store, for the inbox: Steam's are
// in steam_wishlist.go, the others' in store_wishes.go.

// WishlistGame is a game on one of the user's wishlists or, as Wishlist
// lists it, on several.
type WishlistGame struct {
	// ID is its row in store_wishes, or AppID its Steam app: the other is
	// 0. Store.Wish finds it by either.
	ID, AppID int64
	Service   string
	GameID    string // the store's own
	Name      string
	Added     time.Time // to the wishlist; zero: the store doesn't say
	Release   fuzzy.Date
	Quarter   int // of Release's year, when no more is known; else 0
	IGDBID    int64
	Cover     string
	CoverURL  string // where Cover is from
	EntryID   int64  // the library entry tracking it; 0: untracked
	// Services are the stores whose wishlists have it, and ExternalIDs what
	// a custom work of it remembers, so that it's known to be it.
	Services    []string
	ExternalIDs map[string]any

	title      string    // as compared
	group      wishGroup // the game it is, whichever store's
	seen       time.Time // when a sync first listed it
	on         bool      // the user wants that wishlist read
	listed     bool      // still on the wishlist
	unreleased bool      // the store says it isn't out, and no date is known
	skipped    bool
}

// games finds a value by the game it's for: the same at IGDB or, when
// IGDB doesn't know one of the two, by the same title.
type games[T any] map[gameKey]T

// identified marks the title of a game IGDB knows, which only stands for
// one it doesn't.
const identified = -1

func (m games[T]) add(igdbID int64, title string, v T) {
	put := func(k gameKey) {
		if _, ok := m[k]; !ok {
			m[k] = v
		}
	}
	if igdbID != 0 {
		put(gameKey{igdb: igdbID})
	}
	if title != "" {
		put(gameKey{title: title, igdb: identified * min(igdbID, 1)})
	}
}

func (m games[T]) find(igdbID int64, title string) (T, bool) {
	keys := []gameKey{{igdb: igdbID}, {title: title}}
	if igdbID == 0 {
		keys = []gameKey{{title: title}, {title: title, igdb: identified}}
	}
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return v, true
		}
	}
	var none T
	return none, false
}

// wishGroup is what a game's copies on wishlists share: the entry tracking
// them, else their IGDB game, else, for those IGDB doesn't know, a title.
type wishGroup struct {
	entry, igdb int64
	title       string
}

// groupWishes says which of the games are one. One IGDB doesn't know is the
// first it does by that title: two it tells apart are never one for their
// title.
func groupWishes(list []WishlistGame) {
	tracked := games[int64]{}
	for _, g := range list {
		if g.EntryID != 0 {
			tracked.add(g.IGDBID, g.title, g.EntryID)
		}
	}
	for found := true; found; { // one found by its title may be another's by its ID
		found = false
		for i := range list {
			g := &list[i]
			if g.EntryID != 0 {
				continue
			}
			if id, ok := tracked.find(g.IGDBID, g.title); ok {
				g.EntryID, found = id, true
				tracked.add(g.IGDBID, g.title, id)
			}
		}
	}
	titled := map[string]wishGroup{}
	for i := range list {
		g := &list[i]
		switch {
		case g.EntryID != 0:
			g.group = wishGroup{entry: g.EntryID}
		case g.IGDBID != 0:
			g.group = wishGroup{igdb: g.IGDBID}
			if _, ok := titled[g.title]; !ok {
				titled[g.title] = g.group
			}
		case g.title == "":
			g.group = wishGroup{title: g.Service + " " + g.GameID}
		}
	}
	for i := range list {
		if g := &list[i]; g.group == (wishGroup{}) {
			g.group = cmp.Or(titled[g.title], wishGroup{title: g.title})
		}
	}
}

// also notes that o is the same game on other wishlists.
func (g *WishlistGame) also(o WishlistGame) {
	for _, service := range o.Services {
		if !slices.Contains(g.Services, service) {
			g.Services = append(g.Services, service)
			g.ExternalIDs[service] = o.ExternalIDs[service]
		}
	}
	slices.SortFunc(g.Services, func(a, b string) int { return slices.Index(Services, a) - slices.Index(Services, b) })
}

// lastDay is when the game is out by, sorting after every day of the
// month, quarter or year it's announced for.
func (g WishlistGame) lastDay() fuzzy.Date {
	switch {
	case g.Quarter != 0:
		return fuzzy.Date(fmt.Sprintf("%s-%02d-99", g.Release, 3*g.Quarter))
	case g.Release.Precision() == fuzzy.Year:
		return g.Release + "-12-99"
	case g.Release.Precision() == fuzzy.Month:
		return g.Release + "-99"
	}
	return g.Release
}

// out says whether the game is out on a day: on its release day, or once
// the month, quarter or year it's announced for is over.
func (g WishlistGame) out(day fuzzy.Date) bool {
	switch {
	case g.Release == "":
		return !g.unreleased
	case g.Release.Precision() == fuzzy.Day:
		return g.Release <= day
	}
	return g.lastDay()[:7] < day[:7]
}

// Wishlist is what the user's wishlists have for the inbox.
type Wishlist struct {
	Out     []WishlistGame // came out since a sync first listed them: new to the user, or waiting on their backlog
	Offered []WishlistGame // out already then, for the backlog
	Coming  []WishlistGame // not out yet
	Skipped []WishlistGame
}

// wishes are the games on every wishlist of the user's, read or not, and
// off them by now, newest wish first; one not known by name yet isn't here.
func (s *Store) wishes(ctx context.Context, userID int64) ([]WishlistGame, error) {
	list, err := s.steamWishes(ctx, userID)
	if err != nil {
		return nil, err
	}
	others, err := s.storeWishes(ctx, userID)
	if err != nil {
		return nil, err
	}
	list = append(list, others...)
	if len(list) == 0 {
		return nil, nil
	}
	links, err := loadSteamLinks(ctx, s.q(ctx), userID)
	if err != nil {
		return nil, err
	}
	byStore, err := s.storeLinks(ctx, userID)
	if err != nil {
		return nil, err
	}
	for i := range list {
		g := &list[i]
		g.Services, g.ExternalIDs = []string{g.Service}, map[string]any{g.Service: g.GameID}
		g.EntryID = cmp.Or(byStore[storeGameID{g.Service, g.GameID}], links.entry(g.AppID, g.IGDBID))
		g.title = titles.Numbered(g.Name)
	}
	groupWishes(list)
	slices.SortStableFunc(list, func(a, b WishlistGame) int {
		return cmp.Or(b.Added.Compare(a.Added), strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)))
	})
	return list, nil
}

// wish returns a game by its row on a wishlist or its Steam app (0: not by
// that), and every copy of it.
func (s *Store) wish(ctx context.Context, userID, id, appID int64) (WishlistGame, []WishlistGame, error) {
	list, err := s.wishes(ctx, userID)
	if err != nil {
		return WishlistGame{}, nil, err
	}
	i := slices.IndexFunc(list, func(g WishlistGame) bool { return id != 0 && g.ID == id || appID != 0 && g.AppID == appID })
	if i < 0 {
		return WishlistGame{}, nil, ErrNotFound
	}
	copies := slices.DeleteFunc(slices.Clone(list), func(o WishlistGame) bool { return o.group != list[i].group })
	return list[i], copies, nil
}

// Wish returns a game by its row on a wishlist or its Steam app (0: not by
// that), with the other wishlists that have it.
func (s *Store) Wish(ctx context.Context, userID, id, appID int64) (WishlistGame, error) {
	g, copies, err := s.wish(ctx, userID, id, appID)
	for _, o := range copies {
		if o.on && o.listed {
			g.also(o)
		}
	}
	return g, err
}

// SkipWish hides a game, as Wish finds it, from the inbox for good, or
// brings it back, on every wishlist that has it or any edition of it.
func (s *Store) SkipWish(ctx context.Context, userID, id, appID int64, skip bool) error {
	return withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error {
		_, copies, err := s.wish(ctx, userID, id, appID)
		if err != nil {
			return err
		}
		for _, o := range copies {
			q, row := `UPDATE store_wishes SET skipped_at = iif(?1, coalesce(skipped_at, `+nowSQL+`), NULL) WHERE user_id = ?2 AND id = ?3`, o.ID
			if o.AppID != 0 {
				q, row = `UPDATE steam_wishlist SET skipped_at = iif(?1, coalesce(skipped_at, `+nowSQL+`), NULL) WHERE user_id = ?2 AND app_id = ?3
					AND steam_id = (SELECT steam_id FROM users WHERE id = ?2)`, o.AppID
			}
			if err := mustAffect(tx.ExecContext(ctx, q, skip, userID, row)); err != nil {
				return err
			}
		}
		return nil
	})
}

// Wishlist sorts the user's wishlists for the inbox on a day in loc; those
// they don't want read are left out. A game is listed once, however many
// have it, as the one that says it's out has it. A game they own is left
// out, and so is one in their library, unless it's waiting on their
// backlog when it comes out: that's news even once it's bought or off the
// wishlist.
func (s *Store) Wishlist(ctx context.Context, userID int64, today fuzzy.Date, loc *time.Location) (Wishlist, error) {
	var l Wishlist
	list, err := s.wishes(ctx, userID)
	if err != nil || !slices.ContainsFunc(list, func(g WishlistGame) bool { return g.on }) {
		return l, err
	}
	copies, err := s.ownedCopies(ctx, userID)
	if err != nil {
		return l, err
	}
	waiting, err := s.unplayedBacklog(ctx, userID)
	if err != nil {
		return l, err
	}
	owned, apps := games[bool]{}, map[int64]bool{}
	for _, c := range copies {
		if !c.gone {
			owned.add(c.IGDBID, titles.Numbered(c.Name), true)
			apps[c.app] = c.app != 0
		}
	}
	skipped, mine := map[wishGroup]bool{}, map[wishGroup]bool{}
	for _, g := range list {
		if g.skipped { // on a wishlist read now or not
			skipped[g.group] = true
		}
		if have, _ := owned.find(g.IGDBID, g.title); have || apps[g.AppID] {
			mine[g.group] = true
		}
	}
	const coming, offered, news = 0, 1, 2
	type wish struct {
		WishlistGame
		kind int
	}
	var shown []wish
	at := map[wishGroup]int{} // in shown
	for _, g := range list {
		if !g.on {
			continue
		}
		w := wish{g, coming}
		if g.out(today) {
			w.kind = offered
			if g.Release != "" && g.lastDay() >= fuzzy.DayOf(g.seen.In(loc)) {
				w.kind = news
			}
		}
		if g.EntryID != 0 {
			e, ok := waiting[g.EntryID]
			if !ok || w.kind != news {
				continue
			}
			w.Name, w.Cover = e.title, cmp.Or(e.cover, g.Cover)
		} else if !g.listed || mine[g.group] {
			continue
		}
		i, ok := at[g.group]
		if !ok {
			at[g.group] = len(shown)
			shown = append(shown, w)
			continue
		}
		was := shown[i]
		if w.kind > was.kind {
			shown[i] = w
			shown[i].also(was.WishlistGame)
			continue
		}
		shown[i].also(g)
	}
	for _, w := range shown {
		switch {
		case skipped[w.group]:
			l.Skipped = append(l.Skipped, w.WishlistGame)
		case w.kind == news:
			l.Out = append(l.Out, w.WishlistGame)
		case w.kind == offered:
			l.Offered = append(l.Offered, w.WishlistGame)
		default:
			l.Coming = append(l.Coming, w.WishlistGame)
		}
	}
	slices.SortStableFunc(l.Out, func(a, b WishlistGame) int { return b.lastDay().Compare(a.lastDay()) })
	slices.SortStableFunc(l.Coming, func(a, b WishlistGame) int { return a.lastDay().Compare(b.lastDay()) })
	return l, nil
}

type backlogGame struct{ title, cover string }

// unplayedBacklog is the games on the user's backlog with no
// playthrough, by entry.
func (s *Store) unplayedBacklog(ctx context.Context, userID int64) (map[int64]backlogGame, error) {
	out := map[int64]backlogGame{}
	_, err := queryList(ctx, s.q(ctx), func(r scanner) (int64, error) {
		var id int64
		var g backlogGame
		err := r.Scan(&id, &g.title, &g.cover)
		out[id] = g
		return id, err
	}, `SELECT e.id, `+shownTitle(ctx, "w")+`, coalesce(w.cover_path, '') FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ? AND e.in_backlog = 1 AND e.deleted_at IS NULL AND w.type = 'game'
		AND NOT EXISTS (SELECT 1 FROM v_passes p WHERE p.entry_id = e.id)`, userID)
	return out, err
}
