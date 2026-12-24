package web

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg" // covers are JPEG
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/storycard"
	"github.com/mechie/butaca/internal/wrapbg"
)

// Wrapped is a year in review told as a story of cards, each one a
// picture to share (docs/specs/wrapped.md). Its numbers are the year
// in review's (yearReview), put as sentences, and laid out and drawn as
// cut paper by internal/wrapbg.

// wrappedCover is a cover on a card, or an achievement's Icon, and what
// it is of, for a screen reader.
type wrappedCover struct {
	Icon      bool
	EntryID   int64
	Title     string
	Type      string
	CoverPath string
	Label     string
}

// wrappedPerson is someone on a card: their photo, or their initial on
// their colour (the avatar's).
type wrappedPerson struct {
	ID    int64
	Name  string
	Photo string
}

// wrappedCard is one card: Key names it in URLs (#key, key.jpg). Its
// words and art are laid out together (wrapbg.Draw, from paper); the
// page places the words, and the covers or people's photos, where the
// layout has them.
type wrappedCard struct {
	Key    string
	Title  string
	Covers []wrappedCover
	People []wrappedPerson
	URLs   map[string]string // where the page's words link, by block
	Chart  []string          // the chart the art draws, in words for a screen reader
	End    bool
	// Names says the card names people, so its picture can hide them.
	Names bool

	paper wrapbg.Card
	drawn func() wrapbg.Drawing // laid out when first asked for
}

// wrappedData is the Wrapped page: the year's cards.
type wrappedData struct {
	Year  int
	Cards []wrappedCard
	CSS   string // its stylesheet
	// Fill says the cards are laid out as tall as the screen.
	Fill bool
}

// wrappedFacts is what Wrapped adds to the year in review.
type wrappedFacts struct {
	statsYearData
	Bookends store.Bookends
	Photos   map[int64]string // people's photos, by person
	User     int64            // whose year: it seeds the backgrounds
	Frame    wrapbg.Frame     // the page's cards', for the screen it's on
}

// wrappedFacts gathers a year's facts, or reports it has nothing in it
// or isn't offered yet (this year before December). A year counts what
// was only started in it too (v_entry_years), as the year in review
// does, so a year of things begun and not finished still has a Wrapped:
// its count, without the cards about what was finished.
func (s *server) wrappedFacts(r *http.Request, year int) (wrappedFacts, bool, error) {
	d, err := s.yearReview(r, year)
	if err != nil || !d.Wrapped || d.Total == 0 && d.Games.Plays == 0 {
		return wrappedFacts{}, false, err
	}
	ctx, u := r.Context(), userID(r)
	f := wrappedFacts{statsYearData: d, User: u}
	if f.Bookends, err = s.store.Bookends(ctx, u, year); err != nil {
		return f, false, err
	}
	if len(f.Companions) > 0 { //nomutant:conditionals-boundary with no one, the photos read are never used
		if f.Photos, err = s.store.PeoplePhotos(ctx, u); err != nil {
			return f, false, err
		}
	}
	return f, true, nil
}

// wrappedYear reads the year in the path; false for none or an empty
// year, which is answered with a 404 here.
func (s *server) wrappedYear(w http.ResponseWriter, r *http.Request) (wrappedFacts, bool) {
	year, ok := pathYear(r)
	if !ok {
		s.notFound(w, r)
		return wrappedFacts{}, false
	}
	f, ok, err := s.wrappedFacts(r, year)
	switch {
	case err != nil:
		s.fail(w, r, err)
	case !ok:
		s.notFound(w, r)
	}
	return f, ok && err == nil
}

// wrapped is /stats/{year}/wrapped.
func (s *server) wrapped(w http.ResponseWriter, r *http.Request) {
	f, ok := s.wrappedYear(w, r)
	if !ok {
		return
	}
	p := reqCtx(r.Context()).printer
	f.Frame = screenFrame(r)
	cards := s.wrappedCards(p, f, false, false)
	fill := cards[0].drawn().H != storycard.Height // there is always the recap
	s.render(w, r, http.StatusOK, "wrapped", "stats", "stats.title", wrappedData{Year: f.Year, Cards: cards,
		CSS: keepWrappedCSS(f, cards), Fill: fill})
}

// wrappedImage is /stats/{year}/wrapped/{card}.jpg: a card as a picture
// to share, with people as initials when ?names=hide.
func (s *server) wrappedImage(w http.ResponseWriter, r *http.Request) {
	key, ok := strings.CutSuffix(r.PathValue("card"), ".jpg")
	if !ok {
		s.notFound(w, r)
		return
	}
	f, ok := s.wrappedYear(w, r)
	if !ok {
		return
	}
	p := reqCtx(r.Context()).printer
	cards := s.wrappedCards(p, f, true, r.URL.Query().Get("names") == "hide")
	i := slices.IndexFunc(cards, func(c wrappedCard) bool { return c.Key == key })
	if i < 0 {
		s.notFound(w, r)
		return
	}
	if !rendering(r) {
		return
	}
	b, err := s.wrappedJPEG(f, cards[i])
	rendered()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Disposition", `attachment; filename="`+wrappedFile(f.Year, i, key)+`"`)
	w.Header().Set("Cache-Control", "private, no-cache")
	_, _ = w.Write(b) // #nosec G705 -- a JPEG drawn here, served as image/jpeg
}

// wrappedZip is /stats/{year}/wrapped.zip: every card's picture.
func (s *server) wrappedZip(w http.ResponseWriter, r *http.Request) {
	f, ok := s.wrappedYear(w, r)
	if !ok {
		return
	}
	p := reqCtx(r.Context()).printer
	if !rendering(r) {
		return
	}
	b, err := s.wrappedArchive(r.Context(), p, f, r.URL.Query().Get("names") == "hide")
	rendered()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="butaca-`+strconv.Itoa(f.Year)+`.zip"`)
	w.Header().Set("Cache-Control", "private, no-cache")
	_, _ = w.Write(b) // #nosec G705 -- a zip of pictures, sent as an application/zip attachment
}

// wrappedArchive is every card's picture in a zip.
// It stops when ctx ends, as no one is waiting for it then.
func (s *server) wrappedArchive(ctx context.Context, p *i18n.Printer, f wrappedFacts, hide bool) ([]byte, error) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for i, c := range s.wrappedCards(p, f, true, hide) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b, err := s.wrappedJPEG(f, c)
		if err != nil {
			return nil, err
		}
		// JPEGs are compressed already.
		fw, err := z.CreateHeader(&zip.FileHeader{Name: wrappedFile(f.Year, i, c.Key), Method: zip.Store})
		if err != nil {
			return nil, err
		}
		if _, err := fw.Write(b); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), ctx.Err()
}

// renders lets two pictures be drawn at once: each is a few tens of
// megabytes of pixels and a second or so of CPU, and a phone sharing
// every card asks for them all together.
var renders = make(chan struct{}, 2)

// rendering waits for a turn to draw, false if the request ends first
// (nothing is written then: the client has gone).
func rendering(r *http.Request) bool {
	select {
	case renders <- struct{}{}:
	case <-r.Context().Done():
		return false
	}
	if r.Context().Err() != nil {
		rendered()
		return false
	}
	return true
}

// rendered gives the turn back.
func rendered() { <-renders }

// wrappedFile names a card's picture so the cards sort in order.
func wrappedFile(year, i int, key string) string {
	return fmt.Sprintf("butaca-%d-%02d-%s.jpg", year, i+1, key)
}

// wrappedCards are a year's cards, in order, leaving out those with
// nothing to say: as the page shows them, or for pictures, which carry
// Wrapped's name, can draw only what their font has, and, with hide,
// write people as their initials.
func (s *server) wrappedCards(p *i18n.Printer, f wrappedFacts, picture, hide bool) []wrappedCard {
	y := f.Year
	name := func(n string) string {
		switch {
		case hide:
			return initials(n)
		case picture && !storycard.Drawable(n):
			return "?"
		}
		return n
	}
	// title is a work's, or its type's name where a picture can't draw it.
	title := func(t, typ string) string {
		if picture && !storycard.Drawable(t) {
			return p.T("type." + typ)
		}
		return t
	}
	typ := func(t string) string {
		if id := "wrapped.mix.lead." + t; p.Has(id) {
			return p.T(id)
		}
		return p.T("stats.type." + t)
	}
	count := func(t string, n int) string { return p.N("wrapped.count."+t, n, p.Int(n)) }
	lines := func(s string) []string { return strings.Split(s, "\n") }
	month := func(m int) string { return capitalize(p.T(fmt.Sprintf("month.long.%d", m))) }
	var letters [12]string
	for m := range letters {
		letters[m] = p.T(fmt.Sprintf("month.initial.%d", m+1))
	}
	var types []wrapbg.TypeCount
	for _, t := range f.ByType {
		types = append(types, wrapbg.TypeCount{Type: t.Type, N: t.Count, Num: p.Int(t.Count),
			Name: strings.TrimSpace(p.N("wrapped.count."+t.Type, t.Count, ""))})
	}
	var cards []wrappedCard

	// The year: how many titles, and the change from the year before.
	if f.Total > 0 {
		paper := wrapbg.Card{Kind: wrapbg.Opening, Head: lines(p.T("wrapped.year.head", y)), Figure: p.Int(f.Total),
			Line: p.N("wrapped.year.line", f.Total), Types: types}
		if f.SoFar {
			paper.Line = p.N("wrapped.year.so_far", f.Total)
		}
		if f.ChangeYear != 0 {
			switch {
			case f.TotalDelta > 0:
				paper.Badge = "↑ " + p.N("stats.more_than", f.DeltaAbs, f.ChangeYear, p.Int(f.DeltaAbs))
			case f.TotalDelta < 0:
				paper.Badge = "↓ " + p.N("stats.fewer_than", f.DeltaAbs, f.ChangeYear, p.Int(f.DeltaAbs))
			default:
				paper.Badge = p.T("stats.same_as", f.ChangeYear)
			}
		}
		cards = append(cards, wrappedCard{Key: "year", Title: p.T("wrapped.year.title", y), paper: paper})
	}

	// The mix: the leading type, and every type in a row.
	if len(f.ByType) > 1 {
		lead := f.ByType[0]
		mix := wrappedCard{Key: "mix", Title: p.T("wrapped.mix.title"),
			URLs: map[string]string{"figure": fmt.Sprintf("/library?type=%s&year_from=%d&year_to=%d", lead.Type, y, y)},
			paper: wrapbg.Card{Kind: wrapbg.Mix, Figure: typ(lead.Type),
				Line: p.N("wrapped.mix.line", f.Total, p.Int(lead.Count), p.Int(f.Total)), Types: types}}
		for _, t := range f.ByType {
			mix.Chart = append(mix.Chart, count(t.Type, t.Count))
		}
		cards = append(cards, mix)
	}

	if time, ok := timeCard(p, f); ok {
		cards = append(cards, time)
	}

	// The months: the busiest, over the columns.
	if b, totals := f.Busiest, f.MonthCounts.Totals; b > 0 && b <= len(totals) {
		n := totals[b-1] // #nosec G602 -- b is checked to be 1..len(totals) above
		months := wrappedCard{Key: "months", Title: p.T("stats.months"), paper: wrapbg.Card{Kind: wrapbg.Months, Letters: letters,
			Head:   lines(p.T("wrapped.months.head", p.T(fmt.Sprintf("wrapped.month.%d", b)))),
			Figure: p.Int(n), Unit: p.N("wrapped.months.finished", n), Notes: monthNotes(p, f)}}
		for _, m := range f.Months {
			if m.Month < 1 || m.Month > 12 {
				continue
			}
			for _, seg := range m.Segments {
				months.paper.Months[m.Month-1] = append(months.paper.Months[m.Month-1], wrapbg.TypeCount{Type: seg.Type, N: seg.Count})
			}
			months.Chart = append(months.Chart, month(m.Month)+": "+p.Int(m.Total))
		}
		cards = append(cards, months)
	}

	// The streak, over the year's weeks.
	weeks := newWrappedWeeks(f.streak, y)
	if st := f.Streak; st.Weeks > 0 {
		from := p.T(fmt.Sprintf("month.of.%d", st.FromM))
		span := p.T("stats.streak_span", from, st.FromD, p.T(fmt.Sprintf("month.of.%d", st.ToM)), st.ToD)
		if st.Going {
			span = p.T("stats.streak_going", from, st.FromD)
		}
		cards = append(cards, wrappedCard{Key: "streak", Title: p.T("stats.tile.streak"),
			paper: wrapbg.Card{Kind: wrapbg.Streak, Figure: p.Int(st.Weeks), Unit: p.N("wrapped.streak.unit", st.Weeks),
				Line: p.N("wrapped.streak.line", st.Weeks), Notes: []string{capitalize(span)},
				Logged: weeks.logged, From: weeks.from, Len: weeks.to - weeks.from + 1, Letters: letters},
			Chart: []string{p.T("wrapped.streak.weeks", weeks.count, len(weeks.logged))}})
	}

	// Scores: the average over how they spread, the 9s and 10s, and the
	// types kindest and toughest.
	if f.scores.Scored >= minRecommendScored {
		scores := wrappedCard{Key: "scores", Title: p.T("wrapped.scores.title"), paper: wrapbg.Card{Kind: wrapbg.Scores,
			Figure: p.Number(f.scores.Average), Line: p.N("wrapped.scores.line", f.scores.Scored, p.Int(f.scores.Scored)), Scores: f.scores.Spread}}
		if high := f.scores.Spread[8] + f.scores.Spread[9]; high > 0 {
			scores.paper.Notes = append(scores.paper.Notes, p.N("wrapped.scores.high", high, p.Int(high)))
		}
		if ts := f.TypeScores; len(ts) > 1 { //nomutant:conditionals-boundary one type is both kindest and toughest, which the next test drops
			hi, lo := ts[0], ts[len(ts)-1]
			if hi.Average > lo.Average {
				scores.paper.Notes = append(scores.paper.Notes, p.T("wrapped.scores.kinds",
					lower(p.T("stats.type."+hi.Type)), p.Number(hi.Average), lower(p.T("stats.type."+lo.Type)), p.Number(lo.Average)))
			}
		}
		for _, c := range f.Spread {
			scores.Chart = append(scores.Chart, strconv.Itoa(c.Score)+": "+p.Int(c.N))
		}
		cards = append(cards, scores)
	}

	// People: who the year was shared with most, what that was, the next
	// two, and how many were new.
	if len(f.Companions) > 0 {
		top := f.Companions[0]
		people := wrappedCard{Key: "people", Title: p.T("wrapped.people.title"), Names: true, paper: wrapbg.Card{Kind: wrapbg.People},
			URLs: map[string]string{"figure": s.companionURL(top.PersonID, y)}}
		var kinds []string
		for _, t := range top.ByType {
			kinds = append(kinds, count(t.Type, t.Count))
		}
		people.paper.Line = andList(p, kinds)
		if n := len(f.NewPeople); n > 0 {
			people.paper.Notes = []string{p.N("wrapped.people.new", n)}
		}
		for i, c := range f.Companions[:min(3, len(f.Companions))] {
			who := wrappedPerson{ID: c.PersonID, Name: name(c.Name)}
			if !hide {
				who.Photo = f.Photos[c.PersonID]
			}
			people.People = append(people.People, who)
			on := wrapbg.Person{Name: who.Name, Times: p.N("stats.times", c.Times), N: c.Times}
			if i == 0 && !strings.HasSuffix(on.Name, ".") {
				on.Name += ","
			}
			people.URLs[fmt.Sprintf("person%d", i)] = "/people/" + s.IDs.Encode(c.PersonID)
			people.paper.People = append(people.paper.People, on)
		}
		cards = append(cards, people)
	}

	if c, ok := s.achievementsCard(p, f, title); ok {
		cards = append(cards, c)
	}
	if c, ok := perfectCard(p, f); ok {
		cards = append(cards, c)
	}
	if c, ok := s.playedCard(p, f, title); ok {
		cards = append(cards, c)
	}
	if c, ok := albumCard(p, f); ok {
		cards = append(cards, c)
	}
	if c, ok := comebackCard(p, f, title); ok {
		cards = append(cards, c)
	}

	// The first and the last things finished.
	if b := f.Bookends; b.First.EntryID != 0 {
		ends := wrappedCard{Key: "bookends", Title: p.T("wrapped.bookends.title"), paper: wrapbg.Card{Kind: wrapbg.Bookends, Letters: letters}}
		pass := func(id string, rp store.RecentPass) {
			what := passTitle(rp)
			ends.Covers = append(ends.Covers, wrappedCover{EntryID: rp.EntryID, Title: rp.Title, Type: rp.Type, CoverPath: rp.CoverPath, Label: what})
			ends.paper.Ends = append(ends.paper.Ends, wrapbg.Finish{When: p.T(id), Day: strconv.Itoa(rp.Finished.Day()),
				Month: p.T(fmt.Sprintf("month.of_long.%d", rp.Finished.Month())), Title: title(what, rp.Type), At: yearPart(y, rp.Finished)})
		}
		pass("wrapped.first", b.First)
		if b.Last.ID != b.First.ID {
			pass("wrapped.last", b.Last)
		}
		cards = append(cards, ends)
	}

	// The best of the year: each type's top title.
	best := wrappedCard{Key: "best", Title: p.T("stats.best_of", y), paper: wrapbg.Card{Kind: wrapbg.Best}}
	for _, t := range f.Top {
		if len(t.Rows) > 0 && len(best.Covers) < 6 {
			r := t.Rows[0]
			kind := p.T("type." + t.Type)
			best.Covers = append(best.Covers, wrappedCover{EntryID: r.EntryID, Title: r.Title, Type: r.Type, CoverPath: r.CoverPath, Label: kind + ": " + r.Title})
			tint := s.Covers.Tint(r.CoverPath)
			if c := typeColors[r.Type]; tint == "" {
				tint = fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
			}
			best.paper.Picks = append(best.paper.Picks, wrapbg.Pick{Tint: tint, Score: int(math.Round(r.Score)), Type: kind, Title: title(r.Title, r.Type)})
		}
	}
	if n := len(best.Covers); n > 0 {
		best.paper.Head = []string{p.T(fmt.Sprintf("wrapped.best.head.%d", n))}
		cards = append(cards, best)
	}

	// The recap: the best covers, and the headline numbers.
	recap := wrappedCard{Key: "end", Title: p.T("wrapped.end.title", y), End: true, Covers: best.Covers[:min(5, len(best.Covers))]}
	recap.paper = wrapbg.Card{Kind: wrapbg.End, Head: lines(p.T("wrapped.end.head", y)), Covers: len(recap.Covers), Types: types}
	fact := func(id, value string) {
		recap.paper.Facts = append(recap.paper.Facts, wrapbg.Fact{Label: p.T(id), Value: value})
	}
	if f.Total > 0 {
		fact("wrapped.fact.titles", p.Int(f.Total))
	}
	if n := watchedHours(f); n > 0 {
		fact("wrapped.fact.hours", p.Int(n))
	}
	if len(f.ByType) > 0 {
		fact("wrapped.fact.mostly", typ(f.ByType[0].Type))
	}
	if f.Busiest > 0 {
		fact("wrapped.fact.busiest", month(f.Busiest))
	}
	if f.Streak.Weeks > 0 {
		fact("wrapped.fact.streak", p.N("stats.weeks", f.Streak.Weeks))
	}
	if len(f.Companions) > 0 {
		fact("wrapped.fact.with", name(f.Companions[0].Name))
		recap.Names = true
	}
	cards = append(cards, recap)

	// The achievements are on sky and the 100% club on yellow, the next.
	sky := 1 + slices.IndexFunc(cards, func(c wrappedCard) bool { return c.Key == "achievements" })
	if sky == 0 {
		sky = max(0, slices.IndexFunc(cards, func(c wrappedCard) bool { return c.Key == "perfect" }))
	}
	for i := range cards {
		c := &cards[i]
		c.paper.Sky = sky
		c.paper.Key, c.paper.Place, c.paper.Kicker = c.Key, i, c.Title
		if picture {
			c.paper.Brand = p.T("wrapped.title", y)
		} else {
			c.paper.Frame = f.Frame
		}
		paper := c.paper
		c.drawn = sync.OnceValue(func() wrapbg.Drawing { return wrapbg.Draw(f.User, y, paper) })
	}
	return cards
}

// achievementsCard is the year's Steam unlocks, a mountain per game, and
// the rarest of them. title writes a work's title, as wrappedCards has it.
func (s *server) achievementsCard(p *i18n.Printer, f wrappedFacts, title func(t, typ string) string) (wrappedCard, bool) {
	if f.Unlocked == 0 {
		return wrappedCard{}, false
	}
	c := wrappedCard{Key: "achievements", Title: p.T("achievements.title"), paper: wrapbg.Card{Kind: wrapbg.Achievements,
		Figure: p.Int(f.Unlocked), Line: p.N("wrapped.achievements.line", f.Unlocked),
		Notes: []string{p.N("wrapped.achievements.games", len(f.Unlocks), p.Int(len(f.Unlocks)))}}}
	var best int64
	if len(f.Rarest) > 0 {
		a := f.Rarest[0]
		best = a.EntryID
		c.URLs = map[string]string{"rarest": s.entryURL(a.EntryID)}
		c.Covers = []wrappedCover{{EntryID: a.EntryID, Title: a.Name, Type: "game", CoverPath: a.Cover, Label: a.Name, Icon: true}}
		c.paper.Rarest = wrapbg.Rarest{Kicker: p.T("wrapped.achievements.rarest"), Name: a.Name, Game: title(a.Game, "game"),
			Players: players(p, a.Rarity), Level: map[string]int{"rare": 1, "rarest": 2}[a.Rare()]}
		if title(a.Name, "game") != a.Name { // the picture can't draw it: its game says enough
			c.paper.Rarest.Name = ""
		}
	}
	for _, g := range f.Unlocks {
		c.paper.Peaks = append(c.paper.Peaks, wrapbg.Peak{N: g.N, Rare: g.Rare + g.Rarest, Best: g.EntryID == best})
		c.Chart = append(c.Chart, g.Title+": "+p.Int(g.N))
	}
	return c, true
}

// perfectCard is the games taken to 100%, dealt from fewest achievements
// to most; those with fewest are the ones left out of a full hand.
func perfectCard(p *i18n.Printer, f wrappedFacts) (wrappedCard, bool) {
	n := len(f.Perfect)
	if n == 0 {
		return wrappedCard{}, false
	}
	c := wrappedCard{Key: "perfect", Title: p.T("wrapped.perfect.title"),
		paper: wrapbg.Card{Kind: wrapbg.Perfect, Head: strings.Split(p.N("wrapped.perfect.head", n, p.Int(n)), "\n")}}
	all := 0
	for _, g := range f.Perfect {
		all += g.Achievements
	}
	switch {
	case all > 0 && n == 1:
		c.paper.Line = p.N("wrapped.perfect.one", all, p.Int(all))
	case all > 0:
		c.paper.Line = p.N("wrapped.perfect.line", all, p.Int(all))
	}
	shown := f.Perfect
	if n > wrapbg.HandMost {
		c.paper.More = n - wrapbg.HandMost + 1
		shown = shown[c.paper.More:]
	}
	for _, g := range shown {
		cv := wrappedCover{EntryID: g.EntryID, Title: g.Title, Type: "game", CoverPath: g.CoverPath, Label: g.Title}
		if g.Achievements > 0 {
			cv.Label += ": " + p.N("wrapped.perfect.one", g.Achievements, p.Int(g.Achievements))
		}
		c.Covers = append(c.Covers, cv)
		c.paper.Hand = append(c.paper.Hand, g.Achievements)
	}
	return c, true
}

// watchedHours is the year's time watching, to the hour.
func watchedHours(f wrappedFacts) int { return toHours(f.Watched.Minutes()) }

// timeCard is the hours watched, a tally mark each, then episodes,
// pages, audiobook time and board game plays. Pages and audiobook time
// say how many books they come from when not all of them, as their tiles
// do. With nothing watched, the first of the others is what's counted.
func timeCard(p *i18n.Printer, f wrappedFacts) (wrappedCard, bool) {
	type amount struct {
		n                         int
		figure, label, text, from string
	}
	var amounts []amount
	if n := watchedHours(f); n > 0 {
		amounts = append(amounts, amount{n: n, figure: p.Int(n), label: p.N("wrapped.time.hours", n)})
	}
	if n := f.Watched.Episodes; n > 0 {
		amounts = append(amounts, amount{n: n, figure: p.Int(n), label: p.T("stats.tile.episodes"), text: p.N("wrapped.episodes", n, p.Int(n))})
	}
	if pg := f.Pages; pg.Pages > 0 {
		a := amount{n: pg.Pages, figure: p.Int(pg.Pages), label: p.T("stats.tile.pages"), text: p.N("wrapped.pages", pg.Pages, p.Int(pg.Pages))}
		if pg.Counted < pg.Books {
			a.from = p.T("stats.pages_from", pg.Counted, pg.Books)
		}
		amounts = append(amounts, a)
	}
	if pg := f.Pages; pg.Listened > 0 {
		h := (pg.Listened + 30) / 60
		a := amount{n: h, figure: hours(p, pg.Listened), label: p.T("stats.tile.listened"), text: p.N("wrapped.listened", h, p.Int(h))}
		if h == 0 {
			a.n, a.figure, a.text = pg.Listened, p.T("length.m", p.Int(pg.Listened)), p.N("wrapped.listened.minutes", pg.Listened, p.Int(pg.Listened))
		}
		if pg.Timed < pg.Audiobooks {
			a.from = p.T("stats.listened_from", pg.Timed, pg.Audiobooks)
		}
		amounts = append(amounts, a)
	}
	if n := f.Games.Plays; n > 0 {
		amounts = append(amounts, amount{n: n, figure: p.Int(n), label: p.T("stats.tile.plays"), text: p.N("wrapped.plays", n, p.Int(n))})
	}
	if len(amounts) == 0 {
		return wrappedCard{}, false
	}
	from := func(text, from string) string {
		if from == "" {
			return text
		}
		return p.T("wrapped.from", text, from)
	}
	a := amounts[0]
	c := wrappedCard{Key: "time", Title: p.T("wrapped.time.title"), paper: wrapbg.Card{Kind: wrapbg.Time, Figure: a.figure, Line: from(lower(a.label), a.from), Count: a.n}}
	if per := wrapbg.TallyScale(a.n); per > 1 {
		c.paper.Notes = append(c.paper.Notes, p.T("wrapped.time.scale", p.Int(per)))
	}
	for _, a := range amounts[1:] {
		c.paper.Notes = append(c.paper.Notes, from(a.text, a.from))
	}
	return c, true
}

// monthNotes is what else there is to say of the months: the ones that
// match the busiest, else the quietest, and what has no month.
func monthNotes(p *i18n.Printer, f wrappedFacts) []string {
	totals := f.MonthCounts.Totals
	b := f.Busiest
	n := totals[b-1] // #nosec G602 -- the caller checks b
	var out, tied []string
	end := b
	for end < 12 && totals[end] == n {
		end++
	}
	if end > b {
		out = append(out, p.T("wrapped.months.same", p.T(fmt.Sprintf("month.of_long.%d", b)), p.T(fmt.Sprintf("month.of_long.%d", end))))
	}
	for m := end + 1; m <= 12; m++ {
		if totals[m-1] == n {
			tied = append(tied, p.T(fmt.Sprintf("month.of_long.%d", m)))
		}
	}
	if len(tied) > 0 {
		out = append(out, p.N("wrapped.months.tied", len(tied), andList(p, tied)))
	}
	if u := f.MonthCounts.Undated; u > 0 {
		out = append(out, p.N("stats.undated", u, f.Year))
	}
	if len(out) > 0 {
		return out
	}
	// the months there have been: this year's stop at today
	seen := totals[:]
	if started := len(newWrappedWeeks(f.streak, f.Year).starts); started > 0 {
		seen = seen[:started]
	}
	if none := howMany(seen, 0); none > 0 {
		return []string{p.N("wrapped.months.none", none)}
	}
	if low := slices.Min(seen); low < n && howMany(seen, low) == 1 {
		return []string{p.T("wrapped.months.quiet", p.T(fmt.Sprintf("wrapped.month.%d", slices.Index(seen, low)+1)), p.Int(low))}
	}
	return nil
}

// howMany is how many of ns are n.
func howMany(ns []int, n int) int {
	c := 0
	for _, v := range ns {
		if v == n {
			c++
		}
	}
	return c
}

// wrappedWeeks is a year's weeks, each with something logged or not (cut
// at today for this year): how many have, the longest run's first and
// last, and the week each month starts in, January on.
type wrappedWeeks struct {
	logged   []bool
	count    int
	from, to int
	starts   []int
}

func newWrappedWeeks(st store.Streak, year int) wrappedWeeks {
	first := weekOf(time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC))
	week := func(t time.Time) int { return int(weekOf(t).Sub(first).Hours()) / (7 * 24) }
	w := wrappedWeeks{logged: st.Logged, from: week(st.From), to: week(st.Last)}
	for _, l := range st.Logged {
		if l {
			w.count++
		}
	}
	for m := time.January; m <= time.December; m++ {
		if i := week(time.Date(year, m, 1, 0, 0, 0, 0, time.UTC)); i < len(st.Logged) {
			w.starts = append(w.starts, i)
		}
	}
	return w
}

// companionURL is Library filtered to a person and a year.
func (s *server) companionURL(id int64, year int) string {
	return fmt.Sprintf("/library?companion=%s&year_from=%d&year_to=%d", s.IDs.Encode(id), year, year)
}

// seasonSeparators may stand between a show's title and the rest of a
// season's ("Show: Part 2", "Show Season 2").
const seasonSeparators = " :-–·"

// passTitle is an item's title, with its season's for a season, less
// the show's title when the season's repeats it.
func passTitle(rp store.RecentPass) string {
	season := rp.SeasonTitle
	if rest, ok := strings.CutPrefix(season, rp.Title); ok && (rest == "" || strings.ContainsRune(seasonSeparators, []rune(rest)[0])) {
		season = strings.TrimLeft(rest, seasonSeparators)
	}
	if season == "" {
		return rp.Title
	}
	return rp.Title + " · " + season
}

// initials writes a name as its first two words' initials, for a
// picture: "Alex Rivera" is "A. R.", "Sam" is "S.". Words starting with
// a letter the picture's font can't draw are left out.
func initials(name string) string {
	var out []string
	for _, w := range strings.Fields(name) {
		r, _ := utf8.DecodeRuneInString(w)
		r = unicode.ToUpper(r)
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) || !storycard.Drawable(string(r)) {
			continue
		}
		out = append(out, string(r)+".")
		if len(out) == 2 {
			break
		}
	}
	if len(out) == 0 {
		return "?"
	}
	return strings.Join(out, " ")
}

// lower lower-cases s's first letter, for a type's name inside a
// sentence.
func lower(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToLower(r)) + s[n:]
}

// capitalize upper-cases s's first letter, for a month or a span that
// starts a line.
func capitalize(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}

// typeColors are the types' colours in Matinee's dark theme (app.css,
// --c-*), for pictures; TestTypeColors keeps them in step.
var typeColors = map[string]color.RGBA{
	"movie":      {0x39, 0x87, 0xe5, 0xff},
	"show":       {0xd9, 0x59, 0x26, 0xff},
	"book":       {0x19, 0x9e, 0x70, 0xff},
	"comic":      {0xc9, 0x85, 0x00, 0xff},
	"game":       {0xd5, 0x51, 0x81, 0xff},
	"podcast":    {0x2a, 0xa5, 0x2a, 0xff},
	"live_event": {0x90, 0x85, 0xe9, 0xff},
	"board_game": {0xe6, 0x67, 0x67, 0xff},
	"other":      {0x8f, 0x87, 0x7f, 0xff},
}

// storyCard is a card as its picture: the drawing, its words, and
// covers and photos read from the cover store; whole unless one couldn't
// be read.
func (s *server) storyCard(c wrappedCard) (sc storycard.Card, whole bool) {
	whole = true
	drawn := c.drawn()
	sc = storycard.Card{Background: drawn.Image(), Texts: drawn.Texts(), Tags: drawn.Tags}
	sc.Over = drawn.DrawLayer(len(drawn.Pics))
	for i, b := range drawn.Pics {
		var file string
		pic := storycard.Pic{X: b.X, Y: b.Y, W: b.W, H: b.H, Deg: b.Deg, R: b.R, Round: b.Round, Under: drawn.DrawLayer(i)}
		if b.Round {
			who := c.People[i]
			file, pic.Fill, pic.Dot = who.Photo, avatarColors[who.ID%int64(len(avatarColors))], lightText
			if pic.Initial = firstLetter(who.Name); !storycard.Drawable(pic.Initial) {
				pic.Initial = "?"
			}
		} else {
			cv := c.Covers[i]
			file, pic.Fill, pic.Dot = cv.CoverPath, blankCover, typeColors[cv.Type]
		}
		if pic.Image = s.coverImage(file); pic.Image == nil && file != "" {
			whole = false
		}
		sc.Pics = append(sc.Pics, pic)
	}
	return sc, whole
}

// A picture's blank cover, and what an avatar's initial is written in:
// the dark theme's --card and --fg.
var (
	blankCover = color.RGBA{0x47, 0x42, 0x3c, 0xff}
	lightText  = color.RGBA{0xf3, 0xee, 0xe8, 0xff}
)

// avatarColors are the avatars' backgrounds (app.css .av-0 to .av-7),
// picked by person ID as the hue template function does.
var avatarColors = [8]color.RGBA{
	{0x5a, 0x4a, 0x6a, 0xff}, {0x2f, 0x5a, 0x5a, 0xff}, {0x6a, 0x54, 0x40, 0xff}, {0x3b, 0x4f, 0x6e, 0xff},
	{0x5c, 0x4a, 0x5e, 0xff}, {0x4f, 0x5a, 0x36, 0xff}, {0x6a, 0x45, 0x45, 0xff}, {0x44, 0x50, 0x5a, 0xff},
}

// firstLetter is a name's first letter, upper case, as an avatar shows it.
func firstLetter(name string) string {
	for _, r := range name {
		return strings.ToUpper(string(r))
	}
	return "?"
}

// coverImage reads a cover from the cover store; nil without one.
func (s *server) coverImage(name string) image.Image {
	name = covers.CoverOf(name)
	if s.Covers == nil || name == "" {
		return nil
	}
	f, err := os.Open(filepath.Join(s.Covers.Dir, name)) // #nosec G304 -- name matched covers.FileName
	if err != nil {
		return nil
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return nil
	}
	return img
}
