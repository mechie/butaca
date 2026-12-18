package web

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"html/template"
	"image"
	"image/color"
	_ "image/jpeg" // covers are JPEG
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/storycard"
)

// Wrapped is a year in review told as a story of cards, each one a
// picture to share (docs/specs/wrapped.md). Its numbers are the year
// in review's (yearReview), put as sentences.

// wrappedCover is a cover on a card: an item, with a kicker (its kind,
// or when) and a caption (its title) under it.
type wrappedCover struct {
	EntryID   int64
	Title     string
	Type      string
	CoverPath string
	Kicker    string
	Caption   string
}

// wrappedLine is a detail line, linked on the page when URL is set.
type wrappedLine struct {
	Text, URL string
}

// wrappedChip is a type and its count, in the type's colour.
type wrappedChip struct {
	Type, Label string
}

// wrappedPerson is someone on a card: their photo, or their initial
// on their colour (the avatar's), with their name under it and a note
// (how often) under that.
type wrappedPerson struct {
	ID    int64
	Name  string
	Photo string
	Note  string
}

// wrappedFact is one of the recap's headline numbers.
type wrappedFact struct {
	Label, Value string
}

// wrappedStrip is the year's weeks, a bar each: short for a week with
// nothing logged, taller with something, tallest for the longest run.
// Its viewBox is 6 wide per week and 120 high, the bars standing on a
// baseline at y = 100 and month letters under the weeks they start in.
type wrappedStrip struct {
	Weeks     []stripWeek
	Months    []stripMonth
	Width     int
	From, To  int // the run's first and last weeks
	Label     string
	LabelX    float64
	Anchor    string // the label's text-anchor, to keep it in the box
	Logged, N int
}

type stripWeek struct {
	X, Y, H float64
	Class   string // "run", "logged" or "empty"
}

type stripMonth struct {
	Week   int
	X      float64
	Month  int
	Letter string
}

// wrappedCard is one card: Key names it in URLs (#key, key.jpg).
// Title is its kicker, Figure its big figure, Line the sentence about
// it, Badge a note beside that (the change on last year), then detail
// lines and its picture: Chips, Months, Strip, Spread, Covers with
// Facts, or People.
type wrappedCard struct {
	Key       string
	Title     string
	Figure    string
	FigureURL string
	Line      string
	Badge     string
	Details   []wrappedLine
	Chips     []wrappedChip
	Months    []monthColumn
	Strip     *wrappedStrip
	Spread    []column
	Covers    []wrappedCover
	Facts     []wrappedFact
	People    []wrappedPerson
	End       bool
	// Names says the card names people, so its picture can hide them.
	Names bool
	// BgSVG is the card's background as inline SVG; HideChart leaves out
	// the card's chart (Chips, Months, Strip, Spread) when the background
	// draws it.
	BgSVG     template.HTML
	HideChart bool
	Ink       string // the words' colour on a background: "dark" or "light"
	Ground    string // the background's ground, for its class: "night", "pink", …
	bg        cardBackground
}

// cardBackground draws a card's background from the year's facts: as
// SVG on the page and as a picture under its share image, the same
// drawing for both and for either theme (s.wrappedBackground,
// wrapped_bg.go). ShowsChart says it draws the card's chart, which the
// card then leaves out; Ink is the colour its words take.
type cardBackground interface {
	SVG() template.HTML
	Image(w, h int) image.Image
	ShowsChart() bool
	Ink() color.RGBA
	Ground() string
	Labels() []storycard.Label
}

// wrappedData is the Wrapped page: the year's cards, and whether any
// names a person (so hiding names is offered).
type wrappedData struct {
	Year  int
	Cards []wrappedCard
	Names bool
}

// wrappedFacts is what Wrapped adds to the year in review.
type wrappedFacts struct {
	statsYearData
	Bookends store.Bookends
	Photos   map[int64]string // people's photos, by person
	User     int64            // whose year: it seeds the backgrounds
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
	cards := s.wrappedCards(p, f, false)
	names := slices.ContainsFunc(cards, func(c wrappedCard) bool { return c.Names })
	s.render(w, r, http.StatusOK, "wrapped", "stats", "stats.title", wrappedData{Year: f.Year, Cards: cards, Names: names})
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
	cards := s.wrappedCards(p, f, r.URL.Query().Get("names") == "hide")
	i := slices.IndexFunc(cards, func(c wrappedCard) bool { return c.Key == key })
	if i < 0 {
		s.notFound(w, r)
		return
	}
	if !rendering(r) {
		return
	}
	b, err := s.wrappedJPEG(p, f, cards[i])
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
	for i, c := range s.wrappedCards(p, f, hide) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b, err := s.wrappedJPEG(p, f, c)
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
// nothing to say. hide writes people as their initials (for pictures).
func (s *server) wrappedCards(p *i18n.Printer, f wrappedFacts, hide bool) []wrappedCard {
	y := f.Year
	name := func(n string) string {
		if hide {
			return initials(n)
		}
		return n
	}
	typ := func(t string) string { return p.T("stats.type." + t) }
	count := func(t string, n int) string { return p.N("wrapped.count."+t, n, p.Int(n)) }
	var cards []wrappedCard

	// The year: how many titles, and the change from the year before.
	year := wrappedCard{Key: "year", Title: p.T("wrapped.year.title", y), Figure: p.Int(f.Total),
		Line: p.N("wrapped.year.line", f.Total)}
	if f.SoFar {
		year.Line = p.N("wrapped.year.so_far", f.Total)
	}
	if f.ChangeYear != 0 {
		switch {
		case f.TotalDelta > 0:
			year.Badge = "↑ " + p.N("stats.more_than", f.DeltaAbs, f.ChangeYear)
		case f.TotalDelta < 0:
			year.Badge = "↓ " + p.N("stats.fewer_than", f.DeltaAbs, f.ChangeYear)
		default:
			year.Badge = p.T("stats.same_as", f.ChangeYear)
		}
	}
	if f.Total > 0 {
		cards = append(cards, year)
	}

	// The mix: the leading type, the next, and every type as a chip.
	if len(f.ByType) > 1 {
		lead, next := f.ByType[0], f.ByType[1]
		mix := wrappedCard{Key: "mix", Title: p.T("wrapped.mix.title"), Figure: typ(lead.Type),
			FigureURL: fmt.Sprintf("/library?type=%s&year_from=%d&year_to=%d", lead.Type, y, y),
			Line: p.T("wrapped.mix.then", p.N("wrapped.mix.line", f.Total, p.Int(lead.Count), p.Int(f.Total)),
				count(next.Type, next.Count))}
		for _, t := range f.ByType {
			mix.Chips = append(mix.Chips, wrappedChip{Type: t.Type, Label: count(t.Type, t.Count)})
		}
		cards = append(cards, mix)
	}

	// Time: hours watched as the figure, then episodes, pages, audiobook
	// time and board game plays on one line. Pages and audiobook time say
	// how many books they come from when not all of them, as their tiles
	// do. With nothing watched, the first of the others is the figure.
	type amount struct{ figure, label, text, from string }
	var amounts []amount
	watched := (f.Watched.Minutes() + 30) / 60
	if watched > 0 {
		amounts = append(amounts, amount{figure: p.N("wrapped.hours", watched, p.Int(watched)), label: p.T("wrapped.time.watched")})
	}
	if n := f.Watched.Episodes; n > 0 {
		amounts = append(amounts, amount{figure: p.Int(n), label: p.T("stats.tile.episodes"), text: p.N("wrapped.episodes", n, p.Int(n))})
	}
	if pg := f.Pages; pg.Pages > 0 {
		a := amount{figure: p.Int(pg.Pages), label: p.T("stats.tile.pages"), text: p.N("wrapped.pages", pg.Pages, p.Int(pg.Pages))}
		if pg.Counted < pg.Books {
			a.from = p.T("stats.pages_from", pg.Counted, pg.Books)
		}
		amounts = append(amounts, a)
	}
	if pg := f.Pages; pg.Listened > 0 {
		h := (pg.Listened + 30) / 60
		a := amount{figure: hours(p, pg.Listened), label: p.T("stats.tile.listened"), text: p.N("wrapped.listened", h, p.Int(h))}
		if h == 0 {
			a.figure, a.text = p.T("length.m", p.Int(pg.Listened)), p.N("wrapped.listened.minutes", pg.Listened, p.Int(pg.Listened))
		}
		if pg.Timed < pg.Audiobooks {
			a.from = p.T("stats.listened_from", pg.Timed, pg.Audiobooks)
		}
		amounts = append(amounts, a)
	}
	if n := f.Games.Plays; n > 0 {
		amounts = append(amounts, amount{figure: p.Int(n), label: p.T("stats.tile.plays"), text: p.N("wrapped.plays", n, p.Int(n))})
	}
	from := func(text, from string) string {
		if from == "" {
			return text
		}
		return p.T("wrapped.from", text, from)
	}
	if len(amounts) > 0 {
		time := wrappedCard{Key: "time", Title: p.T("wrapped.time.title"), Figure: amounts[0].figure, Line: from(amounts[0].label, amounts[0].from)}
		var rest []string
		for _, a := range amounts[1:] {
			rest = append(rest, from(a.text, a.from))
		}
		if len(rest) > 0 {
			time.Details = []wrappedLine{{Text: strings.Join(rest, " · ")}}
		}
		cards = append(cards, time)
	}

	// The months: the busiest, over the columns. When the months after it
	// match it, it opened a run of them.
	if b, totals := f.Busiest, f.MonthCounts.Totals; b > 0 && b <= len(totals) {
		n := totals[b-1] // #nosec G602 -- b is checked to be 1..len(totals) above
		months := wrappedCard{Key: "months", Title: p.T("stats.months"), Figure: capitalize(p.T(fmt.Sprintf("month.long.%d", b))),
			Line: p.N("wrapped.months.line", n), Months: f.Months}
		end := b
		for end < 12 && totals[end] == n {
			end++
		}
		if end > b {
			months.Line = p.N("wrapped.months.run", n, p.T(fmt.Sprintf("month.of_long.%d", end)))
		}
		var tied []string
		for m := end + 1; m <= 12; m++ {
			if totals[m-1] == n {
				tied = append(tied, p.T(fmt.Sprintf("month.of_long.%d", m)))
			}
		}
		if len(tied) > 0 {
			months.Details = append(months.Details, wrappedLine{Text: p.N("wrapped.months.tied", len(tied), andList(p, tied))})
		}
		if u := f.MonthCounts.Undated; u > 0 {
			months.Details = append(months.Details, wrappedLine{Text: p.N("stats.undated", u, y)})
		}
		cards = append(cards, months)
	}

	// The streak, over the year's weeks.
	if st := f.Streak; st.Weeks > 0 {
		from := p.T(fmt.Sprintf("month.of.%d", st.FromM))
		span := p.T("stats.streak_span", from, st.FromD, p.T(fmt.Sprintf("month.of.%d", st.ToM)), st.ToD)
		if st.Going {
			span = p.T("stats.streak_going", from, st.FromD)
		}
		strip := newWrappedStrip(p, f.streak, y, capitalize(span))
		cards = append(cards, wrappedCard{Key: "streak", Title: p.T("stats.tile.streak"), Figure: p.N("stats.weeks", st.Weeks),
			Line: p.T("wrapped.streak.line"), Details: []wrappedLine{{Text: p.T("wrapped.streak.weeks", strip.Logged, strip.N)}},
			Strip: &strip})
	}

	// Scores: the average over how they spread, the 9s and 10s, and the
	// types kindest and toughest.
	if f.scores.Scored >= minRecommendScored {
		scores := wrappedCard{Key: "scores", Title: p.T("wrapped.scores.title"), Figure: p.Number(f.scores.Average),
			Line: p.N("wrapped.scores.line", f.scores.Scored), Spread: f.Spread}
		if high := f.scores.Spread[8] + f.scores.Spread[9]; high > 0 {
			scores.Details = append(scores.Details, wrappedLine{Text: p.N("wrapped.scores.high", high)})
		}
		if ts := f.TypeScores; len(ts) > 1 { //nomutant:conditionals-boundary one type is both kindest and toughest, which the next test drops
			hi, lo := ts[0], ts[len(ts)-1]
			if hi.Average > lo.Average {
				scores.Details = append(scores.Details, wrappedLine{Text: p.T("wrapped.scores.kinds",
					lower(typ(hi.Type)), p.Number(hi.Average), lower(typ(lo.Type)), p.Number(lo.Average))})
			}
		}
		cards = append(cards, scores)
	}

	// People: who the year was shared with most, with the next two by
	// them, and how many were new.
	if len(f.Companions) > 0 {
		top := f.Companions[0]
		people := wrappedCard{Key: "people", Title: p.T("wrapped.people.title"), Figure: top.Name, Names: true,
			FigureURL: s.companionURL(top.PersonID, y), Line: p.N("wrapped.people.line", top.Times)}
		if hide {
			people.Figure, people.Line = p.N("stats.times", top.Times), p.T("wrapped.people.hidden", initials(top.Name))
		}
		var kinds []string
		for _, t := range top.ByType {
			kinds = append(kinds, count(t.Type, t.Count))
		}
		if len(kinds) > 1 && !hide {
			people.Line = p.N("wrapped.people.with", top.Times, andList(p, kinds))
		}
		if n := len(f.NewPeople); n > 0 {
			people.Details = append(people.Details, wrappedLine{Text: p.N("wrapped.people.new", n)})
		}
		for _, c := range f.Companions[:min(3, len(f.Companions))] {
			who := wrappedPerson{ID: c.PersonID, Name: name(c.Name), Note: p.N("stats.times", c.Times)}
			if !hide {
				who.Photo = f.Photos[c.PersonID]
			}
			people.People = append(people.People, who)
		}
		cards = append(cards, people)
	}

	// The first and the latest things finished, and the days between.
	if b := f.Bookends; b.First.EntryID != 0 {
		ends := wrappedCard{Key: "bookends", Title: p.T("wrapped.bookends.title")}
		pass := func(id string, rp store.RecentPass) {
			ends.Covers = append(ends.Covers, wrappedCover{EntryID: rp.EntryID, Title: rp.Title, Type: rp.Type, CoverPath: rp.CoverPath,
				Kicker: p.T("wrapped.on", p.T(id), rp.Finished.Day(), p.T(fmt.Sprintf("month.of.%d", rp.Finished.Month()))), Caption: passTitle(rp)})
		}
		pass("wrapped.first", b.First)
		if b.Last.ID != b.First.ID {
			pass("wrapped.latest", b.Last)
		}
		if b.Last.Finished != b.First.Finished {
			month := func(d fuzzy.Date) string { return p.T(fmt.Sprintf("month.of_long.%d", d.Month())) }
			ends.Line = p.T("wrapped.bookends.line", b.First.Finished.Day(), month(b.First.Finished), b.Last.Finished.Day(), month(b.Last.Finished))
		}
		cards = append(cards, ends)
	}

	// The best of the year: each type's top title.
	var best []wrappedCover
	for _, t := range f.Top {
		if len(t.Rows) > 0 && len(best) < 6 {
			r := t.Rows[0]
			best = append(best, wrappedCover{EntryID: r.EntryID, Title: r.Title, Type: r.Type, CoverPath: r.CoverPath,
				Kicker: p.T("type." + t.Type), Caption: r.Title})
		}
	}
	if len(best) > 0 {
		cards = append(cards, wrappedCard{Key: "best", Title: p.T("stats.best_of", y), Line: p.T("wrapped.best.line"), Covers: best})
	}

	// The recap: the best covers bare, and the headline numbers.
	end := wrappedCard{Key: "end", Title: p.T("wrapped.end.title", y), Line: p.T("wrapped.end.line"), End: true}
	for _, c := range best[:min(5, len(best))] {
		c.Kicker, c.Caption = "", ""
		end.Covers = append(end.Covers, c)
	}
	fact := func(id, value string) { end.Facts = append(end.Facts, wrappedFact{Label: p.T(id), Value: value}) }
	if f.Total > 0 {
		fact("wrapped.fact.titles", p.Int(f.Total))
	}
	if watched > 0 {
		fact("wrapped.fact.hours", p.Int(watched))
	}
	if len(f.ByType) > 0 {
		fact("wrapped.fact.mostly", typ(f.ByType[0].Type))
	}
	if f.Busiest > 0 {
		fact("wrapped.fact.busiest", capitalize(p.T(fmt.Sprintf("month.long.%d", f.Busiest))))
	}
	if f.Streak.Weeks > 0 {
		fact("wrapped.fact.streak", p.N("stats.weeks", f.Streak.Weeks))
	}
	if len(f.Companions) > 0 {
		fact("wrapped.fact.with", name(f.Companions[0].Name))
		end.Names = true
	}
	cards = append(cards, end)

	for i, c := range cards {
		if bg := s.wrappedBackground(p, f, c, i); bg != nil {
			cards[i].bg, cards[i].BgSVG, cards[i].HideChart, cards[i].Ground = bg, bg.SVG(), bg.ShowsChart(), bg.Ground()
			cards[i].Ink = "light"
			if ink := bg.Ink(); int(ink.R)+int(ink.G)+int(ink.B) < 3*128 { //nomutant:conditionals-boundary the inks are ink and cream, far from it
				cards[i].Ink = "dark"
			}
		}
	}
	return cards
}

// newWrappedStrip lays out a year's weeks (st.Logged, cut at today
// for this year) with st's run marked and labelled.
func newWrappedStrip(p *i18n.Printer, st store.Streak, year int, label string) wrappedStrip {
	first := weekOf(time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC))
	week := func(t time.Time) int { return int(weekOf(t).Sub(first).Hours()) / (7 * 24) }
	n := len(st.Logged)
	ws := wrappedStrip{Width: 6 * max(n, 1), From: week(st.From), To: week(st.Last), Label: label, N: n}
	for i, l := range st.Logged {
		w := stripWeek{X: float64(6*i) + 1, H: 3, Class: "empty"}
		switch {
		case i >= ws.From && i <= ws.To:
			w.H, w.Class = 70, "run"
		case l:
			w.H, w.Class = 36, "logged"
		}
		if l {
			ws.Logged++
		}
		w.Y = 100 - w.H
		ws.Weeks = append(ws.Weeks, w)
	}
	for m := 1; m <= 12; m++ {
		i := week(time.Date(year, time.Month(m), 1, 0, 0, 0, 0, time.UTC))
		if i < n {
			ws.Months = append(ws.Months, stripMonth{Week: i, X: float64(6*i) + 3, Month: m, Letter: p.T(fmt.Sprintf("month.initial.%d", m))})
		}
	}
	mid := float64(3 * (ws.From + ws.To + 1))
	ws.LabelX, ws.Anchor = mid, "middle"
	switch {
	case mid < float64(ws.Width)/5:
		ws.LabelX, ws.Anchor = float64(6*ws.From), "start"
	case mid > float64(ws.Width)*4/5:
		ws.LabelX, ws.Anchor = float64(6*ws.To+6), "end"
	}
	return ws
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

// storyCard is a card as storycard draws it: words with no links, and
// covers read from the cover store, over its background.
func (s *server) storyCard(p *i18n.Printer, year int, c wrappedCard) storycard.Card {
	sc := storyLayout(p, year, c)
	if c.bg != nil {
		sc.Background, sc.Ink, sc.Labels = c.bg.Image(storycard.Width, storycard.Height), c.bg.Ink(), c.bg.Labels()
	}
	for i, cv := range c.Covers {
		sc.Covers[i].Image = s.coverImage(cv.CoverPath)
	}
	for i, who := range c.People {
		sc.People[i].Image = s.coverImage(who.Photo)
	}
	return sc
}

// storyLayout is a card's picture without its images or background: all
// that decides where things sit (storycard.ImageSlots). The badge is a
// detail line.
func storyLayout(p *i18n.Printer, year int, c wrappedCard) storycard.Card {
	sc := storycard.Card{Kicker: p.T("wrapped.title", year), Title: c.Title, Footer: "butaca"}
	if storycard.Drawable(c.Figure) {
		sc.Figure = c.Figure
	}
	if storycard.Drawable(c.Line) {
		sc.Line = c.Line
	}
	details := c.Details
	if c.Badge != "" {
		details = append([]wrappedLine{{Text: c.Badge}}, details...)
	}
	for _, d := range details {
		if storycard.Drawable(d.Text) {
			sc.Details = append(sc.Details, d.Text)
		}
	}
	if !c.HideChart {
		for _, ch := range c.Chips {
			sc.Chips = append(sc.Chips, storycard.Chip{Label: ch.Label, Color: typeColors[ch.Type]})
		}
		for _, m := range c.Months {
			col := storycard.Column{Label: p.T(fmt.Sprintf("month.initial.%d", m.Month))}
			for _, seg := range m.Segments {
				col.Segments = append(col.Segments, storycard.Segment{Value: seg.Count, Color: typeColors[seg.Type]})
			}
			sc.Columns = append(sc.Columns, col)
		}
		for _, col := range c.Spread {
			sc.Columns = append(sc.Columns, storycard.Column{Label: strconv.Itoa(col.Score),
				Segments: []storycard.Segment{{Value: col.N, Color: spreadColor(col.Score)}}})
		}
		if st := c.Strip; st != nil {
			strip := &storycard.Strip{From: st.From, To: st.To, Label: st.Label}
			for _, w := range st.Weeks {
				strip.Weeks = append(strip.Weeks, w.Class != "empty")
			}
			for _, m := range st.Months {
				strip.Months = append(strip.Months, storycard.StripMonth{Week: m.Week, Label: m.Letter})
			}
			sc.Strip = strip
		}
	}
	for _, cv := range c.Covers {
		caption := cv.Caption
		if !storycard.Drawable(caption) {
			caption = p.T("type." + cv.Type)
		}
		sc.Covers = append(sc.Covers, storycard.Cover{Kicker: cv.Kicker, Caption: caption, Color: typeColors[cv.Type]})
	}
	for _, f := range c.Facts {
		if storycard.Drawable(f.Value) {
			sc.Facts = append(sc.Facts, storycard.Fact{Label: f.Label, Value: f.Value})
		}
	}
	for _, who := range c.People {
		caption := who.Name
		if !storycard.Drawable(caption) {
			caption = ""
		}
		initial := firstLetter(who.Name)
		if !storycard.Drawable(initial) {
			initial = "?"
		}
		sc.People = append(sc.People, storycard.Person{Initial: initial,
			Color: avatarColors[who.ID%int64(len(avatarColors))], Caption: caption, Note: who.Note})
	}
	return sc
}

// spreadColor is a score's column on a picture: the accent for the 9s
// and 10s, which the card counts, a quiet colour for the rest.
func spreadColor(score int) color.RGBA {
	if score >= 9 {
		return color.RGBA{0xf4, 0x98, 0xa7, 0xff}
	}
	return color.RGBA{0xc9, 0xbf, 0xb5, 0xff}
}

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
