-- Spike subset of the spec schema: just enough to exercise fuzzy dates,
-- generated year columns and the year-membership view. Not the real schema.

CREATE TABLE works (
    id         INTEGER PRIMARY KEY,
    type       TEXT NOT NULL CHECK (type IN ('movie','show','book','comic','game','podcast','live_event','board_game','other')),
    title      TEXT NOT NULL,
    parent_id  INTEGER REFERENCES works(id),
    metadata   TEXT CHECK (metadata IS NULL OR json_valid(metadata))
) STRICT;

CREATE TABLE library_entries (
    id          INTEGER PRIMARY KEY,
    user_id     INTEGER NOT NULL,
    work_id     INTEGER NOT NULL REFERENCES works(id),
    in_backlog  INTEGER NOT NULL DEFAULT 0,
    deleted_at  TEXT,
    UNIQUE (user_id, work_id)
) STRICT;

-- A fuzzy date is YYYY, YYYY-MM or YYYY-MM-DD; day precision must be a real date.
CREATE TABLE passes (
    id         INTEGER PRIMARY KEY,
    entry_id   INTEGER NOT NULL REFERENCES library_entries(id),
    status     TEXT NOT NULL CHECK (status IN ('in_progress','paused','done','dropped')),
    ongoing    INTEGER NOT NULL DEFAULT 0 CHECK (ongoing IN (0,1)),
    started    TEXT CHECK (started IS NULL
                   OR started GLOB '[12][0-9][0-9][0-9]'
                   OR (started GLOB '[12][0-9][0-9][0-9]-[01][0-9]' AND substr(started,6,2) BETWEEN '01' AND '12')
                   OR (started GLOB '[12][0-9][0-9][0-9]-[01][0-9]-[0-3][0-9]' AND date(started) = started)),
    finished   TEXT CHECK (finished IS NULL
                   OR finished GLOB '[12][0-9][0-9][0-9]'
                   OR (finished GLOB '[12][0-9][0-9][0-9]-[01][0-9]' AND substr(finished,6,2) BETWEEN '01' AND '12')
                   OR (finished GLOB '[12][0-9][0-9][0-9]-[01][0-9]-[0-3][0-9]' AND date(finished) = finished)),
    score      INTEGER CHECK (score BETWEEN 1 AND 10),
    deleted_at TEXT,
    started_year  INTEGER GENERATED ALWAYS AS (CAST(substr(started, 1, 4) AS INTEGER)) VIRTUAL,
    finished_year INTEGER GENERATED ALWAYS AS (CAST(substr(finished, 1, 4) AS INTEGER)) VIRTUAL
) STRICT;

CREATE TABLE activity (
    id         INTEGER PRIMARY KEY,
    entry_id   INTEGER NOT NULL REFERENCES library_entries(id),
    pass_id    INTEGER REFERENCES passes(id),
    date       TEXT NOT NULL,
    deleted_at TEXT,
    year       INTEGER GENERATED ALWAYS AS (CAST(substr(date, 1, 4) AS INTEGER)) VIRTUAL
) STRICT;

CREATE TABLE plays (
    id         INTEGER PRIMARY KEY,
    entry_id   INTEGER NOT NULL REFERENCES library_entries(id),
    date       TEXT,
    deleted_at TEXT,
    year       INTEGER GENERATED ALWAYS AS (CAST(substr(date, 1, 4) AS INTEGER)) VIRTUAL
) STRICT;

-- Year membership (spec, "Year membership"):
--  1. any pass started or finished in Y;
--  2. non-ongoing passes: every year between started and finished; an
--     in_progress pass with no finish extends to the current year;
--  3. any activity row dated in Y (and, for board games, any play).
-- Ongoing passes only count through rule 1 and activity rows.
-- The year span uses a bounded recursive CTE instead of a years table.
CREATE VIEW v_entry_years AS
WITH RECURSIVE
  now_year(y) AS (SELECT CAST(strftime('%Y', 'now', 'localtime') AS INTEGER)),
  live_passes AS (
    SELECT p.* FROM passes p
    JOIN library_entries e ON e.id = p.entry_id AND e.deleted_at IS NULL
    WHERE p.deleted_at IS NULL
  ),
  spans(pass_id, entry_id, y, last) AS (
    SELECT id, entry_id, started_year,
           CASE WHEN finished_year IS NOT NULL THEN finished_year
                WHEN status = 'in_progress' THEN (SELECT y FROM now_year)
                ELSE started_year END
    FROM live_passes
    WHERE ongoing = 0 AND started_year IS NOT NULL
    UNION ALL
    SELECT pass_id, entry_id, y + 1, last FROM spans WHERE y < last
  )
SELECT entry_id, y AS year, 'span' AS via, pass_id FROM spans
UNION
SELECT entry_id, started_year, 'started', id FROM live_passes WHERE started_year IS NOT NULL
UNION
SELECT entry_id, finished_year, 'finished', id FROM live_passes WHERE finished_year IS NOT NULL
UNION
SELECT a.entry_id, a.year, 'activity', a.pass_id FROM activity a
  JOIN library_entries e ON e.id = a.entry_id AND e.deleted_at IS NULL
  WHERE a.deleted_at IS NULL
UNION
SELECT pl.entry_id, pl.year, 'play', NULL FROM plays pl
  JOIN library_entries e ON e.id = pl.entry_id AND e.deleted_at IS NULL
  WHERE pl.deleted_at IS NULL AND pl.year IS NOT NULL;
