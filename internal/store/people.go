package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Person is someone the user knows: a companion or a recommender.
type Person struct {
	ID      int64
	Name    string
	Notes   string
	Aliases []string
	Photo   string // file name in the covers folder, if they have one
}

// SplitNames splits a typed list of people ("Sam, Jordan and Riley",
// "Sam/Jordan", "Sam+Jordan") into names.
func SplitNames(s string) []string {
	s = strings.NewReplacer(" and ", ",", " & ", ",", "/", ",", "+", ",", ";", ",").Replace(s)
	return cleanNames(strings.Split(s, ","))
}

// cleanNames tidies names that each came whole (a form's rows of known
// people): spaces collapsed, blanks dropped, each name once whatever its
// case.
func cleanNames(names []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, n := range names {
		if n = strings.Join(strings.Fields(n), " "); n != "" && !seen[strings.ToLower(n)] {
			seen[strings.ToLower(n)] = true
			out = append(out, n)
		}
	}
	return out
}

// resolvePeople maps names to the user's people. A name matches an alias
// first (one alias may name several people), then a person's name, both
// ignoring case and tidied as cleanNames does. Unknown names become new
// people.
func resolvePeople(ctx context.Context, tx *sql.Tx, userID int64, names []string) ([]int64, error) {
	names = cleanNames(names)
	var ids []int64
	seen := map[int64]bool{}
	add := func(id int64) {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for _, name := range names {
		viaAlias, err := queryList(ctx, tx, scanOne[int64], `SELECT a.person_id FROM person_aliases a
			JOIN people p ON p.id = a.person_id AND p.deleted_at IS NULL
			WHERE a.user_id = ? AND a.alias = ? ORDER BY p.name, p.id`, userID, name)
		if err != nil {
			return nil, err
		}
		if len(viaAlias) > 0 {
			for _, id := range viaAlias {
				add(id)
			}
			continue
		}
		var id int64
		err = tx.QueryRowContext(ctx, `SELECT id FROM people WHERE user_id = ? AND deleted_at IS NULL AND name = ? COLLATE NOCASE
			ORDER BY id LIMIT 1`, userID, name).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			id, err = untidyPerson(ctx, tx, userID, name)
		}
		if errors.Is(err, sql.ErrNoRows) {
			res, err := tx.ExecContext(ctx, `INSERT INTO people (user_id, name) VALUES (?, ?)`, userID, name)
			if err != nil {
				return nil, err
			}
			if id, err = res.LastInsertId(); err != nil {
				return nil, err
			}
		} else if err != nil {
			return nil, err
		}
		add(id)
	}
	return ids, nil
}

// untidyPerson finds the user's person whose name, saved before names
// were tidied, reads as name once tidied; sql.ErrNoRows if none does.
func untidyPerson(ctx context.Context, tx *sql.Tx, userID int64, name string) (int64, error) {
	type person struct {
		id   int64
		name string
	}
	odd, err := queryList(ctx, tx, func(r scanner) (person, error) {
		var p person
		return p, r.Scan(&p.id, &p.name)
	}, `SELECT id, name FROM people WHERE user_id = ? AND deleted_at IS NULL
		AND (name <> trim(name) OR instr(name, '  ') > 0 OR name GLOB '*['||char(9, 10, 11, 12, 13)||']*') ORDER BY id`, userID)
	if err != nil {
		return 0, err
	}
	for _, p := range odd {
		if strings.EqualFold(strings.Join(strings.Fields(p.name), " "), name) {
			return p.id, nil
		}
	}
	return 0, sql.ErrNoRows
}

// PersonSummary is a row of the People page.
type PersonSummary struct {
	Person
	Recommended int // entries they recommended
	Together    int // entries consumed with them
}

// People lists the user's live people by name, with their aliases.
func (s *Store) People(ctx context.Context, userID int64) ([]PersonSummary, error) {
	ps, _, err := s.FindPeople(ctx, userID, "", Window{})
	return ps, err
}

// FindPeople lists the window w of the user's live people whose name or
// an alias holds q (all, with q ""), by name, and counts them all.
func (s *Store) FindPeople(ctx context.Context, userID int64, q string, w Window) ([]PersonSummary, int, error) {
	where := `p.user_id = ?1 AND p.deleted_at IS NULL`
	args := []any{userID}
	if q = strings.TrimSpace(q); q != "" {
		where += ` AND (p.name LIKE ?2 ESCAPE '\' OR EXISTS (SELECT 1 FROM person_aliases a WHERE a.person_id = p.id AND a.alias LIKE ?2 ESCAPE '\'))`
		args = append(args, likeAny(q))
	}
	var total int
	if err := s.q(ctx).QueryRowContext(ctx, `SELECT count(*) FROM people p WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit, largs := w.sql()
	ps, err := queryList(ctx, s.q(ctx), func(r scanner) (PersonSummary, error) {
		var p PersonSummary
		var aliases string
		err := r.Scan(&p.ID, &p.Name, &p.Notes, &p.Photo, &aliases, &p.Recommended, &p.Together)
		if aliases != "" {
			p.Aliases = strings.Split(aliases, "\x1f")
		}
		return p, err
	}, `SELECT p.id, p.name, coalesce(p.notes, ''), coalesce(p.photo_path, ''),
		coalesce((SELECT group_concat(alias, char(31)) FROM (SELECT alias FROM person_aliases WHERE person_id = p.id ORDER BY alias)), ''),
		(SELECT count(DISTINCT r.entry_id) FROM recommendations r JOIN library_entries e ON e.id = r.entry_id AND e.deleted_at IS NULL
		 WHERE r.person_id = p.id AND r.deleted_at IS NULL),
		(SELECT count(DISTINCT vp.entry_id) FROM pass_people pp JOIN v_passes vp ON vp.id = pp.pass_id WHERE pp.person_id = p.id)
		FROM people p WHERE `+where+`
		ORDER BY p.name COLLATE NOCASE, p.id`+limit, append(args, largs...)...)
	return ps, total, err
}

// Person returns one of the user's live people.
func (s *Store) Person(ctx context.Context, userID, id int64) (Person, error) {
	var p Person
	err := s.q(ctx).QueryRowContext(ctx, `SELECT id, name, coalesce(notes, ''), coalesce(photo_path, '') FROM people
		WHERE id = ? AND user_id = ? AND deleted_at IS NULL`, id, userID).Scan(&p.ID, &p.Name, &p.Notes, &p.Photo)
	if err != nil {
		return p, notFound(err)
	}
	p.Aliases, err = queryList(ctx, s.q(ctx), scanOne[string], `SELECT alias FROM person_aliases WHERE person_id = ? ORDER BY alias`, id)
	return p, err
}

func (s *Store) AddPerson(ctx context.Context, userID int64, name string) (int64, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return 0, invalid("name", "error.required")
	}
	res, err := s.q(ctx).ExecContext(ctx, `INSERT INTO people (user_id, name) VALUES (?, ?)`, userID, name)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdatePerson saves a person's name, notes and aliases (replacing the
// old aliases).
func (s *Store) UpdatePerson(ctx context.Context, userID, id int64, name, notes string, aliases []string) error {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return invalid("name", "error.required")
	}
	if err := checkNotes(notes); err != nil {
		return err
	}
	if len(aliases) > MaxPeople {
		return invalid("aliases", "error.aliases_many")
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := mustAffect(tx.ExecContext(ctx, `UPDATE people SET name = ?, notes = ?, updated_at = `+nowSQL+`
			WHERE id = ? AND user_id = ? AND deleted_at IS NULL`, name, nullString(notes), id, userID)); err != nil {
			return err
		}
		old, err := queryList(ctx, tx, scanOne[string], `SELECT alias FROM person_aliases WHERE person_id = ?`, id)
		if err != nil {
			return err
		}
		folded := func(list []string) map[string]bool {
			m := make(map[string]bool, len(list))
			for _, a := range list {
				m[strings.ToLower(strings.TrimSpace(a))] = true
			}
			return m
		}
		wanted, had := folded(aliases), folded(old)
		for _, a := range old {
			if !wanted[strings.ToLower(a)] {
				if _, err := tx.ExecContext(ctx, `DELETE FROM person_aliases WHERE person_id = ? AND alias = ?`, id, a); err != nil {
					return err
				}
			}
		}
		for _, a := range aliases {
			if a = strings.TrimSpace(a); a != "" && !had[strings.ToLower(a)] {
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO person_aliases (user_id, alias, person_id) VALUES (?, ?, ?)`,
					userID, a, id); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// MergeMoves is what merging person From into person Into would move:
// the merge page says it before anything changes.
type MergeMoves struct {
	Into, From      Person
	Passes          int  // passes with From, not already with Into
	Plays           int  // plays with From
	Recommendations int  // entries From recommended and Into didn't
	NameAlias       bool // From's name becomes an alias of Into's
	Photo           bool // From's photo, as Into has none
}

// MergePreview says what MergePeople(into, from) would do.
func (s *Store) MergePreview(ctx context.Context, userID, into, from int64) (MergeMoves, error) {
	var m MergeMoves
	if into == from {
		return m, invalid("merge", "error.merge_self")
	}
	var err error
	if m.Into, err = s.Person(ctx, userID, into); err != nil {
		return m, err
	}
	if m.From, err = s.Person(ctx, userID, from); err != nil {
		return m, err
	}
	err = s.q(ctx).QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM pass_people pp JOIN v_passes p ON p.id = pp.pass_id WHERE pp.person_id = :from
			AND NOT EXISTS (SELECT 1 FROM pass_people q WHERE q.pass_id = pp.pass_id AND q.person_id = :into)),
		(SELECT count(*) FROM play_players pp JOIN plays pl ON pl.id = pp.play_id AND pl.deleted_at IS NULL
			JOIN library_entries e ON e.id = pl.entry_id AND e.deleted_at IS NULL WHERE pp.person_id = :from),
		(SELECT count(DISTINCT r.entry_id) FROM recommendations r JOIN library_entries e ON e.id = r.entry_id AND e.deleted_at IS NULL
			WHERE r.person_id = :from AND r.deleted_at IS NULL AND NOT EXISTS (SELECT 1 FROM recommendations q
				WHERE q.entry_id = r.entry_id AND q.person_id = :into AND q.deleted_at IS NULL))`,
		sql.Named("into", into), sql.Named("from", from)).Scan(&m.Passes, &m.Plays, &m.Recommendations)
	m.NameAlias = !strings.EqualFold(m.From.Name, m.Into.Name)
	m.Photo = m.Into.Photo == "" && m.From.Photo != ""
	return m, err
}

// MergePeople folds person from into person into: their recommendations,
// companionships, plays and aliases move over, from's name becomes an
// alias and their notes go after into's, and from goes to the Trash
// marked as merged. Where both were there (a pass, a play), into's stays
// and from's goes; a recommendation of an entry into also recommended
// stays with from, out of sight.
func (s *Store) MergePeople(ctx context.Context, userID, into, from int64) error {
	if into == from {
		return invalid("merge", "error.merge_self")
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		var n int
		var notes string
		if err := tx.QueryRowContext(ctx, `SELECT count(*), coalesce((SELECT CASE
				WHEN coalesce(i.notes, '') = '' THEN coalesce(f.notes, '')
				WHEN coalesce(f.notes, '') IN ('', i.notes) THEN i.notes ELSE i.notes || char(10) || char(10) || f.notes END
				FROM people i, people f WHERE i.id = ?1 AND f.id = ?2), '')
			FROM people WHERE id IN (?1, ?2) AND user_id = ?3 AND deleted_at IS NULL`,
			into, from, userID).Scan(&n, &notes); err != nil {
			return err
		}
		if n != 2 {
			return ErrNotFound
		}
		if checkNotes(notes) != nil {
			return invalid("merge", "error.merge_notes_long")
		}
		stmts := []string{
			`UPDATE recommendations AS i SET
				date = CASE WHEN i.date IS NULL OR f.date < i.date THEN f.date ELSE i.date END,
				note = CASE WHEN coalesce(i.note, '') = '' THEN f.note
					WHEN coalesce(f.note, '') IN ('', i.note) THEN i.note ELSE i.note || char(10) || f.note END,
				updated_at = ` + nowSQL + `
				FROM recommendations AS f WHERE f.entry_id = i.entry_id AND f.person_id = :from AND i.person_id = :into
				AND f.deleted_at IS NULL AND i.deleted_at IS NULL
				AND (coalesce(f.date, '') <> coalesce(i.date, '') OR coalesce(f.note, '') <> coalesce(i.note, ''))`,
			`UPDATE recommendations SET person_id = :into, updated_at = ` + nowSQL + ` WHERE person_id = :from
				AND entry_id NOT IN (SELECT entry_id FROM recommendations WHERE person_id = :into AND deleted_at IS NULL)`,
			`INSERT OR IGNORE INTO pass_people (pass_id, person_id) SELECT pass_id, :into FROM pass_people WHERE person_id = :from`,
			`DELETE FROM pass_people WHERE person_id = :from`,
			`UPDATE play_players AS i SET is_winner = max(i.is_winner, f.is_winner), score = coalesce(i.score, f.score)
				FROM play_players AS f WHERE f.play_id = i.play_id AND f.person_id = :from AND i.person_id = :into`,
			`UPDATE play_players SET person_id = :into WHERE person_id = :from
				AND NOT EXISTS (SELECT 1 FROM play_players q WHERE q.play_id = play_players.play_id AND q.person_id = :into)`,
			`DELETE FROM play_players WHERE person_id = :from`,
			`INSERT OR IGNORE INTO person_aliases (user_id, alias, person_id) SELECT user_id, alias, :into FROM person_aliases WHERE person_id = :from`,
			`DELETE FROM person_aliases WHERE person_id = :from`,
			`INSERT OR IGNORE INTO person_aliases (user_id, alias, person_id)
				SELECT user_id, name, :into FROM people WHERE id = :from AND name <> (SELECT name FROM people WHERE id = :into) COLLATE NOCASE`,
			`UPDATE people SET photo_path = (SELECT photo_path FROM people WHERE id = :from), updated_at = ` + nowSQL + `
				WHERE id = :into AND photo_path IS NULL AND (SELECT photo_path FROM people WHERE id = :from) IS NOT NULL`,
			`UPDATE people SET notes = nullif(:notes, ''), updated_at = ` + nowSQL + ` WHERE id = :into AND coalesce(notes, '') <> :notes`,
			`UPDATE people SET merged_into = :into, deleted_at = ` + nowSQL + `, updated_at = ` + nowSQL + ` WHERE id = :from`,
		}
		for _, q := range stmts {
			if _, err := tx.ExecContext(ctx, q, sql.Named("into", into), sql.Named("from", from), sql.Named("notes", notes)); err != nil {
				return err
			}
		}
		return nil
	})
}

// TrashPerson moves a person to the Trash. Their links stay, so restoring
// brings everything back; meanwhile views skip them.
func (s *Store) TrashPerson(ctx context.Context, userID, id int64) error {
	return mustAffect(s.q(ctx).ExecContext(ctx, `UPDATE people SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+`
		WHERE id = ? AND user_id = ? AND deleted_at IS NULL`, id, userID))
}
