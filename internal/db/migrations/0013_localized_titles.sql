-- Titles in other languages, from the provider: a JSON object by locale,
-- e.g. {"ca": "..."}. Only a title that differs from works.title is kept.
-- NULL: never fetched in other languages; {}: fetched, none different.
-- Provider data (TMDB only so far): not audited, not exported, cleared
-- with the snapshot when it can't be refreshed in time.
ALTER TABLE works ADD COLUMN titles TEXT
    CHECK (titles IS NULL OR (json_valid(titles) AND json_type(titles) = 'object'));

-- v_library exposes it, so lists can show the viewer's title.
DROP VIEW v_library;

-- One row per live library entry, with the common joins done. status is
-- the latest pass's, except that a show whose every season has a done
-- pass is done; NULL means no passes (with in_backlog = 1: backlog only).
-- first_year/last_year come from v_entry_years. Names are joined with ', '.
CREATE VIEW v_library AS
SELECT
  b.entry_id, b.user_id, b.work_id,
  b.type, b.title, b.original_title, b.titles, b.release_year, b.is_custom,
  b.in_backlog, b.backlog_rank, b.notes,
  CASE WHEN b.type = 'show' AND b.seasons_total > 0 AND b.seasons_done = b.seasons_total THEN 'done'
       ELSE (SELECT status FROM v_latest_pass lp WHERE lp.entry_id = b.entry_id) END AS status,
  coalesce((SELECT ongoing FROM v_latest_pass lp WHERE lp.entry_id = b.entry_id), 0) AS ongoing,
  (SELECT score FROM v_current_score cs WHERE cs.entry_id = b.entry_id) AS score,
  (SELECT count(*) FROM v_passes p WHERE p.entry_id = b.entry_id) AS pass_count,
  -- consumed more than once: a pass marked as a repeat, or two passes of
  -- the same work (for shows, of the same season)
  EXISTS (SELECT 1 FROM v_passes p WHERE p.entry_id = b.entry_id AND (p.is_repeat = 1
          OR EXISTS (SELECT 1 FROM v_passes q WHERE q.entry_id = p.entry_id
                     AND q.season_work_id IS p.season_work_id AND q.id <> p.id))) AS repeated,
  (SELECT min(year) FROM v_entry_years y WHERE y.entry_id = b.entry_id) AS first_year,
  (SELECT max(year) FROM v_entry_years y WHERE y.entry_id = b.entry_id) AS last_year,
  (SELECT max(finished) FROM v_passes p WHERE p.entry_id = b.entry_id) AS last_finished,
  b.seasons_total, b.seasons_done,
  (SELECT group_concat(name, ', ') FROM (
     SELECT DISTINCT pe.name FROM recommendations r JOIN people pe ON pe.id = r.person_id
     WHERE r.entry_id = b.entry_id AND r.deleted_at IS NULL AND pe.deleted_at IS NULL ORDER BY pe.name)) AS recommenders,
  (SELECT group_concat(name, ', ') FROM (
     SELECT DISTINCT pe.name FROM v_passes p
     JOIN pass_people pp ON pp.pass_id = p.id JOIN people pe ON pe.id = pp.person_id
     WHERE p.entry_id = b.entry_id AND pe.deleted_at IS NULL ORDER BY pe.name)) AS companions,
  (SELECT group_concat(name, ', ') FROM (
     SELECT t.name FROM entry_tags et JOIN tags t ON t.id = et.tag_id
     WHERE et.entry_id = b.entry_id AND t.deleted_at IS NULL ORDER BY t.name)) AS tags,
  b.added_at
FROM (
  SELECT e.id AS entry_id, e.user_id, e.work_id, e.in_backlog, e.backlog_rank, e.notes, e.added_at,
         w.type, w.title, w.original_title, w.titles, w.release_year, w.is_custom,
         (SELECT count(*) FROM works s WHERE s.parent_id = w.id AND s.deleted_at IS NULL) AS seasons_total,
         (SELECT count(*) FROM works s WHERE s.parent_id = w.id AND s.deleted_at IS NULL
            AND EXISTS (SELECT 1 FROM v_passes p
                        WHERE p.entry_id = e.id AND p.season_work_id = s.id AND p.status = 'done')) AS seasons_done
  FROM library_entries e
  JOIN works w ON w.id = e.work_id
  WHERE e.deleted_at IS NULL
) b;
