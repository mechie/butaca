-- An entry's score is the mean of its items' scores, an item being the
-- work or, for shows, a season (or the whole show). A show is no longer
-- scored by whichever season was scored last.
DROP VIEW v_current_score;

-- Each item's score: its most recent scored pass (by finished date, then
-- started, then created).
CREATE VIEW v_item_score AS
SELECT entry_id, season_work_id, score FROM (
  SELECT p.entry_id, p.season_work_id, p.score,
         row_number() OVER (PARTITION BY p.entry_id, p.season_work_id
           ORDER BY p.finished DESC NULLS LAST, p.started DESC NULLS LAST, p.created_at DESC, p.id DESC) AS n
  FROM v_passes p WHERE p.score IS NOT NULL)
WHERE n = 1;

-- The score shown for an entry: the board-game score on the entry, else
-- the mean of its items' scores, to one decimal.
CREATE VIEW v_current_score AS
SELECT e.id AS entry_id,
       coalesce(e.score, (SELECT round(avg(i.score), 1) FROM v_item_score i WHERE i.entry_id = e.id)) AS score
FROM library_entries e
WHERE e.deleted_at IS NULL;

-- An entry's score in a year: the board-game score on the entry, else the
-- mean, over its items, of each item's scored passes that count in the
-- year (v_entry_years), to one decimal. Only scored entry-years have a row.
CREATE VIEW v_year_score AS
SELECT y.entry_id, y.year, e.score
FROM (SELECT DISTINCT entry_id, year FROM v_entry_years) y
JOIN library_entries e ON e.id = y.entry_id AND e.deleted_at IS NULL
WHERE e.score IS NOT NULL
UNION ALL
SELECT entry_id, year, round(avg(score), 1) FROM (
  SELECT y.entry_id, y.year, avg(p.score) AS score
  FROM (SELECT DISTINCT entry_id, year, pass_id FROM v_entry_years WHERE pass_id IS NOT NULL) y
  JOIN v_passes p ON p.id = y.pass_id AND p.score IS NOT NULL
  JOIN library_entries e ON e.id = y.entry_id AND e.score IS NULL
  GROUP BY y.entry_id, y.year, p.season_work_id)
GROUP BY entry_id, year;
