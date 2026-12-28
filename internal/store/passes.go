package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"

	"github.com/mechie/butaca/internal/fuzzy"
)

// Pass is one time the user consumed an entry.
type Pass struct {
	ID            int64
	EntryID       int64
	SeasonID      int64 // shows: which season; 0 = the whole show
	SeasonTitle   string
	SeasonIndex   int
	Status        string
	Ongoing       bool
	Started       fuzzy.Date
	Finished      fuzzy.Date
	Score         int  // 0 = none
	ScoreDeclined bool // the user won't give one
	Notes         string
	Format        string
	Service       string // of Services; "": not said
	Platform      string
	Completion    string
	Hours         float64 // 0 = none
	Progress      string
	IsRepeat      bool   // marked, and no earlier pass recorded: see unloggedRepeat
	Venue         string // live events
	City          string
	Performers    string
	Companions    []Person
	CreatedAt     string
	DeletedAt     string
}

// Rating is what the user says of the pass.
func (p Pass) Rating() Rating { return Rating{p.Score, p.ScoreDeclined} }

// Input is the pass as the log sheet would show it: UpdatePass with it
// changes nothing, so a form that shows some of its fields changes those
// and keeps the rest.
func (p Pass) Input() PassInput {
	in := PassInput{
		SeasonID: p.SeasonID, Status: p.Status, Ongoing: p.Ongoing, Started: p.Started, Finished: p.Finished,
		Score: p.Score, ScoreDeclined: p.ScoreDeclined, Notes: p.Notes, Format: p.Format, Service: p.Service, Platform: p.Platform, Completion: p.Completion,
		Hours: p.Hours, Progress: p.Progress, IsRepeat: p.IsRepeat, Venue: p.Venue, City: p.City, Performers: p.Performers,
	}
	for _, c := range p.Companions {
		in.Companions = append(in.Companions, c.Name)
	}
	return in
}

// PassInput is what the log sheet collects. Companions are typed names,
// resolved through people and aliases.
type PassInput struct {
	SeasonID      int64
	Status        string
	Ongoing       bool
	Started       fuzzy.Date
	Finished      fuzzy.Date
	Score         int
	ScoreDeclined bool // as Rating.Declined
	Notes         string
	Format        string
	Service       string // of Services; "": not said
	Platform      string
	Completion    string
	Hours         float64
	Progress      string
	IsRepeat      bool
	Venue         string // live events, kept in details
	City          string
	Performers    string
	Companions    []string
	// CompanionIDs are companions too, people the user already has: unlike
	// a name in Companions, an ID never makes a person (an assistant's
	// passes give only these).
	CompanionIDs []int64
	// KeepCompanions leaves the pass's people as they are; Companions
	// and CompanionIDs are then unused (an edit that doesn't name them).
	KeepCompanions bool
	// Today is the user's day, for a pass put back in progress; "": UTC's.
	Today fuzzy.Date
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
	if err := (Rating{in.Score, in.ScoreDeclined}).validate(); err != nil {
		return err
	}
	if in.Finished.Before(in.Started) {
		return invalid("finished", "error.finished_before_started")
	}
	if in.Completion != "" && !slices.Contains(Completions, in.Completion) {
		return invalid("completion", "error.completion")
	}
	if in.Service != "" && !slices.Contains(Services, in.Service) {
		return invalid("service", "error.service")
	}
	if !ValidHours(in.Hours) {
		return invalid("hours", "error.hours")
	}
	if err := checkNotes(in.Notes); err != nil {
		return err
	}
	if err := checkPeople("companions", in.Companions); err != nil {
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
	err = notFound(err)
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
		steams, err := s.steamsHours(ctx, tx, userID, entryID, in)
		if err != nil {
			return err
		}
		if id, err = s.addPass(ctx, tx, userID, entryID, in, !steams); err != nil {
			return err
		}
		if err := offBacklog(ctx, tx, entryID); err != nil {
			return err
		}
		return s.playLogged(ctx, tx, userID, entryID, id)
	})
	return id, err
}

// addPass is AddPass but for the backlog and the Steam play that waits;
// typed says whether the user gave its hours.
func (s *Store) addPass(ctx context.Context, tx *sql.Tx, userID, entryID int64, in PassInput, typed bool) (int64, error) {
	workID, _, err := entryWork(ctx, tx, userID, entryID)
	if err != nil {
		return 0, err
	}
	if err := checkSeason(ctx, tx, workID, in.SeasonID); err != nil {
		return 0, err
	}
	if err := in.dropRedundantRepeat(ctx, tx, entryID, newPassID); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO passes (entry_id, season_work_id, status, ongoing, started, finished,
			score, score_declined, notes, format, service, platform, completion, hours, progress, is_repeat, details, stopped_at, hours_typed_at)
			VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15, ?16, nullif(json_patch('{}', ?17), '{}'),
				CASE WHEN ?3 <> 'in_progress' THEN `+nowSQL+` END, CASE WHEN ?18 AND ?14 IS NOT NULL THEN `+nowSQL+` END)`,
		entryID, nullID(in.SeasonID), in.Status, boolInt(in.Ongoing), in.Started.Null(), in.Finished.Null(),
		nullInt(in.Score), boolInt(in.ScoreDeclined), nullString(in.Notes), nullString(in.Format), nullString(in.Service), nullString(in.Platform),
		nullString(in.Completion), nullFloat(in.Hours), nullString(in.Progress), boolInt(in.IsRepeat), in.detailsPatch(), typed)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if err := playedOn(ctx, tx, entryID, in.Service); err != nil {
		return 0, err
	}
	return id, setCompanions(ctx, tx, userID, id, in)
}

func offBacklog(ctx context.Context, tx *sql.Tx, entryID int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE library_entries SET in_backlog = 0, backlog_rank = NULL, updated_at = `+nowSQL+`
			WHERE id = ? AND in_backlog = 1`, entryID)
	return err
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
		var had sql.NullFloat64
		var moved bool // to another service
		if err := tx.QueryRowContext(ctx, `SELECT hours, service IS NOT ? FROM passes WHERE id = ?`, nullString(in.Service), id).Scan(&had, &moved); err != nil {
			return err
		}
		if moved {
			if err := playedOn(ctx, tx, entryID, in.Service); err != nil {
				return err
			}
		}
		typed := had.Float64 != in.Hours
		steams, err := s.steamsHours(ctx, tx, userID, entryID, in)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE passes SET season_work_id = ?1, status = ?2, ongoing = ?20, started = ?4, finished = ?5,
			score = ?6, score_declined = ?7, notes = ?8, format = ?9, service = ?10, platform = ?11, completion = ?12, hours = ?13, progress = ?14, is_repeat = ?15,
			details = nullif(json_patch(coalesce(details, '{}'), ?16), '{}'), stopped_at = `+stoppedSQL+`, still_on = `+stillSQL+`,
			hours_typed_at = CASE WHEN NOT ?18 THEN hours_typed_at WHEN NOT ?19 THEN `+nowSQL+` END, updated_at = `+nowSQL+` WHERE id = ?17`,
			nullID(in.SeasonID), in.Status, in.Today.Null(), in.Started.Null(), in.Finished.Null(),
			nullInt(in.Score), boolInt(in.ScoreDeclined), nullString(in.Notes), nullString(in.Format), nullString(in.Service), nullString(in.Platform),
			nullString(in.Completion), nullFloat(in.Hours), nullString(in.Progress), boolInt(in.IsRepeat),
			in.detailsPatch(), id, typed, steams, boolInt(in.Ongoing)); err != nil {
			return err
		}
		if !in.KeepCompanions {
			if err := setCompanions(ctx, tx, userID, id, in); err != nil {
				return err
			}
		}
		if typed {
			if err := s.hoursTyped(ctx, tx, userID, entryID, id); err != nil {
				return err
			}
		}
		return s.playthroughChanged(ctx, tx, userID, entryID)
	})
}

// stoppedSQL is passes.stopped_at as the status becomes ?2: when it
// stopped being in progress, or NULL again.
const stoppedSQL = `CASE WHEN ?2 = 'in_progress' THEN NULL WHEN status = 'in_progress' THEN ` + nowSQL + ` ELSE stopped_at END`

// stillSQL is passes.still_on as the status becomes ?2 on day ?3: one put back in
// progress is still going.
const stillSQL = `CASE WHEN ?2 = 'in_progress' AND status <> 'in_progress' THEN coalesce(?3, date('now')) ELSE still_on END`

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
func previousPass(ctx context.Context, q querier, entryID, seasonID, passID int64, date fuzzy.Date) (prev PreviousPass, ok bool, err error) {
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
	err := s.q(ctx).QueryRowContext(ctx, `SELECT user_id FROM library_entries WHERE id = ? AND deleted_at IS NULL`, entryID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && owner != userID) {
		return PreviousPass{}, false, ErrNotFound
	}
	if err != nil {
		return PreviousPass{}, false, err
	}
	if passID == 0 {
		passID, date = newPassID, "9999"
	}
	return previousPass(ctx, s.q(ctx), entryID, seasonID, passID, date)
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
	return entryID, notFound(err)
}

// setCompanions makes the pass's companions exactly those of in, touching
// only the links that change.
func setCompanions(ctx context.Context, tx *sql.Tx, userID, passID int64, in PassInput) error {
	want, err := resolvePeople(ctx, tx, userID, in.Companions)
	if err != nil {
		return err
	}
	for _, id := range in.CompanionIDs {
		if _, err := personName(ctx, tx, userID, id); err != nil {
			return err
		}
		if !containsID(want, id) {
			want = append(want, id)
		}
	}
	have, err := queryList(ctx, tx, scanOne[int64], `SELECT person_id FROM pass_people WHERE pass_id = ?`, passID)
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
	p.status, p.ongoing, coalesce(p.started, ''), coalesce(p.finished, ''), coalesce(p.score, 0), p.score_declined, coalesce(p.notes, ''),
	coalesce(p.format, ''), coalesce(p.service, ''), coalesce(p.platform, ''), coalesce(p.completion, ''), coalesce(p.hours, 0),
	coalesce(p.progress, ''), ` + unloggedRepeat + `, p.created_at, coalesce(p.deleted_at, ''),
	coalesce(p.details ->> 'venue', ''), coalesce(p.details ->> 'city', ''), coalesce(p.details ->> 'performers', '')
	FROM passes p JOIN library_entries e ON e.id = p.entry_id LEFT JOIN works s ON s.id = p.season_work_id`

func scanPass(r scanner) (Pass, error) {
	var p Pass
	var started, finished string
	err := r.Scan(&p.ID, &p.EntryID, &p.SeasonID, &p.SeasonTitle, &p.SeasonIndex, &p.Status, &p.Ongoing,
		&started, &finished, &p.Score, &p.ScoreDeclined, &p.Notes, &p.Format, &p.Service, &p.Platform, &p.Completion, &p.Hours,
		&p.Progress, &p.IsRepeat, &p.CreatedAt, &p.DeletedAt, &p.Venue, &p.City, &p.Performers)
	p.Started, p.Finished = fuzzy.Date(started), fuzzy.Date(finished)
	return p, err
}

// passOrder lists passes newest first, as v_latest_pass ranks them.
const passOrder = ` ORDER BY coalesce(p.finished, p.started) DESC NULLS LAST, p.created_at DESC, p.id DESC`

// Passes returns an entry's live passes, newest first, with companions.
func (s *Store) Passes(ctx context.Context, userID, entryID int64) ([]Pass, error) {
	ps, err := queryList(ctx, s.q(ctx), scanPass, passSelect+`
		WHERE p.entry_id = ? AND e.user_id = ? AND p.deleted_at IS NULL AND e.deleted_at IS NULL`+passOrder, entryID, userID)
	if err != nil {
		return nil, err
	}
	return ps, s.loadCompanions(ctx, ps)
}

// Pass returns one of the user's live passes.
func (s *Store) Pass(ctx context.Context, userID, id int64) (Pass, error) {
	p, err := scanPass(s.q(ctx).QueryRowContext(ctx, passSelect+`
		WHERE p.id = ? AND e.user_id = ? AND p.deleted_at IS NULL AND e.deleted_at IS NULL`, id, userID))
	if err != nil {
		return p, notFound(err)
	}
	ps := []Pass{p}
	err = s.loadCompanions(ctx, ps)
	return ps[0], err
}

func (s *Store) loadCompanions(ctx context.Context, ps []Pass) error {
	for i := range ps {
		people, err := queryList(ctx, s.q(ctx), func(r scanner) (Person, error) {
			var p Person
			return p, r.Scan(&p.ID, &p.Name)
		}, `SELECT pe.id, pe.name FROM pass_people pp JOIN people pe ON pe.id = pp.person_id
			WHERE pp.pass_id = ? AND pe.deleted_at IS NULL ORDER BY pe.name COLLATE NOCASE, pe.id`, ps[i].ID)
		if err != nil {
			return err
		}
		ps[i].Companions = people
	}
	return nil
}

func (s *Store) TrashPass(ctx context.Context, userID, id int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		entryID, err := passEntry(ctx, tx, userID, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE passes SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+` WHERE id = ?`, id); err != nil {
			return err
		}
		return s.playthroughChanged(ctx, tx, userID, entryID)
	})
}

// StillOnPass records that the user said, on a day, that a pass in
// progress still is.
func (s *Store) StillOnPass(ctx context.Context, userID, id int64, day fuzzy.Date) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := passEntry(ctx, tx, userID, id); err != nil {
			return err
		}
		return mustAffect(tx.ExecContext(ctx, `UPDATE passes SET still_on = ?, updated_at = `+nowSQL+` WHERE id = ? AND status = 'in_progress'`, string(day), id))
	})
}

// SetPassStatus changes a pass's status (e.g. pause it) on the user's day,
// leaving its dates alone.
func (s *Store) SetPassStatus(ctx context.Context, userID, id int64, status string, day fuzzy.Date) error {
	if !slices.Contains(Statuses, status) {
		return invalid("status", "error.status")
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		entryID, err := passEntry(ctx, tx, userID, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE passes SET status = ?2, ongoing = CASE WHEN ?2 = 'in_progress' THEN ongoing ELSE 0 END,
			stopped_at = `+stoppedSQL+`, still_on = `+stillSQL+`, updated_at = `+nowSQL+` WHERE id = ?1`, id, status, day.Null()); err != nil {
			return err
		}
		return s.playthroughChanged(ctx, tx, userID, entryID)
	})
}
