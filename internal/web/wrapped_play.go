package web

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/wrapbg"
)

const (
	runsNamed      = 4  // games the snake names; the rest go together
	minPlayedDays  = 3  // days in a row worth a line
	minAlbumMonths = 3  // with a game
	inYears        = 24 // months away, from which they're told in years
)

// playedCard is the hours played: a snake with a stripe for each, the four
// most played games from its head, then the rest, those new to the user
// apart from those they'd played before.
func (s *server) playedCard(p *i18n.Printer, f wrappedFacts, title func(t, typ string) string) (wrappedCard, bool) {
	games := f.Played.Games
	if len(games) == 0 || games[0].Minutes < hourShown {
		return wrappedCard{}, false
	}
	n := toHours(f.Played.Minutes())
	c := wrappedCard{Key: "played", Title: p.T("wrapped.played.title"), URLs: map[string]string{},
		paper: wrapbg.Card{Kind: wrapbg.Played, Figure: p.Int(n), Line: p.N("wrapped.played.line", n), Notes: playedNotes(p, f)}}
	run := func(name string, minutes int, rest, before bool) {
		if minutes < hourShown {
			return
		}
		r := wrapbg.Run{N: toHours(minutes), Num: hours(p, minutes), Name: name, Rest: rest}
		if before {
			r.Again = p.T("wrapped.played.again")
		}
		c.paper.Runs = append(c.paper.Runs, r)
	}
	named := games[:min(runsNamed, len(games))]
	for i, g := range named {
		run(title(g.Title, "game"), g.Minutes, false, g.Before)
		c.URLs["run"+strconv.Itoa(i)] = s.entryURL(g.EntryID)
	}
	for _, before := range []bool{false, true} {
		n, minutes := 0, 0
		for _, g := range games[len(named):] {
			if g.Before == before {
				n++
				minutes += g.Minutes
			}
		}
		run(p.N("wrapped.played.more", n, p.Int(n)), minutes, true, before)
	}
	return c, true
}

// toHours is a time to the hour, as hours writes it.
func toHours(minutes int) int { return (minutes + hourShown) / 60 }

// playedNotes are the longest run of days with play, and what the hours
// leave out or take in from outside the year.
func playedNotes(p *i18n.Printer, f wrappedFacts) []string {
	month := func(m int) string { return p.T(fmt.Sprintf("month.of_long.%d", m)) }
	var out []string
	if r := f.Played.Run; r.Days >= minPlayedDays {
		if r.From.Month() == r.To.Month() {
			out = append(out, p.T("wrapped.played.days", p.Int(r.Days), month(r.From.Month())))
		} else {
			out = append(out, p.T("wrapped.played.days_over", p.Int(r.Days), month(r.From.Month()), month(r.To.Month())))
		}
	}
	if n := len(f.Played.Games); n < f.Played.Of {
		out = append(out, p.T("stats.played_from", n, f.Played.Of))
	}
	begun := 0
	for _, g := range f.Played.Games {
		begun += g.Begun
	}
	if begun >= hourShown {
		out = append(out, p.T("wrapped.played.begun", hours(p, begun), f.Year))
	}
	return out
}

// albumCard is each month's most played game.
func albumCard(p *i18n.Printer, f wrappedFacts) (wrappedCard, bool) {
	c := wrappedCard{Key: "album", Title: p.T("wrapped.album.title"),
		paper: wrapbg.Card{Kind: wrapbg.Album, Head: strings.Split(p.T("wrapped.album.head"), "\n")}}
	for m := range 12 {
		best := store.PlayedGame{}
		for _, g := range f.Played.Games {
			if g.Months[m] > best.Months[m] {
				best = g
			}
		}
		full := best.Months[m] >= hourShown
		c.paper.Slots = append(c.paper.Slots, wrapbg.Slot{Month: p.T(fmt.Sprintf("month.%d", m+1)), Full: full})
		if full {
			c.Covers = append(c.Covers, wrappedCover{EntryID: best.EntryID, Title: best.Title, Type: "game", CoverPath: best.CoverPath,
				Label: p.T("wrapped.album.month", capitalize(p.T(fmt.Sprintf("month.long.%d", m+1))), best.Title)})
		}
	}
	return c, len(c.Covers) >= minAlbumMonths
}

// comebackCard is the game gone back to after the longest without it: a
// calendar leaf for each month, or past two years, a pad for each whole
// one of them.
func comebackCard(p *i18n.Printer, f wrappedFacts, title func(t, typ string) string) (wrappedCard, bool) {
	g := f.Played.Comeback
	if g.Months == 0 {
		return wrappedCard{}, false
	}
	n, id := g.Months, "wrapped.comeback.months"
	if n >= inYears {
		n, id = n/12, "wrapped.comeback.years"
	}
	c := wrappedCard{Key: "comeback", Title: p.T("wrapped.comeback.title"),
		Covers: []wrappedCover{{EntryID: g.EntryID, Title: g.Title, Type: "game", CoverPath: g.CoverPath, Label: g.Title}},
		paper: wrapbg.Card{Kind: wrapbg.Comeback, Figure: p.Int(n), Line: p.N(id, n), Unit: title(g.Title, "game"),
			Notes: []string{p.T("wrapped.comeback.back", p.T(fmt.Sprintf("month.of_long.%d", int(g.Back.Month()))))}}}
	if g.Minutes >= hourShown {
		c.paper.Notes = append(c.paper.Notes, p.T("wrapped.comeback.since", hours(p, g.Minutes)))
	}
	for m := g.Last.AddDate(0, 1, 0); m.Before(g.Back); {
		if next := m.AddDate(1, 0, 0); g.Months >= inYears && m.Month() == time.January && !next.After(g.Back) {
			c.paper.Leaves = append(c.paper.Leaves, wrapbg.Leaf{Name: strconv.Itoa(m.Year()), Year: true})
			m = next
			continue
		}
		c.paper.Leaves = append(c.paper.Leaves, wrapbg.Leaf{Name: p.T(fmt.Sprintf("month.initial.%d", int(m.Month())))})
		m = m.AddDate(0, 1, 0)
	}
	return c, true
}
