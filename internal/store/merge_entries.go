package store

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

// Two entries that are the same work (LikelySameEntries) merge from the
// health page, with no search: one is kept and the other goes into it,
// as Fix match would do picking the kept one's work. MergeEntriesPreview
// says what moves, before anything does.

// EntriesMerge is what merging entry From into entry Keep would do.
type EntriesMerge struct {
	Keep, From             Entry
	KeepPasses, FromPasses []Pass // the live ones, newest first
	KeepPlays, FromPlays   int
	// Either says that From could be kept instead: both are from
	// providers, or both entered by hand. Of one each, the provider's is.
	Either bool
	// Seasons are the seasons of From with something logged, and which of
	// Keep's each is. Ask says that it's for the user to look at: numbers
	// don't tell, as AniList has its own, or one has no counterpart.
	Seasons []MergeSeason
	Ask     bool
	// Same are the pairs of passes that are likely one, logged on both.
	Same []SamePass
	// What Keep gains besides passes and plays.
	Recommenders []string // people and texts that recommended From only
	Tags         []string
	Collections  []string // the user's own
	Owned        []string // services
	Backlog      bool
	Ranked       []int // years From is ranked in, and Keep isn't
	Counted      []int // years only From's activity counts it in
	Cover        bool  // From's cover, as Keep's work, entered by hand, has none
	Details      Work  // From's release date, original title, genres and store IDs that Keep's work, entered by hand, lacks
	NewSeasons   int   // From's seasons with nothing logged, entered by hand, that Keep lacks
	Notes        string
	Score        int // board games: From's, as Keep has none
	// Scores says that both have a score of their own (board games) and
	// they differ: the user picks.
	Scores bool
	// DropsCover says that the cover the user added to From is deleted.
	DropsCover bool
	// Blocked is why they can't merge, a message ID, "" if they can, and By the store it's about.
	Blocked, By string
}

// MergeSeason is a season with something logged, and the one of the kept
// show it goes to: 0 leaves it as it is, a season of its own there after
// the others.
type MergeSeason struct {
	Work   Work
	Passes []Pass
	To     int64
}

// SamePass is a pass of each entry that are likely the same: From's
// would go to the Trash, and Keep's take what it lacks from it.
type SamePass struct{ Keep, From Pass }

// Dated are the two, the one with the more precise date first.
func (p SamePass) Dated() (a, b Pass) {
	if len(p.From.When()) > len(p.Keep.When()) {
		return p.From, p.Keep
	}
	return p.Keep, p.From
}

// Scores says that both have a score and they differ: the user picks.
func (p SamePass) Scores() bool {
	return p.Keep.Score != 0 && p.From.Score != 0 && p.Keep.Score != p.From.Score
}

// When is the day a pass ended, or the day it started, for an open one or
// one that doesn't say when it ended.
func (p Pass) When() fuzzy.Date {
	if p.open() {
		return p.Started
	}
	return cmp.Or(p.Finished, p.Started)
}

// years are the ones a pass counts in by its dates, as v_entry_years.
func (p Pass) years() map[int]bool {
	out := map[int]bool{}
	first, last := p.Started.Year(), p.Finished.Year()
	for _, y := range []int{first, last} {
		if y != 0 {
			out[y] = true
		}
	}
	if p.Ongoing || first == 0 {
		return out
	}
	if last == 0 && p.Status == "in_progress" {
		last = time.Now().Year()
	}
	for y := first; y <= last; y++ {
		out[y] = true
	}
	return out
}

func (p Pass) open() bool { return p.Status == "in_progress" || p.Status == "paused" }

// alike says how sure it is that a pass of each entry is the same one: 0
// (it isn't), or more the more they agree. They're of the same season
// (b's being the one it goes to), both finished, both given up or both still open, and what one says of
// its dates doesn't contradict the other.
func alike(a, b Pass) int {
	if a.SeasonID != b.SeasonID || a.open() != b.open() || !a.open() && a.Status != b.Status {
		return 0
	}
	started, finished, ok := oneSpan(a, b)
	if !ok {
		return 0
	}
	// As one they'd count in the years they do apart.
	one := Pass{Status: a.Status, Ongoing: SamePass{a, b}.ongoing(), Started: started, Finished: finished}
	if b.Status == "in_progress" {
		one.Status = b.Status
	}
	apart := a.years()
	maps.Copy(apart, b.years())
	if !maps.Equal(one.years(), apart) {
		return 0
	}
	x, y := a.When(), b.When()
	switch {
	case x == "" && y == "":
		return 2
	case x == "" || y == "":
		return 1
	case x == y:
		return 5
	case agree(x, y):
		return 4
	}
	return 3
}

// oneSpan is when two passes started and finished, if they're one: as
// precisely as either says. Not ok: they aren't, as their dates
// contradict each other.
func oneSpan(a, b Pass) (started, finished fuzzy.Date, ok bool) {
	started, finished = finer(a.Started, b.Started), finer(a.Finished, b.Finished)
	if !agree(a.Started, b.Started) {
		if !a.open() || a.Started.Year() != b.Started.Year() {
			return "", "", false
		}
		started = min(a.Started, b.Started) // one still open, started twice
	}
	if !agree(a.Finished, b.Finished) || finished.Before(started) {
		return "", "", false
	}
	// The start of one and the end of the other are of one year.
	whole := a.Started != "" && a.Finished != "" || b.Started != "" && b.Finished != ""
	if !whole && started != "" && finished != "" && started.Year() != finished.Year() {
		return "", "", false
	}
	// An open one that says it ended counts until then only.
	if a.open() && (a.Finished == "") != (b.Finished == "") {
		return "", "", false
	}
	return started, finished, true
}

// Store is the store and the console of the two as one: the kept one's,
// with what it doesn't say of them, unless the other names another.
func (p SamePass) Store() (service, platform string) {
	k, f := p.Keep, p.From
	service, platform = k.Service, k.Platform
	if service == "" && (platform == "" || f.Platform == "" || platform == f.Platform) {
		service = f.Service
	}
	if platform == "" && (k.Service == "" || f.Service == "" || k.Service == f.Service) {
		platform = f.Platform
	}
	return service, platform
}

// ongoing says that the two as one are caught up with something still
// releasing, and so count in the year they started only: unless one that
// says when it started isn't.
func (p SamePass) ongoing() bool {
	k, f := p.Keep, p.From
	switch {
	case f.Status != "in_progress" || f.Started == "" && k.Started != "":
		return k.Ongoing
	case k.Status != "in_progress" || k.Started == "" && f.Started != "":
		return f.Ongoing
	}
	return k.Ongoing && f.Ongoing
}

// agree says that two dates can be the same day: one is within the
// other, or not said.
func agree(a, b fuzzy.Date) bool {
	return strings.HasPrefix(string(a), string(b)) || strings.HasPrefix(string(b), string(a))
}

// samePasses pairs the passes of two entries that are likely the same,
// the surest first, each in one pair at most.
func samePasses(keep, from []Pass) []SamePass {
	type pair struct {
		SamePass
		sure int
	}
	var all []pair
	for _, k := range keep {
		for _, f := range from {
			if n := alike(k, f); n > 0 {
				all = append(all, pair{SamePass{k, f}, n})
			}
		}
	}
	slices.SortStableFunc(all, func(a, b pair) int { return cmp.Compare(b.sure, a.sure) })
	used := map[int64]bool{}
	var out []SamePass
	for _, p := range all {
		if !used[p.Keep.ID] && !used[p.From.ID] {
			used[p.Keep.ID], used[p.From.ID] = true, true
			out = append(out, p.SamePass)
		}
	}
	return out
}

// MergeEntriesPreview says what MergeEntries would do, with seasons going
// where the user says (from From's to Keep's or 0; those it leaves out, or
// that Keep doesn't have, go by number). ErrNotFound: the health page finds
// no such pair in the user's library.
func (s *Store) MergeEntriesPreview(ctx context.Context, userID, keep, from int64, seasons map[int64]int64) (EntriesMerge, error) {
	if _, _, err := s.healthProblem(ctx, userID, "", HealthTwice, keep, from); err != nil {
		return EntriesMerge{}, err
	}
	return s.entriesMerge(ctx, userID, keep, from, seasons)
}

// MergeMatchedPreview is MergeEntriesPreview for a show the user says is
// one they have from a provider, by picking it in Fix match (MatchShow):
// MergeChoices.Matched then merges them.
func (s *Store) MergeMatchedPreview(ctx context.Context, userID, keep, from int64, seasons map[int64]int64) (EntriesMerge, error) {
	if keep == from {
		return EntriesMerge{}, ErrNotFound
	}
	m, err := s.entriesMerge(ctx, userID, keep, from, seasons)
	if err == nil && (m.Keep.Work.Type != "show" || m.From.Work.Type != "show" || m.Keep.Work.IsCustom) {
		return EntriesMerge{}, ErrNotFound
	}
	m.Either = false
	return m, err
}

// entriesMerge is MergeEntriesPreview for two entries known to be alike.
func (s *Store) entriesMerge(ctx context.Context, userID, keep, from int64, seasons map[int64]int64) (EntriesMerge, error) {
	var m EntriesMerge
	var err error
	if m.Keep, err = s.Entry(ctx, userID, keep); err != nil {
		return m, err
	}
	if m.From, err = s.Entry(ctx, userID, from); err != nil {
		return m, err
	}
	if m.KeepPasses, err = s.Passes(ctx, userID, keep); err != nil {
		return m, err
	}
	if m.FromPasses, err = s.Passes(ctx, userID, from); err != nil {
		return m, err
	}
	m.Either = m.Keep.Work.IsCustom == m.From.Work.IsCustom
	m.Seasons, m.Ask = m.seasons(seasons)
	m.Same = samePasses(m.KeepPasses, m.goingTo())
	m.Blocked, m.By = m.blocked()
	m.Notes = m.From.Notes
	if m.Notes == m.Keep.Notes {
		m.Notes = ""
	}
	if m.Keep.Score == 0 {
		m.Score = m.From.Score
	} else {
		m.Scores = m.From.Score != 0 && m.From.Score != m.Keep.Score
	}
	if m.From.Work.IsCustom && m.From.Work.CoverPath != "" {
		m.Cover = m.Keep.Work.IsCustom && m.Keep.Work.CoverPath == ""
		m.DropsCover = !m.Cover
	}
	m.Details = m.details()
	if m.From.Work.IsCustom && !m.Ask && !fromAniList(m.Keep.Work) {
		for _, w := range m.From.Seasons {
			if m.Numbered(w) == 0 && !slices.ContainsFunc(m.Seasons, func(x MergeSeason) bool { return x.Work.ID == w.ID }) {
				m.NewSeasons++
			}
		}
	}
	m.Backlog = m.From.InBacklog && !m.Keep.InBacklog && !slices.ContainsFunc(append(m.KeepPasses, m.FromPasses...), Pass.open)
	err = s.mergeGains(ctx, userID, &m)
	return m, err
}

// Plan stands for what the page says of the merge whatever the user picks
// on it: one sent with another (MergeChoices.Plan) was shown something else.
func (m EntriesMerge) Plan() string {
	// What it can say of each pass, of either.
	var passes []Pass
	for _, p := range slices.Concat(m.KeepPasses, m.FromPasses) {
		passes = append(passes, Pass{
			ID: p.ID, EntryID: p.EntryID, SeasonID: p.SeasonID, Status: p.Status, Ongoing: p.Ongoing, Started: p.Started, Finished: p.Finished, Score: p.Score,
			Format: p.Format, Service: p.Service, Platform: p.Platform, Completion: p.Completion, Hours: p.Hours, Progress: p.Progress,
			Venue: p.Venue, City: p.City, Performers: p.Performers,
		})
	}
	// An entry fixed onto another work since, or in place, is the same one.
	works := []any{m.Keep.Work.ID, m.From.Work.ID, m.From.Work.IsCustom}
	b, _ := json.Marshal([]any{works, passes, m.KeepPlays, m.Keep.Score, m.From.Score, m.Keep.Notes != "", m.FromPlays, m.Recommenders, m.Tags, m.Collections, m.Owned, m.Backlog, m.Ranked, m.Counted,
		m.Cover, m.DropsCover, m.Details, m.NewSeasons, m.Notes})
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// details is what the kept work, entered by hand, takes from the other
// (mergeUserWorks).
func (m EntriesMerge) details() (w Work) {
	keep, from := m.Keep.Work, m.From.Work
	if !keep.IsCustom || !from.IsCustom {
		return w
	}
	if keep.ReleaseDate == "" {
		w.ReleaseDate = from.ReleaseDate
	}
	if keep.OriginalTitle == "" {
		w.OriginalTitle = from.OriginalTitle
	}
	if len(keep.Genres) == 0 {
		w.Genres = from.Genres
	}
	for id, v := range from.ExternalIDs {
		if _, ok := keep.ExternalIDs[id]; !ok && slices.Contains(Services, id) {
			if w.ExternalIDs == nil {
				w.ExternalIDs = map[string]any{}
			}
			w.ExternalIDs[id] = v
		}
	}
	return w
}

// blocked is why the entries can't merge (EntriesMerge).
func (m EntriesMerge) blocked() (msg, by string) {
	if m.Keep.Work.IsCustom && m.From.Work.IsCustom && m.Keep.Work.Type == "game" {
		// Each goes by its own ID there, and a game entered by hand has one.
		for _, v := range Services {
			a, b := m.Keep.Work.ExternalIDs[v], m.From.Work.ExternalIDs[v]
			if a != nil && b != nil && idText(a) != idText(b) {
				return "merge.two_games", v
			}
		}
	}
	return "", ""
}

// seasons are the seasons of From with something logged and where each
// goes, by the user's picks, else by number, and whether to ask. A show
// entered by hand brings the ones the other lacks along unasked, but for
// AniList's.
func (m EntriesMerge) seasons(picks map[int64]int64) (out []MergeSeason, ask bool) {
	anime := fromAniList(m.Keep.Work) || fromAniList(m.From.Work)
	has := func(id int64) bool {
		return slices.ContainsFunc(m.Keep.Seasons, func(w Work) bool { return w.ID == id })
	}
	for _, w := range m.From.Seasons {
		x := MergeSeason{Work: w, To: m.Numbered(w)}
		for _, p := range m.FromPasses {
			if p.SeasonID == w.ID {
				x.Passes = append(x.Passes, p)
			}
		}
		if len(x.Passes) == 0 {
			continue
		}
		ask = ask || anime || x.To == 0 && !m.From.Work.IsCustom
		if to, ok := picks[w.ID]; ok && (to == 0 || has(to)) {
			x.To = to
		}
		out = append(out, x)
	}
	return out, ask
}

// Numbered is the kept show's season of w's number, 0 for none: the
// provider's before a custom one, as mergeSeasonsByNumber.
func (m EntriesMerge) Numbered(w Work) (id int64) {
	for _, k := range m.Keep.Seasons {
		if w.SortIndex > 0 && k.SortIndex == w.SortIndex && (id == 0 || !k.IsCustom) {
			id = k.ID
			if !k.IsCustom {
				break
			}
		}
	}
	return id
}

// AcrossAniList says that one of the two is AniList's, which has seasons,
// and numbers, of its own. Two of AniList's are asked about too (seasons),
// as each chain counts from its own start, but there a number is the
// likeliest, and goes for what isn't asked about.
func (m EntriesMerge) AcrossAniList() bool {
	return fromAniList(m.Keep.Work) != fromAniList(m.From.Work)
}

// goingTo are From's passes, each on the season it goes to: one that stays
// its own is none of Keep's.
func (m EntriesMerge) goingTo() []Pass {
	out := slices.Clone(m.FromPasses)
	for i, p := range out {
		for _, x := range m.Seasons {
			if x.Work.ID == p.SeasonID && x.To != 0 {
				out[i].SeasonID = x.To
			}
		}
	}
	return out
}

// idText is an external ID as text, a number or not.
func idText(id any) string {
	if n, ok := id.(float64); ok {
		return strconv.FormatFloat(n, 'f', -1, 64)
	}
	return fmt.Sprint(id)
}

func fromAniList(w Work) bool {
	_, ok := w.ExternalIDs["anilist"]
	return ok && !w.IsCustom
}

// mergeGains fills in what the kept entry gains besides what hangs off
// the entries' own rows.
func (s *Store) mergeGains(ctx context.Context, userID int64, m *EntriesMerge) error {
	var recommenders, tags, collections, owned, ranked, counted string
	err := s.q(ctx).QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM plays WHERE entry_id = :keep AND deleted_at IS NULL),
		(SELECT count(*) FROM plays WHERE entry_id = :from AND deleted_at IS NULL),
		(SELECT json_group_array(DISTINCT name) FROM (SELECT coalesce(pe.name, r.free_text) AS name FROM recommendations r
			LEFT JOIN people pe ON pe.id = r.person_id
			WHERE r.entry_id = :from AND r.deleted_at IS NULL AND pe.deleted_at IS NULL AND coalesce(pe.name, r.free_text, '') <> ''
				AND NOT EXISTS (SELECT 1 FROM recommendations i WHERE i.entry_id = :keep AND i.deleted_at IS NULL
					AND (i.person_id = r.person_id OR nullif(i.free_text, '') = r.free_text COLLATE NOCASE)) ORDER BY r.id)),
		(SELECT json_group_array(name) FROM (SELECT t.name FROM entry_tags et JOIN tags t ON t.id = et.tag_id
			WHERE et.entry_id = :from AND t.deleted_at IS NULL
				AND et.tag_id NOT IN (SELECT tag_id FROM entry_tags WHERE entry_id = :keep) ORDER BY t.name)),
		(SELECT json_group_array(name) FROM (SELECT c.name FROM collection_works cw JOIN collections c ON c.id = cw.collection_id
			WHERE cw.work_id = :fromwork AND c.user_id = :user AND c.deleted_at IS NULL
				AND c.id NOT IN (SELECT collection_id FROM collection_works WHERE work_id = :keepwork) ORDER BY c.name COLLATE NOCASE)),
		(SELECT json_group_array(DISTINCT service) FROM v_owned WHERE entry_id = :from
			AND service NOT IN (SELECT service FROM v_owned WHERE entry_id = :keep)),
		(SELECT json_group_array(year) FROM (SELECT DISTINCT r.year FROM year_ranks r JOIN v_entry_years y ON y.entry_id = r.entry_id AND y.year = r.year
			WHERE r.entry_id = :from AND NOT EXISTS (SELECT 1 FROM year_ranks k JOIN v_entry_years ky ON ky.entry_id = k.entry_id AND ky.year = k.year
				WHERE k.entry_id = :keep AND k.year = r.year) ORDER BY r.year)),
		(SELECT json_group_array(year) FROM (SELECT DISTINCT year FROM v_entry_years WHERE entry_id = :from AND via = 'activity'
			AND year NOT IN (SELECT year FROM v_entry_years WHERE entry_id = :keep OR entry_id = :from AND via <> 'activity') ORDER BY year))`,
		sql.Named("keep", m.Keep.ID), sql.Named("from", m.From.ID), sql.Named("user", userID),
		sql.Named("keepwork", m.Keep.Work.ID), sql.Named("fromwork", m.From.Work.ID)).
		Scan(&m.KeepPlays, &m.FromPlays, &recommenders, &tags, &collections, &owned, &ranked, &counted)
	if err != nil {
		return err
	}
	for _, x := range []struct {
		list string
		into any
	}{{recommenders, &m.Recommenders}, {tags, &m.Tags}, {collections, &m.Collections}, {owned, &m.Owned}, {ranked, &m.Ranked}, {counted, &m.Counted}} {
		if err := json.Unmarshal([]byte(x.list), x.into); err != nil {
			return err
		}
	}
	return nil
}

// mergeKeeps is which of two alike entries a merge keeps unless the user
// says otherwise: the provider's of one from a provider and one entered
// by hand, AniList's of two; else the one whose seasons the other's go to,
// the one with more logged, or the older.
func (s *Store) mergeKeeps(ctx context.Context, userID int64, a, b Entry) (int64, error) {
	if a.Work.IsCustom != b.Work.IsCustom {
		if a.Work.IsCustom {
			return b.ID, nil
		}
		return a.ID, nil
	}
	if b.ID < a.ID {
		a, b = b, a
	}
	if anime := fromAniList(a.Work); anime != fromAniList(b.Work) {
		if anime {
			return a.ID, nil
		}
		return b.ID, nil
	}
	m, err := s.entriesMerge(ctx, userID, a.ID, b.ID, nil)
	if err != nil {
		return 0, err
	}
	other := EntriesMerge{Keep: b, From: a, FromPasses: m.KeepPasses}
	lack := func(m EntriesMerge) bool { // by number: whether to ask is another matter
		seasons, _ := m.seasons(nil)
		return !m.From.Work.IsCustom && slices.ContainsFunc(seasons, func(x MergeSeason) bool { return x.To == 0 })
	}
	lacks, lacked := lack(m), lack(other)
	if lacks != lacked {
		if lacks {
			return b.ID, nil
		}
		return a.ID, nil
	}
	if len(m.FromPasses)+m.FromPlays > len(m.KeepPasses)+m.KeepPlays {
		return b.ID, nil
	}
	return a.ID, nil
}

// MergeChoices is what the user picked on the merge's page.
type MergeChoices struct {
	// Plan is EntriesMerge.Plan, as the page showed it.
	Plan string
	// Once are the passes of the entry that goes that are the same as one
	// of the kept entry's (EntriesMerge.Same), each with the score to
	// keep: 0 where the two don't differ. Apart are the others, two for
	// real. Together they're the ones the page asked about.
	Once  map[int64]int
	Apart []int64
	// With says which pass of the kept entry each of them was shown to be
	// the same as.
	With map[int64]int64
	// Seasons say where each of the seasons the page asked about goes
	// (EntriesMerge.Ask), as MergeSeason.To does, and KeepSeasons which
	// seasons of the kept show it offered, in order.
	Seasons     map[int64]int64
	KeepSeasons []int64
	// Score is the one kept, where both entries have their own and they
	// differ (EntriesMerge.Scores).
	Score int
	// Source is the provider the kept entry's work is from, "" if it was
	// entered by hand: a match of the other's is accepted onto it.
	Source string
	// Matched says that Fix match found the two to be one
	// (MergeMatchedPreview), rather than Library health.
	Matched bool
}

// EntriesMerged says what MergeEntries did.
type EntriesMerged struct {
	Entry Entry // the kept one, as it is now
	Moved int   // passes and plays that moved over
	Once  int   // passes on both, now counted once
	// DroppedCover is the cover file uploaded for the work entered by hand
	// that went: the caller deletes it.
	DroppedCover string
}

// MergeEntries merges one of the user's entries into another that is the
// same work, with everything on it (mergeEntry). A work entered by hand
// goes too, its seasons into the kept one's by number, or as the user says
// (MergeChoices.Seasons); a provider's stays in the catalog, as others may have it. A pass on both, by the user's
// say, is counted once. It's refused (ErrNotFound, or a ValidationError)
// when it isn't what the page showed.
func (s *Store) MergeEntries(ctx context.Context, userID, keep, from int64, in MergeChoices) (EntriesMerged, error) {
	var res EntriesMerged
	err := withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error {
		preview := s.MergeEntriesPreview
		if in.Matched {
			preview = s.MergeMatchedPreview
		}
		m, err := preview(ctx, userID, keep, from, in.Seasons)
		if err != nil {
			return err
		}
		if m.Keep.Work.IsCustom && !m.From.Work.IsCustom {
			return ErrNotFound // the provider's is the one kept
		}
		if m.Blocked != "" {
			return errMergeChanged // the page had no button
		}
		once, err := m.chosen(in)
		if err != nil {
			return err
		}
		owned, err := ownedByEither(ctx, tx, keep, from)
		if err != nil {
			return err
		}
		if res.DroppedCover, err = mergeUserWorks(ctx, tx, userID, m, in.Source); err != nil {
			return err
		}
		if m.Scores {
			if _, err := tx.ExecContext(ctx, `UPDATE library_entries SET score = ?, updated_at = `+nowSQL+` WHERE id = ? AND score IS NOT ?`,
				in.Score, keep, in.Score); err != nil {
				return err
			}
		}
		for _, p := range once {
			if err := s.mergePass(ctx, tx, userID, p, in.Once[p.From.ID]); err != nil {
				return err
			}
		}
		if err := owned.keep(ctx, tx, keep); err != nil {
			return err
		}
		// One still going has left the backlog, whichever it came from.
		if slices.ContainsFunc(append(m.KeepPasses, m.FromPasses...), Pass.open) {
			if err := offBacklog(ctx, tx, keep); err != nil {
				return err
			}
		}
		res.Once, res.Moved = len(once), len(m.FromPasses)-len(once)+m.FromPlays
		if err := s.playthroughChanged(ctx, tx, userID, keep); err != nil {
			return err
		}
		res.Entry, err = s.Entry(ctx, userID, keep)
		return err
	})
	return res, err
}

var errMergeChanged = invalid("merge", "error.merge_changed")

// chosen are the passes to count once, by the user's choices, which are
// refused if they aren't among the ones offered.
func (m EntriesMerge) chosen(in MergeChoices) ([]SamePass, error) {
	if in.Plan != m.Plan() || !m.seasonsSaid(in) {
		return nil, errMergeChanged
	}
	var once []SamePass
	for _, p := range m.Same {
		if k, ok := in.With[p.From.ID]; ok && k != p.Keep.ID {
			return nil, errMergeChanged
		}
		score, ok := in.Once[p.From.ID]
		if !ok {
			if !slices.Contains(in.Apart, p.From.ID) {
				return nil, errMergeChanged
			}
			continue
		}
		if p.Scores() != (score != 0) || score != 0 && score != p.Keep.Score && score != p.From.Score {
			return nil, errMergeChanged
		}
		once = append(once, p)
	}
	if len(in.Once)+len(in.Apart) != len(m.Same) {
		return nil, errMergeChanged
	}
	if m.Scores != (in.Score != 0) || m.Scores && in.Score != m.Keep.Score && in.Score != m.From.Score {
		return nil, errMergeChanged
	}
	return once, nil
}

// seasonsSaid says that the user was asked about the seasons there are to
// ask about, and of those the kept show has.
func (m EntriesMerge) seasonsSaid(in MergeChoices) bool {
	asked := 0
	if m.Ask {
		asked = len(m.Seasons)
	}
	for _, x := range m.Seasons {
		if to, ok := in.Seasons[x.Work.ID]; ok != m.Ask || ok && to != x.To {
			return false
		}
	}
	return len(in.Seasons) == asked && (!m.Ask || slices.EqualFunc(in.KeepSeasons, m.Keep.Seasons, func(id int64, w Work) bool { return id == w.ID }))
}

// ownedServices are the services an entry is owned on, each with the
// console of a physical copy, and its games in the user's Steam library.
type ownedServices struct {
	on   map[string]sql.NullString
	apps []int64
}

// ownedByEither is where the user owns either entry.
func ownedByEither(ctx context.Context, tx *sql.Tx, keep, from int64) (ownedServices, error) {
	o := ownedServices{on: map[string]sql.NullString{}}
	rows, err := tx.QueryContext(ctx, `SELECT service, max(platform) FROM v_owned WHERE entry_id IN (?, ?) GROUP BY service`, keep, from)
	if err != nil {
		return o, err
	}
	defer rows.Close()
	for rows.Next() {
		var service string
		var platform sql.NullString
		if err := rows.Scan(&service, &platform); err != nil {
			return o, err
		}
		o.on[service] = platform
	}
	if err := rows.Err(); err != nil {
		return o, err
	}
	o.apps, err = queryList(ctx, tx, scanOne[int64], `SELECT app_id FROM v_steam_games WHERE entry_id = ?`, from)
	return o, err
}

// keep leaves the merged entry owned wherever either was: Steam's games
// follow the entry onto its IGDB game, and what only the playthrough that
// went said, or a link that's gone, is said by hand.
func (o ownedServices) keep(ctx context.Context, tx *sql.Tx, entryID int64) error {
	for _, app := range o.apps {
		if _, err := tx.ExecContext(ctx, `UPDATE steam_games SET igdb_id = w.igdb, matched_at = `+nowSQL+`
			FROM (SELECT e.user_id, CAST(w.external_ids ->> '$.igdb' AS INTEGER) AS igdb FROM library_entries e JOIN works w ON w.id = e.work_id WHERE e.id = ?1) w
			WHERE steam_games.user_id = w.user_id AND app_id = ?2 AND w.igdb IS NOT NULL AND igdb_id IS NOT w.igdb`, entryID, app); err != nil {
			return err
		}
	}
	for service, platform := range o.on {
		if _, err := tx.ExecContext(ctx, `INSERT INTO entry_owned (entry_id, service, state, platform) SELECT ?1, ?2, 'owned', ?3
			WHERE NOT EXISTS (SELECT 1 FROM v_owned WHERE entry_id = ?1 AND service = ?2)
			ON CONFLICT (entry_id, service) DO UPDATE SET state = excluded.state, platform = excluded.platform`, entryID, service, platform); err != nil {
			return err
		}
	}
	return nil
}

// mergeUserWorks merges the entries of m, and the work of the one that
// goes if the user entered it by hand, whose cover file, if it's not
// kept, it returns.
func mergeUserWorks(ctx context.Context, tx *sql.Tx, userID int64, m EntriesMerge, source string) (dropped string, err error) {
	into, from := m.Keep.Work, m.From.Work
	var sourceID sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT CAST(external_ids ->> ('$.' || nullif(?, '')) AS TEXT) FROM works WHERE id = ?`, source, into.ID).Scan(&sourceID); err != nil {
		return "", err
	}
	if m.Ask {
		if err := moveSeasons(ctx, tx, m); err != nil {
			return "", err
		}
	}
	if !from.IsCustom {
		// Across AniList with nothing to ask, all that's on a season is in the
		// Trash, and its number says nothing: it's left behind, to be of the
		// whole show if restored (offGoneSeason).
		if !m.Ask && !m.AcrossAniList() {
			if err := moveSeasonPasses(ctx, tx, m.From.ID, from.ID, into.ID, false); err != nil {
				return "", err
			}
		}
		if err := mergeEntry(ctx, tx, m.Keep.ID, m.From.ID); err != nil {
			return "", err
		}
		return "", workMoved(ctx, tx, userID, from.ID, into.ID, source, sourceID.String)
	}
	if m.Cover {
		// What the kept one lacks, the other gives.
		if _, err := tx.ExecContext(ctx, `UPDATE works SET cover_path = NULL WHERE id = ?`, from.ID); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE works SET cover_path = ?, updated_at = `+nowSQL+` WHERE id = ?`, from.CoverPath, into.ID); err != nil {
			return "", err
		}
	} else if dropped, err = dropCover(ctx, tx, from.ID); err != nil {
		return "", err
	}
	if into.IsCustom {
		if _, err := tx.ExecContext(ctx, `UPDATE works AS i SET release_date = coalesce(i.release_date, f.release_date),
				original_title = coalesce(i.original_title, f.original_title), custom_genres = coalesce(i.custom_genres, f.custom_genres),
				external_ids = json_patch(f.external_ids, i.external_ids), updated_at = `+nowSQL+`
			FROM works f WHERE i.id = ? AND f.id = ?`, into.ID, from.ID); err != nil {
			return "", err
		}
	}
	if fromAniList(into) {
		// The user's seasons with nothing left on them (moveSeasons) aren't
		// AniList's, which every user sees.
		if _, err := tx.ExecContext(ctx, `UPDATE works SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+` WHERE parent_id = ? AND deleted_at IS NULL`, from.ID); err != nil {
			return "", err
		}
	}
	if err := mergeSeasonsByNumber(ctx, tx, into.ID, from.ID); err != nil {
		return "", err
	}
	if err := mergeWorks(ctx, tx, into.ID, from.ID); err != nil {
		return "", err
	}
	if into.IsCustom {
		// Its matching is over, as no entry has it.
		_, err := tx.ExecContext(ctx, `UPDATE matches SET status = 'kept_custom', decided_by = 'user', error = NULL, updated_at = `+nowSQL+`
			WHERE user_id = ? AND work_id = ? AND status IN ('pending', 'review', 'failed')`, userID, from.ID)
		return dropped, err
	}
	if err := matchAccepted(ctx, tx, userID, from.ID, into.ID, source, sourceID.String); err != nil {
		return "", err
	}
	return dropped, retitleCustomSeasons(ctx, tx, into.ID)
}

// moveSeasons takes what's logged on the seasons of the entry that goes to
// the kept show's, by the user's picks, what's in the Trash with it; what's
// only there goes by number, or is left behind across AniList
// (offGoneSeason). One left as it is becomes a season entered by hand of
// the kept show, by its number, if that's free and theirs mean the same,
// else after the others; a provider's own stays where it is, for its other
// users.
func moveSeasons(ctx context.Context, tx *sql.Tx, m EntriesMerge) error {
	move := func(from, to int64) error {
		_, err := tx.ExecContext(ctx, `UPDATE passes SET season_work_id = ?, updated_at = `+nowSQL+` WHERE entry_id = ? AND season_work_id = ?`, to, m.From.ID, from)
		return err
	}
	if !m.AcrossAniList() {
		for _, w := range m.From.Seasons {
			to := m.Numbered(w)
			if to == 0 || slices.ContainsFunc(m.Seasons, func(x MergeSeason) bool { return x.Work.ID == w.ID }) {
				continue
			}
			if err := move(w.ID, to); err != nil {
				return err
			}
		}
	}
	last, used := 0, map[int]bool{}
	for _, w := range m.Keep.Seasons {
		last, used[w.SortIndex] = max(last, w.SortIndex), true
	}
	number := map[int64]int{} // of the new ones that keep theirs
	for _, x := range m.Seasons {
		if n := x.Work.SortIndex; x.To == 0 && !used[n] && !m.AcrossAniList() {
			last, used[n], number[x.Work.ID] = max(last, n), true, n
		}
	}
	for _, x := range m.Seasons {
		to := x.To
		if to == 0 {
			n := number[x.Work.ID]
			if n == 0 {
				last++
				n = last
			}
			if m.From.Work.IsCustom {
				if _, err := tx.ExecContext(ctx, `UPDATE works SET parent_id = ?, sort_index = ?, updated_at = `+nowSQL+` WHERE id = ?`,
					m.Keep.Work.ID, n, x.Work.ID); err != nil {
					return err
				}
				continue
			}
			if err := insertSeason(ctx, tx, m.Keep.Work.ID, n, m.Keep.Work.Title); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `SELECT max(id) FROM works WHERE parent_id = ?`, m.Keep.Work.ID).Scan(&to); err != nil {
				return err
			}
		}
		if err := move(x.Work.ID, to); err != nil {
			return err
		}
	}
	return nil
}

// mergePass makes the two passes one, both on the same entry by now: the
// kept one takes the score picked (0: there was nothing to pick), the
// more precise dates and whatever it lacks, with everyone of both and
// both notes; the other goes to the Trash. Two open ones are in progress
// if either is.
func (s *Store) mergePass(ctx context.Context, tx *sql.Tx, userID int64, p SamePass, score int) error {
	keep, err := s.Pass(ctx, userID, p.Keep.ID)
	if err != nil {
		return err
	}
	from, err := s.Pass(ctx, userID, p.From.ID)
	if err != nil {
		return err
	}
	started, finished, _ := oneSpan(keep, from)
	if score == 0 {
		score = cmp.Or(keep.Score, from.Score)
	}
	p = SamePass{keep, from}
	service, platform := p.Store()
	for _, q := range []string{
		`UPDATE activity SET pass_id = :keep, updated_at = ` + nowSQL + ` WHERE pass_id = :from`,
		`INSERT OR IGNORE INTO pass_people (pass_id, person_id) SELECT :keep, person_id FROM pass_people WHERE pass_id = :from`,
		`UPDATE passes AS k SET started = :started, finished = :finished, score = :score, score_declined = :declined, notes = :notes,
				format = coalesce(k.format, f.format), service = :service, platform = :platform,
				completion = coalesce(k.completion, f.completion), progress = coalesce(k.progress, f.progress), details = nullif(json_patch(coalesce(f.details, '{}'), coalesce(k.details, '{}')), '{}'),
				hours = coalesce(k.hours, f.hours), hours_typed_at = iif(k.hours IS NULL, f.hours_typed_at, k.hours_typed_at),
				status = iif(f.status = 'in_progress', f.status, k.status), stopped_at = iif(f.status = 'in_progress', NULL, k.stopped_at),
				still_on = CASE WHEN f.status <> 'in_progress' THEN k.still_on WHEN k.status <> 'in_progress' THEN f.still_on
					ELSE nullif(max(coalesce(k.still_on, ''), coalesce(f.still_on, '')), '') END,
				is_repeat = max(k.is_repeat, f.is_repeat), ongoing = :ongoing, updated_at = ` + nowSQL + `
			FROM passes f WHERE k.id = :keep AND f.id = :from`,
		// Play added to the other's hours is in those the kept one had. After
		// its own change, which is the one an undo takes it back with.
		`UPDATE steam_playtime SET pass_id = :keep, updated_at = ` + nowSQL + `,
			added = iif(state = 'added' AND :own > 0, 0, added), state = iif(state = 'added' AND :own > 0, 'included', state)
			WHERE pass_id = :from`,
		`UPDATE passes SET deleted_at = ` + nowSQL + `, updated_at = ` + nowSQL + ` WHERE id = :from`,
	} {
		if _, err := tx.ExecContext(ctx, q, sql.Named("keep", keep.ID), sql.Named("from", from.ID), sql.Named("own", keep.Hours),
			sql.Named("started", started.Null()), sql.Named("finished", finished.Null()), sql.Named("score", nullInt(score)),
			sql.Named("declined", boolInt(score == 0 && (keep.ScoreDeclined || from.ScoreDeclined))), sql.Named("notes", nullString(joinNotes(keep.Notes, from.Notes))),
			sql.Named("ongoing", boolInt(p.ongoing())), sql.Named("service", nullString(service)), sql.Named("platform", nullString(platform))); err != nil {
			return err
		}
	}
	return nil
}

// joinNotes puts notes b after a, as mergeEntry joins entries': past the
// limit, the form asks to shorten them.
func joinNotes(a, b string) string {
	if a == "" || b == "" || a == b {
		return cmp.Or(a, b)
	}
	return a + "\n\n" + b
}

// finer is a, or b where it says the same more precisely.
func finer(a, b fuzzy.Date) fuzzy.Date {
	if strings.HasPrefix(string(b), string(a)) {
		return b
	}
	return a
}

// MergedInto is the entry one of the user's was merged into, for a merge
// sent again. ErrNotFound: it wasn't.
func (s *Store) MergedInto(ctx context.Context, userID, entryID int64) (int64, error) {
	var into int64
	err := s.q(ctx).QueryRowContext(ctx, `SELECT merged_into FROM library_entries WHERE id = ? AND user_id = ? AND merged_into IS NOT NULL`,
		entryID, userID).Scan(&into)
	return into, notFound(err)
}
