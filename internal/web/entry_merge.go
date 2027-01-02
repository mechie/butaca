package web

import (
	"context"
	"errors"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/store"
)

// Two entries that are the same work, as Library health finds, or Fix match
// or Review matches is told, merge from a page that says which one is kept
// and what moves over from the other, before anything does: a merge can't
// be undone.

// mergeHome is where a merge from Library health starts and ends.
const mergeHome = "/health?show=" + store.HealthTwice

// shownPasses is how many of the passes that move the page names.
const shownPasses = 5

// entryMergeData is the page that merges an entry (From) into another
// (Keep). Swap is the page the other way round, "" when only one can be
// kept. Lines say what moves over, and Notes, after them. Scores are the
// two there are to pick from, for board games (none: nothing to pick),
// and Score the one picked. Matched says that a match picked found the two,
// Review is the import that was under review, 0 in Fix match, and Back is
// where it came from, called BackTo. Here is the page's own address.
type entryMergeData struct {
	Keep, From mergeSide
	Matched    bool
	Review     int64
	Back       string
	BackTo     string
	Here       string
	Swap       string
	Lines      []string
	Notes      string
	Seasons    []mergeSeason // that the user says where they go
	SeasonsOf  []seasonOption
	Walking    bool // either show's seasons are still being found
	Same       []samePass
	Scores     []int
	Score      int
	DropsCover bool
	Plan       string // what the page says, to tell by when it's sent
	Blocked    string // why it can't be done, already in the user's language
}

// mergeSide is one of the two entries, with what's logged on it and its
// score.
type mergeSide struct {
	healthEntry
	Said string
	Row  store.Row
}

// mergeSeason is a season of the entry that goes with something logged,
// and which of the kept show's (SeasonsOf) it goes to, 0 for none.
type mergeSeason struct {
	ID           int64
	Name, Passes string
	To           int64
}

type seasonOption struct {
	ID   int64
	Name string
	Year int
}

// samePass is a pass logged on both, to count once (On) with one of the
// Scores, if they differ. ID is the one that goes, With the one
// kept, and Kept says what else they differ in.
type samePass struct {
	ID     int64
	With   int64
	Said   string
	Kept   string
	On     bool
	Scores []int
	Score  int
}

// mergeURL is the page that merges entry from into entry keep.
func (s *server) mergeURL(keep, from int64) string {
	return s.entryURL(keep) + "/merge?from=" + s.IDs.Encode(from)
}

// matchMergeURL is mergeURL for Fix match of from, which picked keep's work.
func (s *server) matchMergeURL(keep, from int64) string {
	return s.mergeURL(keep, from) + "&match=1"
}

// reviewMergeURL is matchMergeURL for a pick in Review matches, for match,
// with from's seasons going where seasons says (seasonsQuery).
func (s *server) reviewMergeURL(keep, from, match int64, seasons map[int64]int64) string {
	return s.matchMergeURL(keep, from) + "&review=" + s.IDs.Encode(match) + s.seasonsQuery(seasons)
}

// seasonsQuery is the end of a merge's address that has the seasons that
// picks says picked on its page (seasonPicks).
func (s *server) seasonsQuery(picks map[int64]int64) string {
	q := ""
	for _, from := range slices.Sorted(maps.Keys(picks)) {
		switch to := picks[from]; {
		case to > 0:
			q += "&season_" + s.IDs.Encode(from) + "=" + s.IDs.Encode(to)
		case to == 0:
			q += "&season_" + s.IDs.Encode(from) + "=0"
		}
	}
	return q
}

// mergeHere is the address of the page that merges from into keep as the
// form f has it, but for the seasons picked, which are of those there were:
// only Review matches' picks are of all that AniList has.
func (s *server) mergeHere(keep, from int64, f url.Values) string {
	here := s.mergeURL(keep, from)
	if fromMatch(f) {
		here = s.matchMergeURL(keep, from)
	}
	if review := s.formID(f, "review"); review != 0 {
		here += "&review=" + s.IDs.Encode(review) + s.seasonsQuery(s.seasonPicks(f))
	}
	return here
}

func (s *server) entryMergeForm(w http.ResponseWriter, r *http.Request) {
	keep, ok := s.pathID(r, "id")
	from := s.formID(r.URL.Query(), "from")
	if !ok || from == 0 {
		s.notFound(w, r)
		return
	}
	if _, err := s.mergeReview(r.Context(), userID(r), r.URL.Query()); err != nil {
		s.fail(w, r, err)
		return
	}
	m, err := s.mergePreview(r.Context(), userID(r), keep, from, s.seasonPicks(r.URL.Query()), fromMatch(r.URL.Query()))
	if err != nil {
		s.mergeFailed(w, r, keep, from, s.entryURL(keep), err)
		return
	}
	if m.Keep.Work.IsCustom && !m.From.Work.IsCustom {
		seeOther(w, r, s.mergeURL(from, keep)) // the provider's is the one kept
		return
	}
	d, err := s.entryMergeData(r, m, r.URL.Query())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "entry_merge", d.nav(), "merge.entries_title", d)
}

// fromMatch says whether a merge came from a match picked, in Fix match or
// Review matches.
func fromMatch(f url.Values) bool { return f.Get("match") != "" }

// mergeReview is the match under review that the merge came from, one of the
// user's; an empty one for none.
func (s *server) mergeReview(ctx context.Context, userID int64, f url.Values) (store.Match, error) {
	if !f.Has("review") {
		return store.Match{}, nil
	}
	return s.store.Match(ctx, userID, s.formID(f, "review"))
}

// nav is the tab a merge's page is under: Library health's and the review
// queue's.
func (d entryMergeData) nav() string {
	if d.Matched && d.Review == 0 {
		return ""
	}
	return "more"
}

// mergePreview is what merging would do with the seasons going where the
// form says, and the others where they likeliest go.
func (s *server) mergePreview(ctx context.Context, userID, keep, from int64, picks map[int64]int64, matched bool) (store.EntriesMerge, error) {
	preview := s.store.MergeEntriesPreview
	if matched {
		preview = s.store.MergeMatchedPreview
	}
	return likelySeasons(picks, func(picks map[int64]int64) (store.EntriesMerge, error) {
		return preview(ctx, userID, keep, from, picks)
	})
}

// likelySeasons is preview with the seasons it asks about going where the
// form says, and the others where they likeliest go.
func likelySeasons(picks map[int64]int64, preview func(map[int64]int64) (store.EntriesMerge, error)) (store.EntriesMerge, error) {
	m, err := preview(picks)
	if err != nil || !m.Ask {
		return m, err
	}
	likely := match.MapMerged(m)
	for from, to := range picks {
		if to == 0 || slices.ContainsFunc(m.Keep.Seasons, func(w store.Work) bool { return w.ID == to }) {
			likely[from] = to
		}
	}
	return preview(likely)
}

// seasonPicks are the seasons the form says where they go.
func (s *server) seasonPicks(f url.Values) map[int64]int64 {
	picks := map[int64]int64{}
	for name, v := range f {
		if id, ok := strings.CutPrefix(name, "season_"); ok {
			if from, ok := s.IDs.Decode(id); ok {
				to, _ := s.IDs.Decode(v[0])
				if v[0] != "0" && to == 0 {
					to = -1 // none of the kept show's
				}
				picks[from] = to
			}
		}
	}
	return picks
}

// keptSeasons are the seasons of the kept show that the form offered.
func (s *server) keptSeasons(f url.Values) (ids []int64) {
	for _, id := range f["kept_season"] {
		season, _ := s.IDs.Decode(id)
		ids = append(ids, season)
	}
	return ids
}

// entryMergeData is the page for m, with what the form sent, if it's one
// being shown again.
func (s *server) entryMergeData(r *http.Request, m store.EntriesMerge, sent url.Values) (entryMergeData, error) {
	d := entryMergeData{Notes: m.Notes, DropsCover: m.DropsCover, Plan: m.Plan(), Lines: mergeLines(reqCtx(r.Context()).printer, m),
		Matched: fromMatch(sent), Review: s.formID(sent, "review"), Here: s.mergeHere(m.Keep.ID, m.From.ID, sent)}
	p := reqCtx(r.Context()).printer
	switch {
	case d.Review != 0:
		d.Back, d.BackTo = s.reviewURL(d.Review), m.From.Work.Title
	case d.Matched:
		d.Back, d.BackTo = s.entryURL(m.From.ID)+"/match", p.T("rematch.title")
	default:
		d.Back, d.BackTo = mergeHome, p.T("health.title")
	}
	var err error
	if d.Keep, err = s.mergeSide(r, m.Keep, m.KeepPasses, m.KeepPlays); err != nil {
		return d, err
	}
	if d.From, err = s.mergeSide(r, m.From, m.FromPasses, m.FromPlays); err != nil {
		return d, err
	}
	if m.Either && m.Blocked == "" {
		d.Swap = s.mergeURL(m.From.ID, m.Keep.ID)
	}
	if m.Blocked != "" {
		d.Blocked = p.T(m.Blocked, serviceName(p, m.By))
		return d, nil
	}
	if d.Walking, err = s.mergeWalking(r.Context(), m); err != nil || d.Walking {
		return d, err
	}
	if m.Ask {
		d.Seasons, d.SeasonsOf = mergeSeasons(p, m)
	}
	// picked is the score sent in a field, if it's one of the two, else
	// the kept entry's.
	picked := func(field string, scores []int) int {
		if n, err := strconv.Atoi(sent.Get(field)); err == nil && slices.Contains(scores, n) {
			return n
		}
		return scores[0]
	}
	if m.Scores {
		d.Scores = []int{m.Keep.Score, m.From.Score}
		d.Score = picked("score", d.Scores)
	}
	for _, x := range m.Same {
		id := s.IDs.Encode(x.From.ID)
		one := samePass{ID: x.From.ID, With: x.Keep.ID, Said: sameSaid(p, m.Keep, x), Kept: keptSaid(p, x), On: !slices.Contains(sent["pass"], id) || slices.Contains(sent["same"], id)}
		if x.Scores() {
			one.Scores = []int{x.Keep.Score, x.From.Score}
			one.Score = picked("score_"+id, one.Scores)
		}
		d.Same = append(d.Same, one)
	}
	return d, nil
}

// mergeSeasons are the seasons the page asks about, and the kept show's.
func mergeSeasons(p *i18n.Printer, m store.EntriesMerge) (asked []mergeSeason, of []seasonOption) {
	for _, w := range m.Keep.Seasons {
		of = append(of, seasonOption{ID: w.ID, Name: seasonName(p, w, m.Keep.Work), Year: w.ReleaseDate.Year()})
	}
	for _, x := range m.Seasons {
		var passes []string
		for _, ps := range x.Passes {
			passes = append(passes, passSaid(p, "show", ps))
		}
		asked = append(asked, mergeSeason{ID: x.Work.ID, Name: seasonName(p, x.Work, m.From.Work), Passes: strings.Join(passes, "; "), To: x.To})
	}
	return asked, of
}

// mergeWalking says that the seasons to ask about are still being fetched,
// of either show: until then one's numbers aren't final.
func (s *server) mergeWalking(ctx context.Context, m store.EntriesMerge) (bool, error) {
	if !m.Ask || s.Refresh == nil {
		return false, nil
	}
	for _, e := range []store.Entry{m.Keep, m.From} {
		if healthEntryOf(e).Source != "anilist" {
			continue
		}
		if walking, err := s.Refresh.Walking(ctx, e.Work.ID); err != nil || walking {
			return walking, err
		}
	}
	return false, nil
}

// seasonName is a season's number, with the title it has of its own,
// without the show's.
func seasonName(p *i18n.Printer, w, show store.Work) string {
	title := w.Title
	for _, t := range []string{show.Title, show.OriginalTitle} {
		rest := strings.TrimPrefix(title, t)
		if own := strings.TrimLeft(rest, " :·-–"); own == "" || own != rest { // not half a word of it
			title = own
		}
	}
	if w.SortIndex <= 0 {
		return seasonTitle(p, title)
	}
	if w.IsCustom || title == "" || untitledSeason.MatchString(title) {
		return p.T("seasons.short", w.SortIndex)
	}
	return p.T("review.anime.season", w.SortIndex, title)
}

// onSeason puts the season pass x of show e is on, if any, before what's
// said of it.
func onSeason(p *i18n.Printer, e store.Entry, x store.Pass, said string) string {
	for _, w := range e.Seasons {
		if w.ID == x.SeasonID {
			return seasonName(p, w, e.Work) + " · " + said
		}
	}
	return said
}

// mergeSide is entry e as the page shows it.
func (s *server) mergeSide(r *http.Request, e store.Entry, passes []store.Pass, plays int) (mergeSide, error) {
	row, err := s.store.Row(r.Context(), userID(r), e.ID)
	if err != nil {
		return mergeSide{}, err
	}
	p := reqCtx(r.Context()).printer
	side := mergeSide{healthEntry: healthEntryOf(e), Row: row}
	done, seasons := plays, map[int64]bool{}
	for _, x := range passes {
		if x.Status == "done" {
			done++
			if x.SeasonID != 0 {
				seasons[x.SeasonID] = true
			}
		}
	}
	switch {
	case len(seasons) > 0:
		side.Said = p.N("length.seasons", len(seasons))
	case done > 0:
		side.Said = p.N("merge.logged."+e.Work.Type, done)
	case len(passes) > 0:
		side.Said = p.T("status." + passes[0].Status)
	case e.InBacklog:
		side.Said = p.T("badge.backlog")
	}
	return side, nil
}

// sameSaid says when a pass on both was, or what each says, if they
// differ.
func sameSaid(p *i18n.Printer, show store.Entry, x store.SamePass) string {
	a, b := x.Dated()
	said, other := passSaid(p, show.Work.Type, a), passSaid(p, show.Work.Type, b)
	one := onSeason(p, show, x.Keep, said)
	switch {
	case said == other:
		return one
	case a.Status == b.Status && b.When() == "":
		other = p.T("merge.no_date")
	case a.Status == b.Status && a.Started == "" && b.Started == "":
		other = p.Date(b.Finished)
	default:
		r, n := utf8.DecodeRuneInString(other)
		other = string(unicode.ToLower(r)) + other[n:]
	}
	return p.T("merge.in_each", one, other)
}

// passSaid is a pass's status and dates.
func passSaid(p *i18n.Printer, typ string, x store.Pass) string {
	said := p.PassDates(typ, x.Started, x.Finished)
	if x.Status != "done" || said == "" {
		said = strings.TrimSuffix(p.T("status."+x.Status)+" · "+said, " · ")
	}
	return said
}

// keptSaid is what the kept one of two passes says and what the other
// said instead, where they differ in more than dates and score, "" if
// they don't: a merge keeps no trace of the other's.
func keptSaid(p *i18n.Printer, x store.SamePass) string {
	hours := func(h float64) string {
		if h == 0 {
			return ""
		}
		return runtime(p, int(math.Round(h*60)))
	}
	k, f := x.Keep, x.From
	var kept, not []string
	on := func(service, platform string) string {
		return strings.Trim(fieldValue(p, fieldService, service)+" · "+platform, " ·")
	}
	service, platform := x.Store()
	store := on(service, platform)
	if (f.Service == "" || f.Service == service) && (f.Platform == "" || f.Platform == platform) {
		store = "" // nothing of the other's is lost
	}
	for _, v := range [][2]string{{hours(k.Hours), hours(f.Hours)}, {store, on(f.Service, f.Platform)},
		{fieldValue(p, fieldFormat, k.Format), fieldValue(p, fieldFormat, f.Format)},
		{fieldValue(p, fieldCompletion, k.Completion), fieldValue(p, fieldCompletion, f.Completion)},
		{k.Progress, f.Progress}, {k.Venue, f.Venue}, {k.City, f.City}, {k.Performers, f.Performers}} {
		if v[0] != "" && v[1] != "" && v[0] != v[1] {
			kept, not = append(kept, v[0]), append(not, v[1])
		}
	}
	if len(kept) == 0 {
		return ""
	}
	return p.T("merge.kept", strings.Join(kept, " · "), strings.Join(not, " · "))
}

// mergeLines are what moves over from the entry that goes, a line each,
// the passes on both and on the seasons asked about aside. Its notes, whose
// line is the last, follow.
func mergeLines(p *i18n.Printer, m store.EntriesMerge) []string {
	var lines []string
	passes := 0
	for _, x := range m.FromPasses {
		if x.SeasonID != 0 && m.Ask || slices.ContainsFunc(m.Same, func(y store.SamePass) bool { return y.From.ID == x.ID }) {
			continue
		}
		if passes++; passes > shownPasses {
			continue
		}
		lines = append(lines, onSeason(p, m.From, x, passSaid(p, m.From.Work.Type, x)))
	}
	if passes > shownPasses {
		lines = append(lines, p.N("merge.more", passes-shownPasses))
	}
	if m.FromPlays > 0 {
		lines = append(lines, p.N("count.plays", m.FromPlays))
	}
	if m.Score != 0 {
		lines = append(lines, p.T("merge.score", m.Score))
	}
	if m.NewSeasons > 0 {
		lines = append(lines, p.N("length.seasons", m.NewSeasons))
	}
	if len(m.Counted) > 0 {
		lines = append(lines, p.T("merge.counted", andList(p, yearList(m.Counted))))
	}
	if len(m.Recommenders) > 0 {
		lines = append(lines, p.T("library.chip_recommended", andList(p, m.Recommenders)))
	}
	if len(m.Tags) > 0 {
		lines = append(lines, p.T("merge.tags", strings.Join(m.Tags, ", ")))
	}
	if len(m.Collections) > 0 {
		lines = append(lines, p.T("merge.collections", strings.Join(m.Collections, ", ")))
	}
	if len(m.Owned) > 0 {
		var names []string
		for _, v := range m.Owned {
			names = append(names, serviceName(p, v))
		}
		lines = append(lines, p.T("merge.owned", andList(p, names)))
	}
	if m.Backlog {
		lines = append(lines, p.T("merge.backlog"))
	}
	if len(m.Ranked) > 0 {
		lines = append(lines, p.T("merge.ranked", andList(p, yearList(m.Ranked))))
	}
	if m.Cover {
		lines = append(lines, p.T("merge.cover"))
	}
	if d := m.Details.ReleaseDate; d != "" {
		lines = append(lines, p.T("work.release_date")+": "+p.Date(d))
	}
	if t := m.Details.OriginalTitle; t != "" {
		lines = append(lines, p.T("work.original_title")+": "+t)
	}
	if g := genreLinks(p, m.Details.Genres); len(g) > 0 {
		var names []string
		for _, x := range g {
			names = append(names, x.Name)
		}
		lines = append(lines, p.T("genre.list")+": "+strings.Join(names, ", "))
	}
	for _, v := range store.Services {
		if _, ok := m.Details.ExternalIDs[v]; ok {
			lines = append(lines, p.T("merge.link", serviceName(p, v)))
		}
	}
	if m.Notes != "" {
		notes := "merge.your_notes"
		if m.Keep.Notes != "" {
			notes = "merge.your_notes_after"
		}
		lines = append(lines, p.T(notes))
	}
	if len(lines) == 0 && !m.Ask && len(m.Same) == 0 && !m.Scores {
		lines = append(lines, p.T("merge.nothing"))
	}
	return lines
}

func yearList(list []int) []string {
	var out []string
	for _, y := range list {
		out = append(out, strconv.Itoa(y))
	}
	return out
}

func (s *server) entryMerge(w http.ResponseWriter, r *http.Request) {
	ctx, u, f := r.Context(), userID(r), r.PostForm
	keep, ok := s.pathID(r, "id")
	from := s.formID(f, "from")
	if !ok || from == 0 {
		s.notFound(w, r)
		return
	}
	picks, matched := s.seasonPicks(f), fromMatch(f)
	home := mergeHome
	if matched {
		home = s.entryURL(keep)
	}
	review, err := s.mergeReview(ctx, u, f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if review.ID != 0 {
		if home, err = s.nextReviewURL(ctx, u, review.ID); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	m, err := s.mergePreview(ctx, u, keep, from, picks, matched)
	if err != nil {
		s.mergeFailed(w, r, keep, from, home, err)
		return
	}
	if walking, err := s.mergeWalking(ctx, m); err != nil || walking {
		if err != nil {
			s.fail(w, r, err)
			return
		}
		seeOther(w, r, s.mergeHere(keep, from, f)) // which waits for the seasons
		return
	}
	in := store.MergeChoices{Plan: f.Get("plan"), Once: map[int64]int{}, With: map[int64]int64{}, Seasons: picks, KeepSeasons: s.keptSeasons(f),
		Source: healthEntryOf(m.Keep).Source, Matched: matched}
	in.Score, _ = strconv.Atoi(f.Get("score"))
	for _, id := range f["pass"] {
		pass, _ := s.IDs.Decode(id)
		in.With[pass], _ = s.IDs.Decode(f.Get("with_" + id))
		if slices.Contains(f["same"], id) {
			in.Once[pass], _ = strconv.Atoi(f.Get("score_" + id))
		} else {
			in.Apart = append(in.Apart, pass)
		}
	}
	res, err := s.store.MergeEntries(ctx, u, keep, from, in)
	if err != nil {
		var v *store.ValidationError
		if !errors.As(err, &v) {
			s.mergeFailed(w, r, keep, from, home, err)
			return
		}
		// What it was refused for may have come after m was read.
		m, merr := s.mergePreview(ctx, u, keep, from, picks, matched)
		if merr != nil {
			s.mergeFailed(w, r, keep, from, home, merr)
			return
		}
		d, derr := s.entryMergeData(r, m, f)
		if derr != nil {
			s.fail(w, r, derr)
			return
		}
		s.formError(w, r, err, "entry_merge", &page{Nav: d.nav(), Title: "merge.entries_title", Data: d})
		return
	}
	if res.DroppedCover != "" && s.Covers != nil {
		if err := s.Covers.Remove(res.DroppedCover); err != nil {
			s.Log.Error("removing the merged work's cover", "entry", from, "err", err)
		}
	}
	pr := reqCtx(ctx).printer
	var said []string
	if res.Moved > 0 {
		moved := "toast.passes_moved"
		if res.Entry.Work.Type == "board_game" {
			moved = "toast.plays_moved"
		}
		said = append(said, pr.N(moved, res.Moved))
	}
	if res.Once > 0 {
		said = append(said, pr.N("toast.counted_once", res.Once))
	}
	s.setToast(w, toast{Msg: "toast.merged_twice", Title: res.Entry.Work.Shown(), Summary: strings.Join(said, " · ")})
	seeOther(w, r, home)
}

// mergeFailed answers a merge, or its page, that failed with err: pressed
// twice, the second finds it done, and goes home as the first. Two of
// AniList's that turn out to be one show are one entry by then.
func (s *server) mergeFailed(w http.ResponseWriter, r *http.Request, keep, from int64, home string, err error) {
	if errors.Is(err, store.ErrNotFound) {
		if into, merr := s.store.MergedInto(r.Context(), userID(r), from); merr == nil && into == keep {
			seeOther(w, r, home)
			return
		}
		if into, merr := s.store.MergedInto(r.Context(), userID(r), keep); merr == nil && into == from {
			seeOther(w, r, s.entryURL(from))
			return
		}
	}
	s.fail(w, r, err)
}
