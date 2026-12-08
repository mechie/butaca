-- The same scores, cheaper to look up: an entry's item scores come from
-- its own passes instead of ranking every pass, and a year's scores build
-- v_entry_years once instead of twice.
DROP VIEW v_item_score;
DROP VIEW v_year_score;

-- Each item's score: its most recent scored pass (by finished date, then
-- started, then created).
CREATE VIEW v_item_score AS
SELECT p.entry_id, p.season_work_id, p.score
FROM v_passes p
WHERE p.id = (
  SELECT q.id FROM passes q
  WHERE q.entry_id = p.entry_id AND q.season_work_id IS p.season_work_id
    AND q.deleted_at IS NULL AND q.score IS NOT NULL
  ORDER BY q.finished DESC NULLS LAST, q.started DESC NULLS LAST, q.created_at DESC, q.id DESC
  LIMIT 1);

-- An entry's score in a year: the board-game score on the entry, else the
-- mean, over its items, of each item's scored passes that count in the
-- year (v_entry_years), to one decimal. Only scored entry-years have a row.
CREATE VIEW v_year_score AS
WITH y AS MATERIALIZED (SELECT DISTINCT entry_id, year, pass_id FROM v_entry_years)
SELECT y.entry_id, y.year, e.score
FROM (SELECT DISTINCT entry_id, year FROM y) y
JOIN library_entries e ON e.id = y.entry_id AND e.deleted_at IS NULL
WHERE e.score IS NOT NULL
UNION ALL
SELECT entry_id, year, round(avg(score), 1) FROM (
  SELECT y.entry_id, y.year, avg(p.score) AS score
  FROM y
  JOIN v_passes p ON p.id = y.pass_id AND p.score IS NOT NULL
  JOIN library_entries e ON e.id = y.entry_id AND e.score IS NULL
  GROUP BY y.entry_id, y.year, p.season_work_id)
GROUP BY entry_id, year;
