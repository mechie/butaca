-- v_library's columns read the entry's own live passes once each, rather
-- than through v_passes (the entry is live already) or a subquery per
-- pass, and pick its latest and scored passes by max() over a sort key.
DROP VIEW v_library;

-- One row per live library entry, with the common joins done. status is
-- the latest pass's, except that a show whose every season has a done
-- pass is done unless its latest pass is open; NULL means no passes (with
-- in_backlog = 1: backlog only). finished: done at least once (a show
-- with seasons: each season, or the whole show). first_year/last_year
-- bound the entry's years in v_entry_years. Names are joined with ', '.
--
-- The latest pass (v_latest_pass) and each item's scored pass
-- (v_item_score) are the max() of a key that sorts as their ORDER BY
-- does: each date with NULL lowest, char(1) between fields, the pass ID
-- last. A max() alone picks its row's other columns too.
CREATE VIEW v_library AS
SELECT
  b.entry_id, b.user_id, b.work_id,
  b.type, b.title, b.original_title, b.titles, b.release_year, b.is_custom,
  b.in_backlog, b.backlog_rank, b.notes,
  CASE WHEN b.type = 'show' AND b.seasons_total > 0 AND b.seasons_done = b.seasons_total
            AND coalesce(b.latest, '') NOT IN ('in_progress', 'paused') THEN 'done'
       ELSE b.latest END AS status,
  coalesce((SELECT p.ongoing FROM (
     SELECT p.ongoing, max(iif(coalesce(p.finished, p.started) IS NULL, '0', '1' || coalesce(p.finished, p.started)) || char(1)
                           || p.created_at || char(1) || printf('%019d', p.id))
     FROM passes p WHERE p.entry_id = b.entry_id AND p.deleted_at IS NULL) p), 0) AS ongoing,
  coalesce(b.own_score, (SELECT round(avg(score), 1) FROM (
     SELECT p.score, max(iif(p.finished IS NULL, '0', '1' || p.finished) || char(1)
                         || iif(p.started IS NULL, '0', '1' || p.started) || char(1)
                         || p.created_at || char(1) || printf('%019d', p.id))
     FROM passes p WHERE p.entry_id = b.entry_id AND p.deleted_at IS NULL AND p.score IS NOT NULL
     GROUP BY p.season_work_id))) AS score,
  (SELECT count(*) FROM passes p WHERE p.entry_id = b.entry_id AND p.deleted_at IS NULL) AS pass_count,
  -- consumed more than once: a pass marked as a repeat, or two passes of
  -- the same work (for shows, of the same season)
  coalesce((SELECT max(p.is_repeat) OR count(*) > count(DISTINCT coalesce(p.season_work_id, 0))
     FROM passes p WHERE p.entry_id = b.entry_id AND p.deleted_at IS NULL), 0) AS repeated,
  (SELECT min(year) FROM (
     SELECT min(coalesce(p.started_year, p.finished_year), coalesce(p.finished_year, p.started_year)) AS year
       FROM passes p WHERE p.entry_id = b.entry_id AND p.deleted_at IS NULL
     UNION ALL SELECT a.year FROM activity a WHERE a.entry_id = b.entry_id AND a.deleted_at IS NULL
     UNION ALL SELECT pl.year FROM plays pl WHERE pl.entry_id = b.entry_id AND pl.deleted_at IS NULL)) AS first_year,
  (SELECT max(year) FROM (
     SELECT max(coalesce(p.started_year, p.finished_year), coalesce(p.finished_year, p.started_year)) AS year
       FROM passes p WHERE p.entry_id = b.entry_id AND p.deleted_at IS NULL
     UNION ALL SELECT a.year FROM activity a WHERE a.entry_id = b.entry_id AND a.deleted_at IS NULL
     UNION ALL SELECT pl.year FROM plays pl WHERE pl.entry_id = b.entry_id AND pl.deleted_at IS NULL
     -- an in_progress span with no finish reaches the current year
     UNION ALL SELECT CAST(strftime('%Y', 'now', 'localtime') AS INTEGER) FROM passes p
       WHERE p.entry_id = b.entry_id AND p.deleted_at IS NULL AND p.ongoing = 0 AND p.status = 'in_progress'
         AND p.started_year IS NOT NULL AND p.finished_year IS NULL)) AS last_year,
  (SELECT max(p.finished) FROM passes p WHERE p.entry_id = b.entry_id AND p.deleted_at IS NULL) AS last_finished,
  b.seasons_total, b.seasons_done,
  (SELECT group_concat(name, ', ') FROM (
     SELECT DISTINCT pe.name FROM recommendations r JOIN people pe ON pe.id = r.person_id
     WHERE r.entry_id = b.entry_id AND r.deleted_at IS NULL AND pe.deleted_at IS NULL ORDER BY pe.name)) AS recommenders,
  (SELECT group_concat(name, ', ') FROM (
     SELECT DISTINCT pe.name FROM passes p
     JOIN pass_people pp ON pp.pass_id = p.id JOIN people pe ON pe.id = pp.person_id
     WHERE p.entry_id = b.entry_id AND p.deleted_at IS NULL AND pe.deleted_at IS NULL ORDER BY pe.name)) AS companions,
  (SELECT group_concat(name, ', ') FROM (
     SELECT t.name FROM entry_tags et JOIN tags t ON t.id = et.tag_id
     WHERE et.entry_id = b.entry_id AND t.deleted_at IS NULL ORDER BY t.name)) AS tags,
  b.added_at,
  (b.type = 'show' AND b.seasons_total > 0 AND b.seasons_done = b.seasons_total)
    OR EXISTS (SELECT 1 FROM passes p WHERE p.entry_id = b.entry_id AND p.deleted_at IS NULL AND p.status = 'done'
               AND (b.type <> 'show' OR p.season_work_id IS NULL OR b.seasons_total = 0)) AS finished
FROM (
  SELECT e.id AS entry_id, e.user_id, e.work_id, e.in_backlog, e.backlog_rank, e.notes, e.added_at, e.score AS own_score,
         w.type, w.title, w.original_title, w.titles, w.release_year, w.is_custom,
         (SELECT count(*) FROM works s WHERE s.parent_id = w.id AND s.deleted_at IS NULL) AS seasons_total,
         (SELECT count(DISTINCT s.id) FROM passes p JOIN works s ON s.id = p.season_work_id
          WHERE p.entry_id = e.id AND p.deleted_at IS NULL AND p.status = 'done'
            AND s.parent_id = w.id AND s.deleted_at IS NULL) AS seasons_done,
         (SELECT p.status FROM (
            SELECT p.status, max(iif(coalesce(p.finished, p.started) IS NULL, '0', '1' || coalesce(p.finished, p.started)) || char(1)
                                 || p.created_at || char(1) || printf('%019d', p.id))
            FROM passes p WHERE p.entry_id = e.id AND p.deleted_at IS NULL) p) AS latest
  FROM library_entries e
  JOIN works w ON w.id = e.work_id
  WHERE e.deleted_at IS NULL
) b;
