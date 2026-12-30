package web

import (
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
)

// Two entries that Library health finds are the same work merge from a
// page that says which one is kept and what moves over from the other,
// before anything does: a merge can't be undone.

// mergeHome is where a merge starts and ends.
const mergeHome = "/health?show=" + store.HealthTwice

// shownPasses is how many of the passes that move the page names.
const shownPasses = 5

// entryMergeData is the page that merges an entry (From) into another
// (Keep). Swap is the page the other way round, "" when only one can be
// kept. Lines say what moves over, and Notes, after them. Scores are the
// two there are to pick from, for board games (none: nothing to pick),
// and Score the one picked.
type entryMergeData struct {
	Keep, From mergeSide
	Swap       string
	Lines      []string
	Notes      string
	Same       []samePass
	Scores     []int
	Score      int
	DropsCover bool
	Blocked    string // why it can't be done, already in the user's language
}

// mergeSide is one of the two entries, with what's logged on it and its
// score.
type mergeSide struct {
	healthEntry
	Said string
	Row  store.Row
}

// samePass is a pass logged on both, to count once (On) with one of the
// Scores, if they differ. ID is the one that goes, and Kept says what
// else they differ in.
type samePass struct {
	ID     int64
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

func (s *server) entryMergeForm(w http.ResponseWriter, r *http.Request) {
	keep, ok := s.pathID(r, "id")
	from := s.formID(r.URL.Query(), "from")
	if !ok || from == 0 {
		s.notFound(w, r)
		return
	}
	m, err := s.store.MergeEntriesPreview(r.Context(), userID(r), keep, from)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if m.Keep.Work.IsCustom && !m.From.Work.IsCustom {
		seeOther(w, r, s.mergeURL(from, keep)) // the provider's is the one kept
		return
	}
	d, err := s.entryMergeData(r, m)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "entry_merge", "more", "merge.entries_title", d)
}

// entryMergeData is the page for m, with what the form sent, if it's one
// being shown again.
func (s *server) entryMergeData(r *http.Request, m store.EntriesMerge) (entryMergeData, error) {
	d := entryMergeData{Notes: m.Notes, DropsCover: m.DropsCover, Lines: mergeLines(reqCtx(r.Context()).printer, m)}
	p := reqCtx(r.Context()).printer
	var err error
	if d.Keep, err = s.mergeSide(r, m.Keep, m.KeepPasses, m.KeepPlays); err != nil {
		return d, err
	}
	if d.From, err = s.mergeSide(r, m.From, m.FromPasses, m.FromPlays); err != nil {
		return d, err
	}
	if m.Either {
		d.Swap = s.mergeURL(m.From.ID, m.Keep.ID)
	}
	if m.Blocked != "" {
		by := seasonTitle(p, m.By)
		if m.Blocked == "merge.two_games" {
			by = serviceName(p, m.By)
		}
		d.Blocked = p.T(m.Blocked, by)
		return d, nil
	}
	sent := r.PostForm // nil when the page is opened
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
		one := samePass{ID: x.From.ID, Said: sameSaid(p, m.Keep.Work.Type, x), Kept: keptSaid(p, x), On: !slices.Contains(sent["pass"], id) || slices.Contains(sent["same"], id)}
		if x.Scores() {
			one.Scores = []int{x.Keep.Score, x.From.Score}
			one.Score = picked("score_"+id, one.Scores)
		}
		d.Same = append(d.Same, one)
	}
	return d, nil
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
func sameSaid(p *i18n.Printer, typ string, x store.SamePass) string {
	a, b := x.Dated()
	said, other := passSaid(p, typ, a), passSaid(p, typ, b)
	one := said
	if a.SeasonID != 0 {
		one = seasonTitle(p, x.Keep.SeasonTitle) + " · " + said
	}
	switch {
	case said == other:
		return p.T("merge.in_both", one)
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
// the passes on both aside. Its notes, whose line is the last, follow.
func mergeLines(p *i18n.Printer, m store.EntriesMerge) []string {
	var lines []string
	passes := 0
	for _, x := range m.FromPasses {
		if slices.ContainsFunc(m.Same, func(y store.SamePass) bool { return y.From.ID == x.ID }) {
			continue
		}
		if passes++; passes > shownPasses {
			continue
		}
		said := passSaid(p, m.From.Work.Type, x)
		if x.SeasonID != 0 {
			said = seasonTitle(p, x.SeasonTitle) + " · " + said
		}
		lines = append(lines, said)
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
	if m.Notes != "" {
		notes := "merge.your_notes"
		if m.Keep.Notes != "" {
			notes = "merge.your_notes_after"
		}
		lines = append(lines, p.T(notes))
	}
	if len(lines) == 0 && len(m.Same) == 0 && !m.Scores {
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
	m, err := s.store.MergeEntriesPreview(ctx, u, keep, from)
	if err != nil {
		s.mergeFailed(w, r, keep, from, err)
		return
	}
	in := store.MergeChoices{Once: map[int64]int{}, Source: healthEntryOf(m.Keep).Source}
	in.Score, _ = strconv.Atoi(f.Get("score"))
	for _, id := range f["pass"] {
		pass, _ := s.IDs.Decode(id)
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
			s.mergeFailed(w, r, keep, from, err)
			return
		}
		d, derr := s.entryMergeData(r, m)
		if derr != nil {
			s.fail(w, r, derr)
			return
		}
		s.formError(w, r, err, "entry_merge", &page{Nav: "more", Title: "merge.entries_title", Data: d})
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
	seeOther(w, r, mergeHome)
}

// mergeFailed answers a merge that failed with err: pressed twice, the
// second finds it done.
func (s *server) mergeFailed(w http.ResponseWriter, r *http.Request, keep, from int64, err error) {
	if errors.Is(err, store.ErrNotFound) {
		if into, merr := s.store.MergedInto(r.Context(), userID(r), from); merr == nil && into == keep {
			seeOther(w, r, mergeHome)
			return
		}
	}
	s.fail(w, r, err)
}
