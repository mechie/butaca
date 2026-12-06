package store

import (
	"context"
	"slices"

	"github.com/mechie/butaca/internal/fuzzy"
)

// NewSeasons is a show the user had finished that has seasons since.
type NewSeasons struct {
	Row
	Out    []NewSeason // aired, in order
	Coming []NewSeason // announced: no date yet, or later than today
}

type NewSeason struct {
	ID         int64
	Number     int
	Title      string
	Release    fuzzy.Date
	unreleased bool
}

// NewSeasons lists the user's shows with new seasons: those with seasons
// out first (latest first), then those with only announced ones
// (soonest first). A show counts when its latest pass is done, none is
// in progress or paused, and it isn't on the backlog. Its news are the
// provider seasons after the last one with a pass that came out after
// the later of when the show was last finished and when its news were
// last skipped, and announced ones added to the catalog after that
// skip. Seasons already out when the user stopped watching were their
// choice, not news.
func (s *Store) NewSeasons(ctx context.Context, userID int64, today fuzzy.Date) ([]NewSeasons, error) {
	type candidate struct {
		row            Row
		season         NewSeason
		since          fuzzy.Date
		known, skipped string
	}
	cands, err := queryList(ctx, s.DB, func(r scanner) (candidate, error) {
		var c candidate
		var rel, fin string
		row, err := scanRow(extraScan{r, []any{&c.season.ID, &c.season.Number, &c.season.Title, &rel, &c.season.unreleased, &fin, &c.skipped, &c.known}})
		c.row, c.season.Release, c.since = row, fuzzy.Date(rel), fuzzy.Date(fin)
		if len(c.skipped) >= 10 {
			if seen := fuzzy.Date(c.skipped[:10]); c.since == "" || c.since.Before(seen) {
				c.since = seen
			}
		}
		return c, err
	}, `SELECT `+rowColumns(ctx)+`, se.id, se.sort_index, `+shownTitle(ctx, "se")+`, coalesce(se.release_date, ''), `+unreleasedSQL("se")+`,
			coalesce(l.last_finished, (SELECT substr(max(p.created_at), 1, 10) FROM v_passes p
				WHERE p.entry_id = l.entry_id AND p.status = 'done'), ''),
			coalesce(e.news_seen_at, ''), se.created_at
		FROM v_library l
		JOIN library_entries e ON e.id = l.entry_id
		JOIN works se ON se.parent_id = l.work_id AND se.deleted_at IS NULL AND se.is_custom = 0
		WHERE l.user_id = ? AND l.type = 'show' AND l.status = 'done' AND l.in_backlog = 0
			AND NOT EXISTS (SELECT 1 FROM v_passes p WHERE p.entry_id = l.entry_id AND p.status IN ('in_progress', 'paused'))
			AND se.sort_index > coalesce((SELECT max(sw.sort_index) FROM v_passes p
				JOIN works sw ON sw.id = p.season_work_id WHERE p.entry_id = l.entry_id), 0)
		ORDER BY l.entry_id, se.sort_index`, userID)
	if err != nil {
		return nil, err
	}
	var out []NewSeasons
	for _, c := range cands {
		aired := !c.season.unreleased && c.season.Release != "" && !today.Before(c.season.Release)
		if aired && !c.since.Before(c.season.Release) || !aired && c.skipped != "" && c.known <= c.skipped {
			continue
		}
		if n := len(out); n == 0 || out[n-1].EntryID != c.row.EntryID {
			out = append(out, NewSeasons{Row: c.row})
		}
		ns := &out[len(out)-1]
		if aired {
			ns.Out = append(ns.Out, c.season)
		} else {
			ns.Coming = append(ns.Coming, c.season)
		}
	}
	slices.SortStableFunc(out, func(a, b NewSeasons) int {
		switch {
		case len(a.Out) > 0 && len(b.Out) > 0:
			return b.Out[len(b.Out)-1].Release.Compare(a.Out[len(a.Out)-1].Release)
		case len(a.Out) > 0:
			return -1
		case len(b.Out) > 0:
			return 1
		}
		return a.Coming[0].Release.Compare(b.Coming[0].Release)
	})
	return out, nil
}

// SkipNews marks an entry's news as seen now: they leave the inbox until
// something newer comes.
func (s *Store) SkipNews(ctx context.Context, userID, entryID int64) error {
	return mustAffect(s.DB.ExecContext(ctx, `UPDATE library_entries SET news_seen_at = `+nowSQL+`, updated_at = `+nowSQL+`
		WHERE id = ? AND user_id = ? AND deleted_at IS NULL`, entryID, userID))
}

// extraScan scans a row's leading columns into the caller's targets and
// the rest into dst.
type extraScan struct {
	r   scanner
	dst []any
}

func (e extraScan) Scan(dest ...any) error { return e.r.Scan(append(dest, e.dst...)...) }
