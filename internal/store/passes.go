package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
)

// Pass is one time the user consumed an entry.
type Pass struct {
	ID          int64
	EntryID     int64
	SeasonID    int64 // shows: which season; 0 = the whole show
	SeasonTitle string
	SeasonIndex int
	Status      string
	Ongoing     bool
	Started     fuzzy.Date
	Finished    fuzzy.Date
	Score       int // 0 = none
	Notes       string
	Format      string
	Platform    string
	Completion  string
	Hours       float64 // 0 = none
	Progress    string
	IsRepeat    bool   // marked, and no earlier pass recorded: see unloggedRepeat
	Venue       string // live events
	City        string
	Performers  string
	Companions  []Person
	CreatedAt   string
	DeletedAt   string
}

// PassInput is what the log sheet collects. Companions are typed names,
// resolved through people and aliases.
type PassInput struct {
	SeasonID   int64
	Status     string
	Ongoing    bool
	Started    fuzzy.Date
	Finished   fuzzy.Date
	Score      int
	Notes      string
	Format     string
	Platform   string
	Completion string
	Hours      float64
	Progress   string
	IsRepeat   bool
	Venue      string // live events, kept in details
	City       string
	Performers string
	Companions []string
}

// detailsPatch is a JSON merge patch for passes.details: set fields are
// written, empty ones removed, others (from an import, say) left alone.
func (in *PassInput) detailsPatch() string {
	b, _ := json.Marshal(map[string]any{
		"venue":      nullString(in.Venue),
		"city":       nullString(in.City),
		"performers": nullString(in.Performers),
	})
	return string(b)
}

// ValidHours says whether h can be a pass's hours: a finite number from
// 0 up to MaxHours.
func ValidHours(h float64) bool { return h >= 0 && h < MaxHours }

// MaxHours is well past any real playtime.
const MaxHours = 1e6

func (in *PassInput) validate() error {
	if !slices.Contains(Statuses, in.Status) {
		return invalid("status", "error.status")
	}
	if in.Score < 0 || in.Score > 10 {
		return invalid("score", "error.score")
	}
	if in.Finished.Before(in.Started) {
		return invalid("finished", "error.finished_before_started")
	}
	if in.Completion != "" && !slices.Contains(Completions, in.Completion) {
		return invalid("completion", "error.completion")
	}
	if !ValidHours(in.Hours) {
		return invalid("hours", "error.hours")
	}
	if err := checkNotes(in.Notes); err != nil {
		return err
	}
	if in.Ongoing && in.Status != "in_progress" {
		in.Ongoing = false
	}
	return nil
}

// entryWork returns the work of one of the user's live entries.
func entryWork(ctx context.Context, tx *sql.Tx, userID, entryID int64) (workID int64, typ string, err error) {
	err = tx.QueryRowContext(ctx, `SELECT w.id, w.type FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.id = ? AND e.user_id = ? AND e.deleted_at IS NULL`, entryID, userID).Scan(&workID, &typ)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return workID, typ, err
}

func checkSeason(ctx context.Context, tx *sql.Tx, workID, seasonID int64) error {
	if seasonID == 0 {
		return nil
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM works WHERE id = ? AND parent_id = ? AND deleted_at IS NULL`,
		seasonID, workID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return invalid("season", "error.season")
	}
	return nil
}

// AddPass logs a pass. Logging takes the entry off the backlog.
func (s *Store) AddPass(ctx context.Context, userID, entryID int64, in PassInput) (int64, error) {
	if err := in.validate(); err != nil {
		return 0, err
	}
	var id int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		workID, _, err := entryWork(ctx, tx, userID, entryID)
		if err != nil {
			return err
		}
		if err := checkSeason(ctx, tx, workID, in.SeasonID); err != nil {
			return err
		}
		if err := in.dropRedundantRepeat(ctx, tx, entryID, newPassID); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO passes (entry_id, season_work_id, status, ongoing, started, finished,
			score, notes, format, platform, completion, hours, progress, is_repeat, details)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, nullif(json_patch('{}', ?), '{}'))`,
			entryID, nullID(in.SeasonID), in.Status, boolInt(in.Ongoing), in.Started.Null(), in.Finished.Null(),
			nullInt(in.Score), nullString(in.Notes), nullString(in.Format), nullString(in.Platform),
			nullString(in.Completion), nullFloat(in.Hours), nullString(in.Progress), boolInt(in.IsRepeat), in.detailsPatch())
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		if err := setCompanions(ctx, tx, userID, id, in.Companions); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE library_entries SET in_backlog = 0, backlog_rank = NULL, updated_at = `+nowSQL+`
			WHERE id = ? AND in_backlog = 1`, entryID)
		return err
	})
	return id, err
}

func (s *Store) UpdatePass(ctx context.Context, userID, id int64, in PassInput) error {
	if err := in.validate(); err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		entryID, err := passEntry(ctx, tx, userID, id)
		if err != nil {
			return err
		}
		workID, _, err := entryWork(ctx, tx, userID, entryID)
		if err != nil {
			return err
		}
		if err := checkSeason(ctx, tx, workID, in.SeasonID); err != nil {
			return err
		}
		if err := in.dropRedundantRepeat(ctx, tx, entryID, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE passes SET season_work_id = ?, status = ?, ongoing = ?, started = ?, finished = ?,
			score = ?, notes = ?, format = ?, platform = ?, completion = ?, hours = ?, progress = ?, is_repeat = ?,
			details = nullif(json_patch(coalesce(details, '{}'), ?), '{}'),
			updated_at = `+nowSQL+` WHERE id = ?`,
			nullID(in.SeasonID), in.Status, boolInt(in.Ongoing), in.Started.Null(), in.Finished.Null(),
			nullInt(in.Score), nullString(in.Notes), nullString(in.Format), nullString(in.Platform),
			nullString(in.Completion), nullFloat(in.Hours), nullString(in.Progress), boolInt(in.IsRepeat),
			in.detailsPatch(), id); err != nil {
			return err
		}
		return setCompanions(ctx, tx, userID, id, in.Companions)
	})
}

// PreviousPass is the latest live pass of the same entry and season (or
// of the whole show, for a season's pass) that comes before another, in the order the stats use (started, else
// finished, then ID). Date is its finish, else its start; "" when it has
// neither.
type PreviousPass struct {
	ID   int64
	Date fuzzy.Date
}

// newPassID orders a pass not yet saved after every saved one.
const newPassID = math.MaxInt64

// previousPass finds the pass before one of entryID's passes on seasonID
// (0 = none or the whole show) dated date; passID is that pass, or
// newPassID for one being added. ok is false when there's none.
func previousPass(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, entryID, seasonID, passID int64, date fuzzy.Date) (prev PreviousPass, ok bool, err error) {
	var d sql.NullString
	err = q.QueryRowContext(ctx, `SELECT id, coalesce(finished, started) FROM v_passes
		WHERE entry_id = ?1 AND (season_work_id IS ?2 OR (?2 IS NOT NULL AND season_work_id IS NULL)) AND id != ?3
		  AND (coalesce(started, finished, ''), id) < (?4, ?3)
		ORDER BY coalesce(started, finished, '') DESC, id DESC LIMIT 1`,
		entryID, nullID(seasonID), passID, string(date)).Scan(&prev.ID, &d)
	if errors.Is(err, sql.ErrNoRows) {
		return prev, false, nil
	}
	prev.Date = fuzzy.Date(d.String)
	return prev, err == nil, err
}

// PreviousPass returns the pass before a new pass on the user's entry
// and season, if there is one: the log sheet names it instead of asking
// whether this is a repeat. passID is the pass being edited, 0 for a
// new one; date is its start (else finish), "" for a new one, which
// then comes after every saved pass.
func (s *Store) PreviousPass(ctx context.Context, userID, entryID, seasonID, passID int64, date fuzzy.Date) (PreviousPass, bool, error) {
	var owner int64
	err := s.DB.QueryRowContext(ctx, `SELECT user_id FROM library_entries WHERE id = ? AND deleted_at IS NULL`, entryID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && owner != userID) {
		return PreviousPass{}, false, ErrNotFound
	}
	if err != nil {
		return PreviousPass{}, false, err
	}
	if passID == 0 {
		passID, date = newPassID, "9999"
	}
	return previousPass(ctx, s.DB, entryID, seasonID, passID, date)
}

// Key is the date that places a pass in the order PreviousPass uses: its
// start, else its finish.
func (in *PassInput) Key() fuzzy.Date {
	if in.Started != "" {
		return in.Started
	}
	return in.Finished
}

// unloggedRepeat says whether pass p stands for an earlier time that
// isn't recorded: marked is_repeat, with no pass before it that
// previousPass would find. A mark after a recorded pass adds nothing,
// whatever saved it (decision "passes.is_repeat").
const unloggedRepeat = `(p.is_repeat = 1 AND NOT EXISTS (SELECT 1 FROM v_passes q
		WHERE q.entry_id = p.entry_id AND q.id != p.id
		  AND (q.season_work_id IS p.season_work_id OR (p.season_work_id IS NOT NULL AND q.season_work_id IS NULL))
		  AND (coalesce(q.started, q.finished, ''), q.id) < (coalesce(p.started, p.finished, ''), p.id)))`

// dropRedundantRepeat clears IsRepeat when an earlier pass is recorded:
// the flag means "an earlier time that isn't logged", and that earlier
// pass already makes this one a repeat (decision "passes.is_repeat").
func (in *PassInput) dropRedundantRepeat(ctx context.Context, tx *sql.Tx, entryID, passID int64) error {
	if !in.IsRepeat {
		return nil
	}
	_, ok, err := previousPass(ctx, tx, entryID, in.SeasonID, passID, in.Key())
	if ok {
		in.IsRepeat = false
	}
	return err
}

// passEntry returns the entry of one of the user's live passes.
func passEntry(ctx context.Context, tx *sql.Tx, userID, passID int64) (int64, error) {
	var entryID int64
	err := tx.QueryRowContext(ctx, `SELECT p.entry_id FROM passes p JOIN library_entries e ON e.id = p.entry_id
		WHERE p.id = ? AND e.user_id = ? AND p.deleted_at IS NULL AND e.deleted_at IS NULL`, passID, userID).Scan(&entryID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return entryID, err
}

// setCompanions makes the pass's companions exactly the named people,
// touching only the links that change.
func setCompanions(ctx context.Context, tx *sql.Tx, userID, passID int64, names []string) error {
	want, err := resolvePeople(ctx, tx, userID, names)
	if err != nil {
		return err
	}
	have, err := queryList(ctx, tx, scanID, `SELECT person_id FROM pass_people WHERE pass_id = ?`, passID)
	if err != nil {
		return err
	}
	for _, id := range have {
		if !containsID(want, id) {
			if _, err := tx.ExecContext(ctx, `DELETE FROM pass_people WHERE pass_id = ? AND person_id = ?`, passID, id); err != nil {
				return err
			}
		}
	}
	for _, id := range want {
		if !containsID(have, id) {
			if _, err := tx.ExecContext(ctx, `INSERT INTO pass_people (pass_id, person_id) VALUES (?, ?)`, passID, id); err != nil {
				return err
			}
		}
	}
	return nil
}

func containsID(ids []int64, id int64) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

const passSelect = `SELECT p.id, p.entry_id, coalesce(p.season_work_id, 0), coalesce(s.title, ''), coalesce(s.sort_index, 0),
	p.status, p.ongoing, coalesce(p.started, ''), coalesce(p.finished, ''), coalesce(p.score, 0), coalesce(p.notes, ''),
	coalesce(p.format, ''), coalesce(p.platform, ''), coalesce(p.completion, ''), coalesce(p.hours, 0),
	coalesce(p.progress, ''), ` + unloggedRepeat + `, p.created_at, coalesce(p.deleted_at, ''),
	coalesce(p.details ->> 'venue', ''), coalesce(p.details ->> 'city', ''), coalesce(p.details ->> 'performers', '')
	FROM passes p JOIN library_entries e ON e.id = p.entry_id LEFT JOIN works s ON s.id = p.season_work_id`

func scanPass(r scanner) (Pass, error) {
	var p Pass
	var started, finished string
	err := r.Scan(&p.ID, &p.EntryID, &p.SeasonID, &p.SeasonTitle, &p.SeasonIndex, &p.Status, &p.Ongoing,
		&started, &finished, &p.Score, &p.Notes, &p.Format, &p.Platform, &p.Completion, &p.Hours,
		&p.Progress, &p.IsRepeat, &p.CreatedAt, &p.DeletedAt, &p.Venue, &p.City, &p.Performers)
	p.Started, p.Finished = fuzzy.Date(started), fuzzy.Date(finished)
	return p, err
}

// passOrder lists passes newest first, as v_latest_pass ranks them.
const passOrder = ` ORDER BY coalesce(p.finished, p.started) DESC NULLS LAST, p.created_at DESC, p.id DESC`

// Passes returns an entry's live passes, newest first, with companions.
func (s *Store) Passes(ctx context.Context, userID, entryID int64) ([]Pass, error) {
	ps, err := queryList(ctx, s.DB, scanPass, passSelect+`
		WHERE p.entry_id = ? AND e.user_id = ? AND p.deleted_at IS NULL AND e.deleted_at IS NULL`+passOrder, entryID, userID)
	if err != nil {
		return nil, err
	}
	return ps, s.loadCompanions(ctx, ps)
}

// Pass returns one of the user's live passes.
func (s *Store) Pass(ctx context.Context, userID, id int64) (Pass, error) {
	p, err := scanPass(s.DB.QueryRowContext(ctx, passSelect+`
		WHERE p.id = ? AND e.user_id = ? AND p.deleted_at IS NULL AND e.deleted_at IS NULL`, id, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	ps := []Pass{p}
	err = s.loadCompanions(ctx, ps)
	return ps[0], err
}

func (s *Store) loadCompanions(ctx context.Context, ps []Pass) error {
	for i := range ps {
		people, err := queryList(ctx, s.DB, func(r scanner) (Person, error) {
			var p Person
			return p, r.Scan(&p.ID, &p.Name)
		}, `SELECT pe.id, pe.name FROM pass_people pp JOIN people pe ON pe.id = pp.person_id
			WHERE pp.pass_id = ? AND pe.deleted_at IS NULL ORDER BY pe.name COLLATE NOCASE`, ps[i].ID)
		if err != nil {
			return err
		}
		ps[i].Companions = people
	}
	return nil
}

func (s *Store) TrashPass(ctx context.Context, userID, id int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := passEntry(ctx, tx, userID, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE passes SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+` WHERE id = ?`, id)
		return err
	})
}

// Finish is what the done sheet saves with a pass: when it ended and,
// optionally, a score and the details asked for there. Zero values leave
// a field as it is; Companions, when set, are added to the pass's.
type Finish struct {
	Finished   fuzzy.Date
	Score      int
	Hours      float64
	Completion string
	Format     string
	Companions []string
	Notes      *string
}

// FinishPass marks a pass done, as one change.
func (s *Store) FinishPass(ctx context.Context, userID, id int64, f Finish) error {
	if f.Score < 0 || f.Score > 10 {
		return invalid("score", "error.score")
	}
	if f.Completion != "" && !slices.Contains(Completions, f.Completion) {
		return invalid("completion", "error.completion")
	}
	if !ValidHours(f.Hours) {
		return invalid("hours", "error.hours")
	}
	if f.Notes != nil {
		if err := checkNotes(*f.Notes); err != nil {
			return err
		}
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := passEntry(ctx, tx, userID, id); err != nil {
			return err
		}
		// Keep finished from landing before started (a pass started
		// later this month, say): fall back to the start date.
		var notes any
		if f.Notes != nil {
			notes = nullString(*f.Notes)
		}
		_, err := tx.ExecContext(ctx, `UPDATE passes SET status = 'done', ongoing = 0,
			finished = CASE WHEN started IS NOT NULL
				AND substr(?1, 1, min(length(started), length(?1))) < substr(started, 1, min(length(started), length(?1)))
				THEN started ELSE ?1 END,
			score = coalesce(?2, score), hours = coalesce(?3, hours),
			completion = coalesce(?4, completion), format = coalesce(?5, format),
			notes = CASE WHEN ?6 THEN ?7 ELSE notes END,
			updated_at = `+nowSQL+` WHERE id = ?8`,
			string(f.Finished), nullInt(f.Score), nullFloat(f.Hours), nullString(f.Completion), nullString(f.Format),
			f.Notes != nil, notes, id)
		if err != nil || len(f.Companions) == 0 {
			return err
		}
		people, err := resolvePeople(ctx, tx, userID, f.Companions)
		if err != nil {
			return err
		}
		for _, person := range people {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO pass_people (pass_id, person_id) VALUES (?, ?)`, id, person); err != nil {
				return err
			}
		}
		return nil
	})
}

// SetPassStatus changes a pass's status (e.g. pause it), leaving its
// dates alone.
func (s *Store) SetPassStatus(ctx context.Context, userID, id int64, status string) error {
	if !slices.Contains(Statuses, status) {
		return invalid("status", "error.status")
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := passEntry(ctx, tx, userID, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE passes SET status = ?, ongoing = CASE WHEN ? = 'in_progress' THEN ongoing ELSE 0 END,
			updated_at = `+nowSQL+` WHERE id = ?`, status, status, id)
		return err
	})
}

// Activity is a dated note that an entry was consumed in some period.
type Activity struct {
	ID      int64
	EntryID int64
	PassID  int64
	Date    fuzzy.Date
	Note    string
}

// passYears are the years (as ?1's entry) that a pass starts or finishes
// in, or a play is dated in: an activity row there adds nothing.
const passYears = `SELECT year FROM v_entry_years WHERE entry_id = ?1 AND via IN ('started', 'finished', 'play')`

// AddActivity records that the entry was consumed on date. With dedupe, an
// existing row for the same date is enough ("still on it this year"). A
// year a pass already gives needs a note to be worth a row.
func (s *Store) AddActivity(ctx context.Context, userID, entryID int64, date fuzzy.Date, note string, dedupe bool) error {
	if date == "" {
		return invalid("date", "error.required")
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, _, err := entryWork(ctx, tx, userID, entryID); err != nil {
			return err
		}
		if dedupe {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM activity WHERE entry_id = ? AND date = ? AND deleted_at IS NULL`,
				entryID, string(date)).Scan(&n); err != nil || n > 0 {
				return err
			}
		}
		if note == "" {
			var counted bool
			if err := tx.QueryRowContext(ctx, `SELECT CAST(substr(?2, 1, 4) AS INTEGER) IN (`+passYears+`)`,
				entryID, string(date)).Scan(&counted); err != nil {
				return err
			}
			if counted && dedupe {
				return nil
			}
			if counted {
				return invalid("date", "error.activity_counted")
			}
		}
		// Attach it to the latest unfinished pass, if any.
		_, err := tx.ExecContext(ctx, `INSERT INTO activity (entry_id, pass_id, date, note) VALUES (?1,
			(SELECT id FROM passes WHERE entry_id = ?1 AND deleted_at IS NULL AND status IN ('in_progress', 'paused')
			 ORDER BY coalesce(started, '') DESC, id DESC LIMIT 1), ?2, ?3)`,
			entryID, string(date), nullString(note))
		return err
	})
}

// Activities returns what an entry's live activity rows add to its passes,
// newest first: the dates in years no pass or play gives, and any with a
// note, each once (an import writes a row per sighting, so most repeat a
// pass's own year, and a show's repeat per season).
func (s *Store) Activities(ctx context.Context, userID, entryID int64) ([]Activity, error) {
	return queryList(ctx, s.DB, func(r scanner) (Activity, error) {
		var a Activity
		var date string
		err := r.Scan(&a.ID, &a.EntryID, &a.PassID, &date, &a.Note)
		a.Date = fuzzy.Date(date)
		return a, err
	}, `SELECT min(a.id), a.entry_id, coalesce(min(a.pass_id), 0), a.date, coalesce(a.note, '')
		FROM activity a JOIN library_entries e ON e.id = a.entry_id
		WHERE a.entry_id = ?1 AND e.user_id = ?2 AND a.deleted_at IS NULL
		  AND (coalesce(a.note, '') <> '' OR a.year NOT IN (`+passYears+`))
		GROUP BY a.date, coalesce(a.note, '') ORDER BY a.date DESC, min(a.id) DESC`, entryID, userID)
}

// TrashActivity moves an activity row to the Trash, with the entry's other
// rows for the same date and note, which Activities shows as one.
func (s *Store) TrashActivity(ctx context.Context, userID, id int64) error {
	return mustAffect(s.DB.ExecContext(ctx, `UPDATE activity SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+`
		WHERE deleted_at IS NULL AND (entry_id, date, coalesce(note, '')) IN (
			SELECT entry_id, date, coalesce(note, '') FROM activity
			WHERE id = ? AND deleted_at IS NULL AND entry_id IN (SELECT id FROM library_entries WHERE user_id = ?))`, id, userID))
}

// entryChildren are the rows EntryOf looks up, by kind: each table has an
// entry_id and a deleted_at.
var entryChildren = map[string]string{
	"activity":       "activity",
	"recommendation": "recommendations",
	"play":           "plays",
}

// EntryOf returns the entry that one of the user's live activity rows,
// recommendations or plays (kind) belongs to.
func (s *Store) EntryOf(ctx context.Context, userID int64, kind string, id int64) (int64, error) {
	table, ok := entryChildren[kind]
	if !ok {
		return 0, fmt.Errorf("store: EntryOf: unknown kind %q", kind)
	}
	var entryID int64
	err := s.DB.QueryRowContext(ctx, `SELECT c.entry_id FROM `+table+` c JOIN library_entries e ON e.id = c.entry_id
		WHERE c.id = ? AND c.deleted_at IS NULL AND e.user_id = ? AND e.deleted_at IS NULL`, id, userID).Scan(&entryID) // #nosec G202 -- table is from entryChildren
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return entryID, err
}

// Recommendation is a reason an entry is in the library: a person, or
// something else in FreeText.
type Recommendation struct {
	ID         int64
	PersonID   int64
	PersonName string
	FreeText   string
	Date       fuzzy.Date
	Note       string
}

// AddRecommendation records who (names, resolved through aliases) or what
// (freeText) recommended an entry. Several names make several rows.
func (s *Store) AddRecommendation(ctx context.Context, userID, entryID int64, names, freeText, note string, date fuzzy.Date) error {
	people := SplitNames(names)
	freeText = strings.TrimSpace(freeText)
	if len(people) == 0 && freeText == "" {
		return invalid("recommender", "error.recommender")
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, _, err := entryWork(ctx, tx, userID, entryID); err != nil {
			return err
		}
		ids, err := resolvePeople(ctx, tx, userID, people)
		if err != nil {
			return err
		}
		insert := func(person, text any) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO recommendations (entry_id, person_id, free_text, date, note) VALUES (?, ?, ?, ?, ?)`,
				entryID, person, text, date.Null(), nullString(note))
			return err
		}
		for _, id := range ids {
			if err := insert(id, nil); err != nil {
				return err
			}
		}
		if freeText != "" {
			return insert(nil, freeText)
		}
		return nil
	})
}

// Recommendations returns an entry's live recommendations.
func (s *Store) Recommendations(ctx context.Context, userID, entryID int64) ([]Recommendation, error) {
	return queryList(ctx, s.DB, func(r scanner) (Recommendation, error) {
		var rec Recommendation
		var date string
		err := r.Scan(&rec.ID, &rec.PersonID, &rec.PersonName, &rec.FreeText, &date, &rec.Note)
		rec.Date = fuzzy.Date(date)
		return rec, err
	}, `SELECT r.id, coalesce(r.person_id, 0), coalesce(pe.name, ''), coalesce(r.free_text, ''), coalesce(r.date, ''), coalesce(r.note, '')
		FROM recommendations r JOIN library_entries e ON e.id = r.entry_id
		LEFT JOIN people pe ON pe.id = r.person_id
		WHERE r.entry_id = ? AND e.user_id = ? AND r.deleted_at IS NULL AND (pe.id IS NULL OR pe.deleted_at IS NULL)
		ORDER BY r.id`, entryID, userID)
}

func (s *Store) TrashRecommendation(ctx context.Context, userID, id int64) error {
	return mustAffect(s.DB.ExecContext(ctx, `UPDATE recommendations SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+`
		WHERE id = ? AND deleted_at IS NULL AND entry_id IN (SELECT id FROM library_entries WHERE user_id = ?)`, id, userID))
}

// Tag is a user's label for entries.
type Tag struct {
	ID   int64
	Name string
}

// AddTag tags an entry, creating the tag if needed.
func (s *Store) AddTag(ctx context.Context, userID, entryID int64, name string) error {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return invalid("tag", "error.required")
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, _, err := entryWork(ctx, tx, userID, entryID); err != nil {
			return err
		}
		var tagID int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM tags WHERE user_id = ? AND name = ? AND deleted_at IS NULL`, userID, name).Scan(&tagID)
		if errors.Is(err, sql.ErrNoRows) {
			res, err := tx.ExecContext(ctx, `INSERT INTO tags (user_id, name) VALUES (?, ?)`, userID, name)
			if err != nil {
				return err
			}
			tagID, err = res.LastInsertId()
			if err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO entry_tags (entry_id, tag_id) VALUES (?, ?)`, entryID, tagID)
		return err
	})
}

func (s *Store) RemoveTag(ctx context.Context, userID, entryID, tagID int64) error {
	return mustAffect(s.DB.ExecContext(ctx, `DELETE FROM entry_tags WHERE entry_id = ? AND tag_id = ?
		AND entry_id IN (SELECT id FROM library_entries WHERE user_id = ?)`, entryID, tagID, userID))
}

// EntryTags returns an entry's tags by name.
func (s *Store) EntryTags(ctx context.Context, userID, entryID int64) ([]Tag, error) {
	return queryList(ctx, s.DB, func(r scanner) (Tag, error) {
		var t Tag
		return t, r.Scan(&t.ID, &t.Name)
	}, `SELECT t.id, t.name FROM entry_tags et JOIN tags t ON t.id = et.tag_id JOIN library_entries e ON e.id = et.entry_id
		WHERE et.entry_id = ? AND e.user_id = ? AND t.deleted_at IS NULL ORDER BY t.name`, entryID, userID)
}

// Tags returns all the user's live tags.
func (s *Store) Tags(ctx context.Context, userID int64) ([]Tag, error) {
	return queryList(ctx, s.DB, func(r scanner) (Tag, error) {
		var t Tag
		return t, r.Scan(&t.ID, &t.Name)
	}, `SELECT id, name FROM tags WHERE user_id = ? AND deleted_at IS NULL ORDER BY name`, userID)
}
