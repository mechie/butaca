package store

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
)

// Row is one entry in a list, from v_library.
type Row struct {
	EntryID      int64
	Type         string
	Title        string
	ReleaseYear  int
	Status       string // "" = no passes
	Ongoing      bool
	Score        float64 // 0 = none; a year's lists hold the score in that year
	NoScore      bool    // unscored by choice: something declined, nothing left to rate
	InBacklog    bool
	PassCount    int
	Repeated     bool
	FirstYear    int
	LastYear     int
	LastFinished fuzzy.Date
	SeasonsTotal int
	SeasonsDone  int
	WholeShow    bool // shows: a pass on the whole show, not on a season
	Recommenders string
	Companions   string
	Tags         string
	Notes        string
	// For the home screen's quick actions: the latest pass.
	PassID    int64
	CoverPath string
	// SeriesNumber is a collection entry's number in its provider series
	// ("2.5"), on a shared collection's page.
	SeriesNumber string
	Length       Length
	Medal        bool // a game taken to 100% (medalSQL)
}

// localTitle is the SQL for the work's title (alias: works or v_library)
// in the viewer's language (i18n.LangFrom), or NULL when it has none
// there. Building it by concatenation is safe: alias is a constant from
// the caller, and the language is always one of i18n.Locales().
func localTitle(ctx context.Context, alias string) string {
	lang := i18n.LangFrom(ctx)
	if lang == i18n.Default {
		return "NULL"
	}
	return alias + ".titles ->> '$." + lang + "'"
}

// shownTitle is the SQL for the title the viewer sees: localTitle, else
// the canonical one. Lists show and sort by it.
func shownTitle(ctx context.Context, alias string) string {
	if i18n.LangFrom(ctx) == i18n.Default {
		return alias + ".title"
	}
	return "coalesce(" + localTitle(ctx, alias) + ", " + alias + ".title)"
}

// byTitle orders by the shown title, ignoring case.
func byTitle(ctx context.Context, alias string) string {
	return shownTitle(ctx, alias) + " COLLATE NOCASE"
}

func rowColumns(ctx context.Context) string {
	return scoredColumns(ctx, "l.score")
}

// yearRows is the FROM clause of rows scored as in one year (the first
// argument): v_library l with v_year_score ys.
const yearRows = ` FROM v_library l LEFT JOIN v_year_score ys ON ys.entry_id = l.entry_id AND ys.year = ?`

// noScore says whether the entry of v_library l is unscored by choice.
const noScore = `l.score IS NULL AND iif(l.type = 'board_game',
		(SELECT score_declined FROM library_entries WHERE id = l.entry_id),
		coalesce((SELECT min(score_declined) FROM v_passes WHERE entry_id = l.entry_id AND status IN ('done', 'dropped')), 0))`

// scoredColumns is rowColumns with the score taken from score.
func scoredColumns(ctx context.Context, score string) string {
	return `l.entry_id, l.type, ` + shownTitle(ctx, "l") + `, coalesce(l.release_year, 0), coalesce(l.status, ''), l.ongoing,
	coalesce(` + score + `, 0), ` + noScore + `, l.in_backlog, l.pass_count, l.repeated, coalesce(l.first_year, 0), coalesce(l.last_year, 0),
	coalesce(l.last_finished, ''), coalesce(l.seasons_total, 0), coalesce(l.seasons_done, 0),
	coalesce(l.recommenders, ''), coalesce(l.companions, ''), coalesce(l.tags, ''), coalesce(l.notes, ''),
	coalesce((SELECT pass_id FROM v_latest_pass lp WHERE lp.entry_id = l.entry_id), 0),
	coalesce((SELECT cover_path FROM works cw WHERE cw.id = l.work_id), ''),
	l.type = 'show' AND EXISTS (SELECT 1 FROM v_passes wp WHERE wp.entry_id = l.entry_id AND wp.season_work_id IS NULL),
	` + lengthOf("l.work_id") + `, ` + medalSQL("l.entry_id", "l.type")
}

func scanRow(r scanner) (Row, error) {
	var x Row
	var last string
	err := r.Scan(&x.EntryID, &x.Type, &x.Title, &x.ReleaseYear, &x.Status, &x.Ongoing, &x.Score, &x.NoScore, &x.InBacklog,
		&x.PassCount, &x.Repeated, &x.FirstYear, &x.LastYear, &last, &x.SeasonsTotal, &x.SeasonsDone,
		&x.Recommenders, &x.Companions, &x.Tags, &x.Notes, &x.PassID, &x.CoverPath, &x.WholeShow,
		&x.Length.Minutes, &x.Length.Episodes, &x.Length.Aired, &x.Medal)
	x.LastFinished = fuzzy.Date(last)
	return x, err
}

// SeasonProgress says whether a show's "n of N seasons" means something:
// it has seasons, and not only whole-show passes (whose seasons would
// count as none done).
func (x Row) SeasonProgress() bool {
	return x.SeasonsTotal > 0 && (x.SeasonsDone > 0 || !x.WholeShow)
}

// None, as a Filter's Format, Service, Platform, Completion or City, asks
// for the entries with a pass that lacks one, of the types that have it.
// Typed in one of those that are free text, it says the same.
const None = "none"

// noText is a condition on a free text field of a pass: empty (an import
// can leave a blank), or None.
func noText(field string) string {
	return "coalesce(nullif(" + field + ", ''), '" + None + "') = '" + None + "' COLLATE NOCASE"
}

// Filter narrows the library. Zero values don't filter.
type Filter struct {
	Types        []string
	Statuses     []string // pass statuses or "backlog", any of them
	YearFrom     int      // consumed in (v_entry_years)
	YearTo       int
	FinishedFrom int // a pass finished in
	FinishedTo   int
	NoFinish     bool // a pass finished or given up on with no date
	ScoreMin     int
	ScoreMax     int
	Scores       ScoreFilter
	Format       string
	Service      string   // of Services
	Owned        []string // on any of these services; None: on none
	Platform     string
	City         string // live events
	HoursMin     float64
	NoHours      bool   // games finished or given up on with no hours
	Completion   string // games
	TagID        int64
	Recommender  int64    // person
	Companion    int64    // person
	Genres       []string // all of them (GenreIDs)
	HasNotes     bool
	Repeated     bool
	OpenSeasons  bool // shows with a season started and never finished
	Query        string
	Sort         string // one of Sorts
	Desc         bool
	Window       Window // the rows to return; counts ignore it
}

var Sorts = []string{"score", "title", "finished", "year", "added", "type", "length"}

// SortsUp are the sorts that read best ascending: titles A–Z, shortest
// first.
var SortsUp = []string{"title", "length"}

// hasPass is a condition on a v_library row l: one of its passes p matches cond.
func hasPass(cond string) string {
	return "EXISTS (SELECT 1 FROM v_passes p WHERE p.entry_id = l.entry_id AND " + cond + ")"
}

// Library returns the user's entries matching f, f.Window of them.
func (s *Store) Library(ctx context.Context, userID int64, f Filter) ([]Row, error) {
	where, args := libraryWhere(userID, f)
	dir, nulls := "DESC", "NULLS LAST"
	if !f.Desc {
		dir = "ASC"
	}
	var order string
	switch f.Sort {
	case "title":
		order = byTitle(ctx, "l") + " " + dir
	case "finished":
		order = "l.last_finished " + dir + " " + nulls
	case "year":
		order = "l.last_year " + dir + " " + nulls
	case "added":
		order = "l.added_at " + dir
	case "length":
		order = "(SELECT minutes FROM works lw WHERE lw.id = l.work_id) " + dir + " " + nulls
	case "type":
		// Grouped in the types' own order, best first within each.
		order = typeOrder("l.type") + ", l.score DESC NULLS LAST"
	default:
		order = "l.score " + dir + " " + nulls
	}
	// The window is picked on the sort keys alone, and only its rows get
	// the rest of their columns, which cost far more than the keys.
	limit, largs := f.Window.sql()
	order += `, ` + byTitle(ctx, "l") + `, l.entry_id`
	q := `WITH page AS MATERIALIZED (SELECT l.entry_id FROM v_library l WHERE ` + where + ` ORDER BY ` + order + limit + `)
		SELECT ` + rowColumns(ctx) + ` FROM v_library l WHERE l.entry_id IN page ORDER BY ` + order
	return queryList(ctx, s.q(ctx), scanRow, q, append(args, largs...)...)
}

// LibraryCounts counts the user's entries matching f, by type.
func (s *Store) LibraryCounts(ctx context.Context, userID int64, f Filter) (map[string]int, error) {
	where, args := libraryWhere(userID, f)
	type count struct {
		typ string
		n   int
	}
	rows, err := queryList(ctx, s.q(ctx), func(r scanner) (count, error) {
		var c count
		return c, r.Scan(&c.typ, &c.n)
	}, `SELECT l.type, count(*) FROM v_library l WHERE `+where+` GROUP BY l.type`, args...)
	out := map[string]int{}
	for _, c := range rows {
		out[c.typ] = c.n
	}
	return out, err
}

// libraryWhere is the condition on v_library l picking the user's
// entries that match f, and its arguments.
func libraryWhere(userID int64, f Filter) (string, []any) {
	where := []string{"l.user_id = ?"}
	args := []any{userID}
	add := func(cond string, a ...any) {
		where = append(where, cond)
		args = append(args, a...)
	}
	var types []string
	for _, t := range f.Types {
		if slices.Contains(WorkTypes, t) {
			types = append(types, t)
		}
	}
	if len(types) > 0 {
		a := make([]any, len(types))
		for i, t := range types {
			a[i] = t
		}
		add("l.type IN ("+placeholders(len(types))+")", a...)
	}
	var statuses []string
	var statusArgs []any
	for _, st := range f.Statuses {
		switch {
		case st == "backlog":
			statuses = append(statuses, "l.in_backlog = 1")
		case slices.Contains(Statuses, st):
			statuses = append(statuses, "(l.entry_id IN "+withPassStatus+" AND l.status = ?)")
			statusArgs = append(statusArgs, userID, st, st)
		}
	}
	if len(statuses) > 0 {
		add("("+strings.Join(statuses, " OR ")+")", statusArgs...)
	}
	if f.YearFrom != 0 || f.YearTo != 0 {
		add("l.entry_id IN (SELECT entry_id FROM v_entry_years WHERE user_id = ? AND year BETWEEN ? AND ?)", userID, yearOr(f.YearFrom, 0), yearOr(f.YearTo, 9999))
	}
	if f.FinishedFrom != 0 || f.FinishedTo != 0 {
		add(hasPass("p.finished_year BETWEEN ? AND ?"),
			yearOr(f.FinishedFrom, 0), yearOr(f.FinishedTo, 9999))
	}
	if f.NoFinish {
		// Board games have plays; a pass one has shows nowhere.
		add("l.type <> 'board_game' AND " + hasPass("p.status IN ('done', 'dropped') AND p.finished IS NULL"))
	}
	if f.ScoreMin != 0 {
		add("l.score >= ?", f.ScoreMin)
	}
	if f.ScoreMax != 0 {
		add("l.score <= ?", f.ScoreMax)
	}
	switch f.Scores {
	case Unscored:
		add("l.score IS NULL AND l.pass_count > 0")
	case PendingRating:
		// By pass, as quick rating counts them (rateCards): a show with a
		// score can have a season left to rate.
		add("(l.type <> 'board_game' AND " + hasPass("p.status IN ('done', 'dropped') AND p.score IS NULL AND p.score_declined = 0") + `
			OR l.type = 'board_game' AND EXISTS (SELECT 1 FROM library_entries e JOIN plays pl ON pl.entry_id = e.id AND pl.deleted_at IS NULL
				WHERE e.id = l.entry_id AND e.score IS NULL AND e.score_declined = 0))`)
	}
	if f.Format == None {
		add("l.type NOT IN ('game', 'board_game') AND " + hasPass(noText("p.format")))
	} else if f.Format != "" {
		add(hasPass("p.format = ? COLLATE NOCASE"), f.Format)
	}
	if f.Service == None {
		add("l.type = 'game' AND " + hasPass("p.service IS NULL"))
	} else if f.Service != "" {
		add(hasPass("p.service = ?"), f.Service)
	}
	if cond, a := ownedWhere(userID, f.Owned); cond != "" {
		add(cond, a...)
	}
	if f.Platform == None {
		add("l.type = 'game' AND " + hasPass(noText("p.platform")))
	} else if f.Platform != "" {
		add(hasPass("p.platform = ? COLLATE NOCASE"), f.Platform)
	}
	if f.HoursMin > 0 {
		add(hasPass("p.hours >= ?"), f.HoursMin)
	}
	if f.NoHours {
		add("l.type = 'game' AND " + hasPass("p.status IN ('done', 'dropped') AND p.hours IS NULL"))
	}
	if f.Completion == "100%" {
		add(medalSQL("l.entry_id", "l.type"))
	} else if f.Completion == None {
		// A game with the medal is as complete as it gets, marked or not.
		add("l.type = 'game' AND NOT " + medalSQL("l.entry_id", "l.type") + " AND " + hasPass("p.status = 'done' AND p.completion IS NULL"))
	} else if slices.Contains(Completions, f.Completion) {
		add(hasPass("p.completion = ?"), f.Completion)
	}
	if f.City == None {
		add("l.type = 'live_event' AND " + hasPass(noText("p.details ->> 'city'")))
	} else if f.City != "" {
		add(hasPass("p.details ->> 'city' = ? COLLATE NOCASE"), f.City)
	}
	if f.TagID != 0 {
		add("EXISTS (SELECT 1 FROM entry_tags et WHERE et.entry_id = l.entry_id AND et.tag_id = ?)", f.TagID)
	}
	if f.Recommender != 0 {
		add("EXISTS (SELECT 1 FROM recommendations r WHERE r.entry_id = l.entry_id AND r.deleted_at IS NULL AND r.person_id = ?)", f.Recommender)
	}
	if f.Companion != 0 {
		if f.YearFrom != 0 || f.YearTo != 0 {
			// With a year range, the pass with them must fall in it.
			add(`EXISTS (SELECT 1 FROM v_entry_years y JOIN pass_people pp ON pp.pass_id = y.pass_id
				WHERE y.user_id = ? AND y.entry_id = l.entry_id AND pp.person_id = ? AND y.year BETWEEN ? AND ?)`,
				userID, f.Companion, yearOr(f.YearFrom, 0), yearOr(f.YearTo, 9999))
		} else {
			add("EXISTS (SELECT 1 FROM v_passes p JOIN pass_people pp ON pp.pass_id = p.id WHERE p.entry_id = l.entry_id AND pp.person_id = ?)", f.Companion)
		}
	}
	var genres []string
	for _, g := range f.Genres {
		if IsGenre(g) && !slices.Contains(genres, g) {
			genres = append(genres, g)
			add("EXISTS (SELECT 1 FROM works gw, json_each(gw.genres) g WHERE gw.id = l.work_id AND g.value = ?)", g)
		}
	}
	if f.HasNotes {
		add("(l.notes IS NOT NULL OR " + hasPass("p.notes IS NOT NULL") + ")")
	}
	if f.Repeated {
		add("l.repeated")
	}
	if f.OpenSeasons {
		add(hasPass(`p.season_work_id IS NOT NULL
			AND NOT EXISTS (SELECT 1 FROM v_passes q WHERE q.entry_id = p.entry_id AND q.season_work_id = p.season_work_id AND q.status = 'done')`))
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		// Any of the work's titles, whatever the viewer's language.
		add(`(holds(l.title, ?) OR holds(l.original_title, ?)
			OR EXISTS (SELECT 1 FROM json_each(l.titles) WHERE holds(value, ?)))`, q, q, q)
	}
	return strings.Join(where, " AND "), args
}

// ownedWhere is the condition on v_library l for owning a game on any of
// these services, or, with None, on none; "" for no services.
func ownedWhere(userID int64, on []string) (string, []any) {
	var conds []string
	var args []any
	if services := slices.DeleteFunc(slices.Clone(on), func(v string) bool { return !slices.Contains(Services, v) }); len(services) > 0 {
		args = append(args, userID)
		for _, v := range services {
			args = append(args, v)
		}
		conds = append(conds, "l.entry_id IN (SELECT entry_id FROM v_owned WHERE user_id = ? AND service IN ("+placeholders(len(services))+"))")
	}
	if slices.Contains(on, None) {
		conds = append(conds, "l.type = 'game' AND l.entry_id NOT IN (SELECT entry_id FROM v_owned WHERE user_id = ?)")
		args = append(args, userID)
	}
	if len(conds) == 0 {
		return "", nil
	}
	return "(" + strings.Join(conds, " OR ") + ")", args
}

// typeOrder is an ORDER BY term putting col's work types in WorkTypes order.
func typeOrder(col string) string {
	var b strings.Builder
	b.WriteString("CASE " + col)
	for i, t := range WorkTypes {
		fmt.Fprintf(&b, " WHEN '%s' THEN %d", t, i)
	}
	b.WriteString(" END")
	return b.String()
}

func yearOr(y, def int) int {
	if y == 0 {
		return def
	}
	return y
}

// Row returns the library row of one of the user's entries.
func (s *Store) Row(ctx context.Context, userID, entryID int64) (Row, error) {
	row, err := scanRow(s.q(ctx).QueryRowContext(ctx, `SELECT `+rowColumns(ctx)+` FROM v_library l WHERE l.entry_id = ? AND l.user_id = ?`,
		entryID, userID))
	return row, notFound(err)
}

// EntryTitle is an entry's title, as the viewer sees it.
type EntryTitle struct {
	EntryID int64
	Title   string
}

// EntryTitles returns the titles of the user's entries among ids, by title.
func (s *Store) EntryTitles(ctx context.Context, userID int64, ids []int64) ([]EntryTitle, error) {
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	return queryList(ctx, s.q(ctx), func(r scanner) (EntryTitle, error) {
		var e EntryTitle
		return e, r.Scan(&e.EntryID, &e.Title)
	}, `SELECT e.id, `+shownTitle(ctx, "w")+` FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.id IN (SELECT value FROM json_each(?)) AND e.user_id = ? AND e.deleted_at IS NULL
		ORDER BY `+byTitle(ctx, "w")+`, e.id`, string(list), userID)
}

// withPassStatus is the user's entries with a live pass of a status (the
// arguments): only they can have that status, and finding them costs far
// less than working out v_library.status. It reads the user's live
// entries (which library_entries_work indexes) rather than every user's
// passes.
const withPassStatus = `(SELECT p.entry_id FROM passes p JOIN library_entries e ON e.id = p.entry_id
	WHERE e.user_id = ? AND e.deleted_at IS NULL AND p.status = ? AND p.deleted_at IS NULL)`

// InProgress returns what the user is in the middle of: entries whose
// latest pass is in progress, ongoing ones last, by when they were
// started or last played on Steam; of type typ, unless "".
func (s *Store) InProgress(ctx context.Context, userID int64, typ string) ([]Row, error) {
	at, err := s.steamLastPlayed(ctx, userID)
	if err != nil {
		return nil, err
	}
	played := map[int64]any{}
	for entry, t := range at {
		played[entry] = ts(t)
	}
	last, err := json.Marshal(played)
	if err != nil {
		return nil, err
	}
	return queryList(ctx, s.q(ctx), scanRow, `SELECT `+rowColumns(ctx)+` FROM v_library l
		WHERE l.user_id = ? AND l.entry_id IN `+withPassStatus+` AND l.status = ? AND (? = '' OR l.type = ?)
		ORDER BY l.ongoing, (SELECT max(coalesce(p.started, ''), iif(p.status = 'in_progress' AND `+mayBeSteamsSQL+`,
				coalesce(?7 ->> cast(l.entry_id AS TEXT), ''), '')) AS last FROM v_passes p WHERE p.entry_id = l.entry_id ORDER BY last DESC LIMIT 1) DESC, `+byTitle(ctx, "l")+`, l.entry_id`,
		userID, userID, "in_progress", "in_progress", typ, typ, string(last))
}

// HomeTypes returns the types the home screen has anything to show for
// (in progress, in the backlog, or finished or given up), in WorkTypes
// order.
func (s *Store) HomeTypes(ctx context.Context, userID int64) ([]string, error) {
	types, err := queryList(ctx, s.q(ctx), scanOne[string], `SELECT DISTINCT w.type FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND (e.in_backlog = 1
			OR EXISTS (SELECT 1 FROM v_passes p WHERE p.entry_id = e.id AND p.status IN ('in_progress', 'done', 'dropped')))`, userID)
	slices.SortFunc(types, func(a, b string) int {
		return cmp.Compare(slices.Index(WorkTypes, a), slices.Index(WorkTypes, b))
	})
	return types, err
}

// Backlog returns the backlog entries matching f in priority order, the
// rows in w (all of them for the zero Window).
func (s *Store) Backlog(ctx context.Context, userID int64, f BacklogFilter, w Window) ([]BacklogRow, error) {
	cond, args := f.where()
	limit, wargs := w.sql()
	return s.backlogRows(ctx, userID, cond+` ORDER BY l.backlog_rank, l.entry_id`+limit, append(args, wargs...)...)
}

// backlogRows are the backlog's rows (v_library l, works w) under cond.
func (s *Store) backlogRows(ctx context.Context, userID int64, cond string, args ...any) ([]BacklogRow, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (BacklogRow, error) {
		var x BacklogRow
		var err error
		x.Row, err = scanRow(scanTail{r, []any{&x.Sitting}})
		return x, err
	}, `SELECT `+rowColumns(ctx)+`, coalesce(`+SittingSQL("w")+`, 0) FROM v_library l JOIN works w ON w.id = l.work_id
		WHERE l.user_id = ? AND l.in_backlog = 1 AND `+cond, append([]any{userID}, args...)...)
}

// YearBest returns, for each type, the best of what the user consumed in
// year: the first n of the year's ranking for the type if it has one,
// else the n best scored in that year. Rows come by type, best first.
func (s *Store) YearBest(ctx context.Context, userID int64, year, n int) ([]Row, error) {
	// The best are picked on the cheap columns alone, and only they get
	// the rest.
	return queryList(ctx, s.q(ctx), scanRow, `WITH ranked AS MATERIALIZED (`+rankedSQL+`),
		keys AS MATERIALIZED (SELECT l.entry_id, l.type, coalesce(ys.score, 0) AS score, rk.rank, `+shownTitle(ctx, "l")+` AS title
			FROM v_library l LEFT JOIN v_year_score ys ON ys.entry_id = l.entry_id AND ys.year = ?
			LEFT JOIN ranked rk ON rk.entry_id = l.entry_id
			WHERE l.user_id = ? AND l.entry_id IN (SELECT entry_id FROM v_entry_years WHERE user_id = ? AND year = ?)),
		best AS MATERIALIZED (SELECT entry_id, type, score, n FROM (
			SELECT *, row_number() OVER (PARTITION BY type ORDER BY rank IS NULL, rank, score DESC, title COLLATE NOCASE, entry_id) AS n,
				count(rank) OVER (PARTITION BY type) AS ranked
			FROM keys)
			WHERE n <= ? AND (rank IS NOT NULL OR ranked = 0 AND score <> 0))
		SELECT `+scoredColumns(ctx, "best.score")+` FROM best JOIN v_library l ON l.entry_id = best.entry_id
		ORDER BY best.type, best.n`, userID, year, year, userID, userID, year, n)
}

// Years returns the years that have anything in them, newest first.
func (s *Store) Years(ctx context.Context, userID int64) ([]int, error) {
	return queryList(ctx, s.q(ctx), scanOne[int], `SELECT DISTINCT year FROM v_entry_years
		WHERE user_id = ? AND year IS NOT NULL ORDER BY year DESC`, userID)
}

// RecentPass is a pass on the home screen's recent list.
type RecentPass struct {
	Pass
	Title     string
	Type      string
	CoverPath string // the season's, else the work's
}

// Recent returns the user's most recently dated passes, of type typ
// unless "". A board game's score is the game's, or the pass's if that
// has none.
func (s *Store) Recent(ctx context.Context, userID int64, typ string, limit int) ([]RecentPass, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (RecentPass, error) {
		var rp RecentPass
		var started, finished string
		err := r.Scan(&rp.ID, &rp.EntryID, &rp.SeasonTitle, &rp.Status, &started, &finished, &rp.Score, &rp.ScoreDeclined, &rp.Title, &rp.Type, &rp.CoverPath)
		rp.Started, rp.Finished = fuzzy.Date(started), fuzzy.Date(finished)
		return rp, err
	}, `SELECT p.id, p.entry_id, coalesce(s.title, ''), p.status, coalesce(p.started, ''), coalesce(p.finished, ''),
		coalesce(iif(w.type = 'board_game', e.score, NULL), p.score, 0), iif(w.type = 'board_game', e.score_declined, p.score_declined),
		`+shownTitle(ctx, "w")+`, w.type, coalesce(s.cover_path, w.cover_path, '')
		FROM v_passes p JOIN library_entries e ON e.id = p.entry_id JOIN works w ON w.id = p.work_id LEFT JOIN works s ON s.id = p.season_work_id
		WHERE p.user_id = ?1 AND p.status IN ('done', 'dropped') AND (?2 = '' OR w.type = ?2)`+passOrder+` LIMIT ?3`, userID, typ, limit)
}

// PersonEntries returns what a person recommended and what the user
// consumed with them.
func (s *Store) PersonEntries(ctx context.Context, userID, personID int64) (recommended, together []Row, err error) {
	recommended, err = queryList(ctx, s.q(ctx), scanRow, `SELECT `+rowColumns(ctx)+` FROM v_library l
		WHERE l.user_id = ? AND l.entry_id IN (SELECT entry_id FROM recommendations WHERE person_id = ? AND deleted_at IS NULL)
		ORDER BY l.score DESC NULLS LAST, `+byTitle(ctx, "l")+`, l.entry_id`, userID, personID)
	if err != nil {
		return nil, nil, err
	}
	together, err = queryList(ctx, s.q(ctx), scanRow, `SELECT `+rowColumns(ctx)+` FROM v_library l
		WHERE l.user_id = ? AND l.entry_id IN (SELECT p.entry_id FROM v_passes p JOIN pass_people pp ON pp.pass_id = p.id WHERE pp.person_id = ?)
		ORDER BY l.last_year DESC NULLS LAST, `+byTitle(ctx, "l")+`, l.entry_id`, userID, personID)
	return recommended, together, err
}

// Cities returns the live-event cities the user has typed.
func (s *Store) Cities(ctx context.Context, userID int64) ([]string, error) {
	return queryList(ctx, s.q(ctx), scanOne[string], `SELECT DISTINCT details ->> 'city' FROM v_passes WHERE user_id = ? AND details ->> 'city' IS NOT NULL ORDER BY 1 COLLATE NOCASE, 1`, userID)
}

// Formats and Platforms return the distinct values the user has typed,
// for suggestions and filters.
func (s *Store) Formats(ctx context.Context, userID int64) ([]string, error) {
	return s.distinctPassField(ctx, userID, "format")
}

// FormatsOf is the formats typed on passes of one type of work.
func (s *Store) FormatsOf(ctx context.Context, userID int64, typ string) ([]string, error) {
	return queryList(ctx, s.q(ctx), scanOne[string], `SELECT DISTINCT p.format FROM v_passes p JOIN works w ON w.id = p.work_id
		WHERE p.user_id = ? AND w.type = ? AND p.format IS NOT NULL ORDER BY 1 COLLATE NOCASE, 1`, userID, typ)
}

func (s *Store) Platforms(ctx context.Context, userID int64) ([]string, error) {
	return s.distinctPassField(ctx, userID, "platform")
}

func (s *Store) distinctPassField(ctx context.Context, userID int64, col string) ([]string, error) {
	return queryList(ctx, s.q(ctx), scanOne[string], `SELECT DISTINCT `+col+` FROM v_passes WHERE user_id = ? AND `+col+` IS NOT NULL ORDER BY 1 COLLATE NOCASE, 1`, userID)
}
