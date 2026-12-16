-- Tuning: v_entry_years without recursion, and indexes for a user's
-- deleted entries and for the plays a person was at.
--
-- v_entry_years walked each pass's span one year at a time in a
-- recursive CTE, which SQLite works out whole, for every user, before it
-- can filter by user, entry or year. The same span is now a join on a
-- table of years, which those filters reach; the view's rows are the
-- same, and it gains user_id to filter by. Not audited, not exported.
CREATE TABLE years (year INTEGER PRIMARY KEY) STRICT;

-- Every year a fuzzy date can hold (their CHECK constraints: 1000 to 2999).
INSERT INTO years (year)
WITH RECURSIVE y(n) AS (SELECT 1000 UNION ALL SELECT n + 1 FROM y WHERE n < 2999)
SELECT n FROM y;

DROP VIEW v_entry_years;

-- A year an entry counts in (via: started, finished, span, activity or
-- play), and the pass that puts it there (NULL for a play). A pass that
-- isn't ongoing spans every year from its start to its finish, or to the
-- current year while in progress. Activity and plays are reached from
-- the entry (CROSS JOIN keeps that order), so a filter by user narrows
-- them by index; the planner would otherwise read every user's rows for
-- the year, judging by an average user.
CREATE VIEW v_entry_years AS
SELECT p.entry_id, y.year, 'span' AS via, p.id AS pass_id, p.user_id
FROM v_passes p
JOIN years y ON y.year BETWEEN p.started_year AND max(p.started_year,
  CASE WHEN p.finished_year IS NOT NULL THEN p.finished_year
       WHEN p.status = 'in_progress' THEN CAST(strftime('%Y', 'now', 'localtime') AS INTEGER)
       ELSE p.started_year END)
WHERE p.ongoing = 0 AND p.started_year IS NOT NULL
UNION ALL
SELECT entry_id, started_year, 'started', id, user_id FROM v_passes WHERE started_year IS NOT NULL
UNION ALL
SELECT entry_id, finished_year, 'finished', id, user_id FROM v_passes WHERE finished_year IS NOT NULL
UNION ALL
SELECT e.id, a.year, 'activity', a.pass_id, e.user_id FROM library_entries e
  CROSS JOIN activity a ON a.entry_id = e.id AND a.deleted_at IS NULL
  WHERE e.deleted_at IS NULL
UNION ALL
SELECT e.id, pl.year, 'play', NULL, e.user_id FROM library_entries e
  CROSS JOIN plays pl ON pl.entry_id = e.id AND pl.deleted_at IS NULL AND pl.year IS NOT NULL
  WHERE e.deleted_at IS NULL;

-- A user's deleted entries, which the other indexes on library_entries
-- skip: the Trash lists them, and the export reads them beside the live
-- ones. (An index on every entry by user would take queries over live
-- entries off the narrower indexes that serve them better.)
CREATE INDEX library_entries_deleted ON library_entries(user_id) WHERE deleted_at IS NOT NULL;

-- The plays a person was at: merging people counts and moves them.
CREATE INDEX play_players_person_id ON play_players(person_id) WHERE person_id IS NOT NULL;

