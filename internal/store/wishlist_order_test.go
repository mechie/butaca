package store

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

// FuzzWishlistOrder has the same wishlists read in two orders, two games
// wished for on up to four stores that say different things of them, and
// checks that the inbox comes out the same: which store answers first is
// chance. Only the date shown may be another store's, where they disagree.
// Read again, the wishlists change nothing.
func FuzzWishlistOrder(f *testing.F) {
	for seed := range uint64(40) {
		r := rand.New(rand.NewPCG(seed, 0x77697368)) // #nosec G404 -- test programs, not secrets
		prog := make([]byte, 50)
		for i := range prog {
			prog[i] = byte(r.Uint32())
		}
		f.Add(prog)
	}
	f.Fuzz(runWishlistOrder)
}

// wishRead is a store's whole wishlist and what IGDB has for its games.
type wishRead struct {
	service string // ServiceSteam: Steam's own wishlist
	wishes  []StoreWish
	igdb    []StoreMatch // as wishes; no Game: it knows none
}

func runWishlistOrder(t *testing.T, prog []byte) {
	if len(prog) > 100 {
		return
	}
	p := &undoProgram{b: prog}
	var reads []wishRead
	for _, service := range []string{ServiceSteam, "gog", "epic", "itch"} {
		r := wishRead{service: service}
		for i, name := range []string{"Fern", "Kelp"} {
			if p.pick(5) < 2 {
				continue
			}
			g := StoreWish{ID: fmt.Sprint(i + 1), Name: name, Coming: p.pick(2) == 1}
			days := []string{"", "2020-03-01", "2026-12-05"}
			if g.Coming {
				days = []string{"", "2026-12-20", "2027-02-02"}
			}
			g.Release = onDay(pickOf(p, days))
			r.wishes = append(r.wishes, g)
			var m StoreMatch
			if p.pick(3) > 0 {
				m = StoreMatch{Game: int64(i + 1), Release: pickOf(p, []fuzzy.Date{"", "2027-02", "2026-12-20"})}
			}
			r.igdb = append(r.igdb, m)
		}
		reads = append(reads, r)
	}
	order := []int{0, 1, 2, 3}
	for i := range order {
		j := i + p.pick(len(order)-i)
		order[i], order[j] = order[j], order[i]
	}

	inbox := func(w wisher, dates bool) string {
		return w.inbox("2026-12-10", dates) + "\n-- later\n" + w.inbox("2026-12-21", dates)
	}
	read := func(w wisher, order []int, at time.Time) {
		for i, k := range order {
			w.read(reads[k], at.Add(time.Duration(i)*time.Minute))
		}
	}
	one := newWisher(t)
	other := one // another user with the same wishlists
	other.u = user(t, one.s, "robin@example.com")
	other.ok(other.s.SetSteamID(other.ctx, other.u, wishAccount), other.s.SetSteamWishlist(other.ctx, other.u, true))
	for _, s := range []string{"gog", "epic", "itch"} {
		one.connect(s)
		other.connect(s)
	}
	read(one, []int{0, 1, 2, 3}, wishDay)
	read(other, order, wishDay)
	if want, got := inbox(one, false), inbox(other, false); got != want {
		t.Fatalf("read in the order %v:\n%s\nin turn:\n%s\n%+v", order, got, want, reads)
	}
	before := inbox(other, true)
	read(other, order, wishDay.Add(time.Hour))
	if got := inbox(other, true); got != before {
		t.Fatalf("read again:\n%s\nbefore:\n%s\n%+v", got, before, reads)
	}
}

// read has a sync at find r on its store's wishlist, and IGDB's answer.
func (w wisher) read(r wishRead, at time.Time) {
	w.Helper()
	if r.service == ServiceSteam {
		games := map[int64]WishDetails{}
		for i, g := range r.wishes {
			d := WishDetails{Name: g.Name, IGDBID: r.igdb[i].Game, Release: r.igdb[i].Release}
			if d.Release == "" { // the store says the rest
				if !g.Release.IsZero() {
					d.Release = fuzzy.DayOf(g.Release)
				}
				d.Unreleased, d.Out = g.Coming && d.Release == "", !g.Coming && d.Release == ""
			}
			games[int64(i+1)] = d
		}
		w.wish(at, games)
		return
	}
	w.wishAt(r.service, at, r.wishes...)
	var answers []StoreMatch
	for _, asked := range w.toAsk(at.AddDate(1, 0, 0), at.AddDate(1, 0, 0)) {
		for i, g := range r.wishes {
			if asked.Service == r.service && asked.ID == w.wishRow(r.service, g.ID) {
				m := r.igdb[i]
				m.Asked = asked
				answers = append(answers, m)
			}
		}
	}
	w.ok(w.s.SetStoreWishMatches(w.ctx, w.u, answers, at))
}

// inbox is what the wishlists come to on a day, a line a game.
func (w wisher) inbox(today fuzzy.Date, dates bool) string {
	w.Helper()
	l := must[Wishlist](w.T)(w.s.Wishlist(w.ctx, w.u, today, time.UTC))
	var out []string
	for _, p := range []struct {
		name  string
		games []WishlistGame
	}{{"out", l.Out}, {"offered", l.Offered}, {"coming", l.Coming}, {"skipped", l.Skipped}} {
		for _, g := range p.games {
			line := fmt.Sprintf("%s: %s, IGDB %d, on %v", p.name, g.Name, g.IGDBID, g.Services)
			if dates {
				line += fmt.Sprintf(", %s Q%d", g.Release, g.Quarter)
			}
			out = append(out, line)
		}
	}
	slices.Sort(out)
	if n := must[Waiting](w.T)(w.s.Waiting(w.ctx, w.u, today, time.UTC)); n.Inbox != len(l.Out)+len(l.Offered) {
		w.Errorf("on %s the inbox counts %d of:\n%s", today, n.Inbox, strings.Join(out, "\n"))
	}
	return strings.Join(out, "\n")
}
