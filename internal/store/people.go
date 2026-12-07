package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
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
	var out []string
	for n := range strings.SplitSeq(s, ",") {
		if n = strings.Join(strings.Fields(n), " "); n != "" && !slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, n) }) {
			out = append(out, n)
		}
	}
	return out
}

// resolvePeople maps names to the user's people. A name matches an alias
// first (one alias may name several people), then a person's name, both
// ignoring case. Unknown names become new people.
func resolvePeople(ctx context.Context, tx *sql.Tx, userID int64, names []string) ([]int64, error) {
	var ids []int64
	add := func(id int64) {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	for _, name := range names {
		viaAlias, err := queryList(ctx, tx, scanID, `SELECT a.person_id FROM person_aliases a
			JOIN people p ON p.id = a.person_id AND p.deleted_at IS NULL
			WHERE a.user_id = ? AND a.alias = ? ORDER BY p.name`, userID, name)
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

func scanID(r scanner) (int64, error) {
	var id int64
	err := r.Scan(&id)
	return id, err
}

// PersonSummary is a row of the People page.
type PersonSummary struct {
	Person
	Recommended int // entries they recommended
	Together    int // entries consumed with them
}

// People lists the user's live people by name, with their aliases.
func (s *Store) People(ctx context.Context, userID int64) ([]PersonSummary, error) {
	ps, err := queryList(ctx, s.DB, func(r scanner) (PersonSummary, error) {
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
		FROM people p WHERE p.user_id = ? AND p.deleted_at IS NULL
		ORDER BY p.name COLLATE NOCASE, p.id`, userID)
	return ps, err
}

// Person returns one of the user's live people.
func (s *Store) Person(ctx context.Context, userID, id int64) (Person, error) {
	var p Person
	err := s.DB.QueryRowContext(ctx, `SELECT id, name, coalesce(notes, ''), coalesce(photo_path, '') FROM people
		WHERE id = ? AND user_id = ? AND deleted_at IS NULL`, id, userID).Scan(&p.ID, &p.Name, &p.Notes, &p.Photo)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	p.Aliases, err = queryList(ctx, s.DB, func(r scanner) (string, error) {
		var a string
		return a, r.Scan(&a)
	}, `SELECT alias FROM person_aliases WHERE person_id = ? ORDER BY alias`, id)
	return p, err
}

func (s *Store) AddPerson(ctx context.Context, userID int64, name string) (int64, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return 0, invalid("name", "error.required")
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO people (user_id, name) VALUES (?, ?)`, userID, name)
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
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := mustAffect(tx.ExecContext(ctx, `UPDATE people SET name = ?, notes = ?, updated_at = `+nowSQL+`
			WHERE id = ? AND user_id = ? AND deleted_at IS NULL`, name, nullString(notes), id, userID)); err != nil {
			return err
		}
		old, err := queryList(ctx, tx, func(r scanner) (string, error) {
			var a string
			return a, r.Scan(&a)
		}, `SELECT alias FROM person_aliases WHERE person_id = ?`, id)
		if err != nil {
			return err
		}
		keep := func(list []string, a string) bool {
			return slices.ContainsFunc(list, func(b string) bool { return strings.EqualFold(a, b) })
		}
		for _, a := range old {
			if !keep(aliases, a) {
				if _, err := tx.ExecContext(ctx, `DELETE FROM person_aliases WHERE person_id = ? AND alias = ?`, id, a); err != nil {
					return err
				}
			}
		}
		for _, a := range aliases {
			if a = strings.TrimSpace(a); a != "" && !keep(old, a) {
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO person_aliases (user_id, alias, person_id) VALUES (?, ?, ?)`,
					userID, a, id); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// MergePeople folds person from into person into: their recommendations,
// companionships, plays and aliases move over, from's name becomes an
// alias, and from goes to the Trash marked as merged.
func (s *Store) MergePeople(ctx context.Context, userID, into, from int64) error {
	if into == from {
		return invalid("merge", "error.merge_self")
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM people WHERE id IN (?, ?) AND user_id = ? AND deleted_at IS NULL`,
			into, from, userID).Scan(&n); err != nil {
			return err
		}
		if n != 2 {
			return ErrNotFound
		}
		stmts := []string{
			`UPDATE recommendations SET person_id = :into, updated_at = ` + nowSQL + ` WHERE person_id = :from`,
			`INSERT OR IGNORE INTO pass_people (pass_id, person_id) SELECT pass_id, :into FROM pass_people WHERE person_id = :from`,
			`DELETE FROM pass_people WHERE person_id = :from`,
			`UPDATE play_players SET person_id = :into WHERE person_id = :from
				AND NOT EXISTS (SELECT 1 FROM play_players q WHERE q.play_id = play_players.play_id AND q.person_id = :into)`,
			`INSERT OR IGNORE INTO person_aliases (user_id, alias, person_id) SELECT user_id, alias, :into FROM person_aliases WHERE person_id = :from`,
			`DELETE FROM person_aliases WHERE person_id = :from`,
			`INSERT OR IGNORE INTO person_aliases (user_id, alias, person_id)
				SELECT user_id, name, :into FROM people WHERE id = :from AND name <> (SELECT name FROM people WHERE id = :into) COLLATE NOCASE`,
			`UPDATE people SET photo_path = (SELECT photo_path FROM people WHERE id = :from), updated_at = ` + nowSQL + `
				WHERE id = :into AND photo_path IS NULL AND (SELECT photo_path FROM people WHERE id = :from) IS NOT NULL`,
			`UPDATE people SET merged_into = :into, deleted_at = ` + nowSQL + `, updated_at = ` + nowSQL + ` WHERE id = :from`,
		}
		for _, q := range stmts {
			if _, err := tx.ExecContext(ctx, q, sql.Named("into", into), sql.Named("from", from)); err != nil {
				return err
			}
		}
		return nil
	})
}

// TrashPerson moves a person to the Trash. Their links stay, so restoring
// brings everything back; meanwhile views skip them.
func (s *Store) TrashPerson(ctx context.Context, userID, id int64) error {
	return mustAffect(s.DB.ExecContext(ctx, `UPDATE people SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+`
		WHERE id = ? AND user_id = ? AND deleted_at IS NULL`, id, userID))
}

// SetPersonPhoto sets a person's photo file ("" for none). It returns the
// file it replaces when nothing else uses it any more (a merged person
// can share one), so the caller can delete it.
func (s *Store) SetPersonPhoto(ctx context.Context, userID, id int64, file string) (string, error) {
	var old string
	err := s.tx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT coalesce(photo_path, '') FROM people WHERE id = ? AND user_id = ? AND deleted_at IS NULL`,
			id, userID).Scan(&old)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE people SET photo_path = ?, updated_at = `+nowSQL+` WHERE id = ?`, nullString(file), id); err != nil {
			return err
		}
		if old == "" || old == file {
			old = ""
			return nil
		}
		var used bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM people WHERE photo_path = ?)`, old).Scan(&used); err != nil {
			return err
		}
		if used {
			old = ""
		}
		return nil
	})
	return old, err
}

// PeoplePhotos maps each of the user's live people who has a photo to
// its file: one query for every avatar on a page.
func (s *Store) PeoplePhotos(ctx context.Context, userID int64) (map[int64]string, error) {
	out := map[int64]string{}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, photo_path FROM people WHERE user_id = ? AND deleted_at IS NULL AND photo_path IS NOT NULL`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var file string
		if err := rows.Scan(&id, &file); err != nil {
			return nil, err
		}
		out[id] = file
	}
	return out, rows.Err()
}

// PhotoVisible says whether a photo file is one of the user's people's.
func (s *Store) PhotoVisible(ctx context.Context, userID int64, file string) (bool, error) {
	var ok bool
	err := s.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM people WHERE user_id = ? AND photo_path = ? AND deleted_at IS NULL)`,
		userID, file).Scan(&ok)
	return ok, err
}
