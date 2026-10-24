-- The M1 schema. docs/schema.md describes it in plain words.
--
-- Conventions:
-- - Fuzzy dates are TEXT: YYYY, YYYY-MM or YYYY-MM-DD (a real date). They
--   sort as strings. Each has a generated *_year column.
-- - System timestamps are UTC, YYYY-MM-DDTHH:MM:SSZ.
-- - Booleans are INTEGER 0/1. JSON is TEXT, checked with json_valid.
-- - User-editable tables have deleted_at; nothing is hard-deleted by the
--   app. Link tables (pass_people, entry_tags, ...) have no data of their
--   own, so removing a link deletes the row.
-- - Every write to these tables is recorded in change_log by triggers that
--   internal/db/audit.go generates from the schema after each migration.

CREATE TABLE users (
    id           INTEGER PRIMARY KEY,
    display_name TEXT NOT NULL,
    auth_subject TEXT NOT NULL UNIQUE COLLATE NOCASE, -- Tailscale login
    locale       TEXT,                                -- NULL: from Accept-Language
    created_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
) STRICT;

-- The shared catalog. A show's seasons are works of type 'show' whose
-- parent_id is the show and sort_index the season number.
CREATE TABLE works (
    id             INTEGER PRIMARY KEY,
    type           TEXT NOT NULL CHECK (type IN ('movie','show','book','comic','game','podcast','live_event','board_game','other')),
    title          TEXT NOT NULL CHECK (title <> ''),
    original_title TEXT,
    release_date   TEXT CHECK (release_date IS NULL
                       OR release_date GLOB '[12][0-9][0-9][0-9]'
                       OR (release_date GLOB '[12][0-9][0-9][0-9]-[01][0-9]' AND substr(release_date,6,2) BETWEEN '01' AND '12')
                       OR (release_date GLOB '[12][0-9][0-9][0-9]-[01][0-9]-[0-3][0-9]' AND date(release_date) = release_date)),
    parent_id      INTEGER REFERENCES works(id),
    sort_index     INTEGER,
    external_ids   TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(external_ids) AND json_type(external_ids) = 'object'),
    metadata       TEXT CHECK (metadata IS NULL OR json_valid(metadata)), -- raw provider snapshot; not audited
    cover_path     TEXT,
    is_custom      INTEGER NOT NULL DEFAULT 0 CHECK (is_custom IN (0,1)),
    created_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    deleted_at     TEXT,
    release_year   INTEGER GENERATED ALWAYS AS (CAST(substr(release_date, 1, 4) AS INTEGER)) VIRTUAL,
    CHECK (parent_id IS NULL OR parent_id <> id)
) STRICT;
CREATE INDEX works_parent ON works(parent_id, sort_index) WHERE parent_id IS NOT NULL;

CREATE TABLE people (
    id         INTEGER PRIMARY KEY,
    user_id    INTEGER NOT NULL REFERENCES users(id),
    name       TEXT NOT NULL CHECK (name <> ''),
    notes      TEXT,
    merged_into INTEGER REFERENCES people(id), -- set, with deleted_at, when merged
    source_ref TEXT,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    deleted_at TEXT
) STRICT;
CREATE INDEX people_user ON people(user_id);

-- One alias may name several people ("parents"); aliases are whole tokens.
CREATE TABLE person_aliases (
    user_id   INTEGER NOT NULL REFERENCES users(id),
    alias     TEXT NOT NULL COLLATE NOCASE CHECK (alias <> ''),
    person_id INTEGER NOT NULL REFERENCES people(id),
    PRIMARY KEY (user_id, alias, person_id)
) STRICT;
CREATE INDEX person_aliases_person ON person_aliases(person_id);

-- A user's relationship with a work. score is for board games only (they
-- are rated once); everything else is scored per pass.
CREATE TABLE library_entries (
    id           INTEGER PRIMARY KEY,
    user_id      INTEGER NOT NULL REFERENCES users(id),
    work_id      INTEGER NOT NULL REFERENCES works(id),
    in_backlog   INTEGER NOT NULL DEFAULT 0 CHECK (in_backlog IN (0,1)),
    backlog_rank TEXT,  -- fractional index; compare as strings (BINARY)
    score        INTEGER CHECK (score BETWEEN 1 AND 10),
    notes        TEXT,
    source_ref   TEXT,
    source_order INTEGER,
    added_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    deleted_at   TEXT,
    CHECK (in_backlog = 0 OR backlog_rank IS NOT NULL)
) STRICT;
-- Live entries only, so a work can be added again after its entry is
-- trashed (restoring the old one then fails until one of them is gone).
CREATE UNIQUE INDEX library_entries_work ON library_entries(user_id, work_id) WHERE deleted_at IS NULL;
CREATE INDEX library_entries_backlog ON library_entries(user_id, backlog_rank) WHERE in_backlog = 1 AND deleted_at IS NULL;

CREATE TABLE recommendations (
    id         INTEGER PRIMARY KEY,
    entry_id   INTEGER NOT NULL REFERENCES library_entries(id),
    person_id  INTEGER REFERENCES people(id),
    free_text  TEXT,  -- a source that isn't a person: "a podcast episode"
    date       TEXT CHECK (date IS NULL
                   OR date GLOB '[12][0-9][0-9][0-9]'
                   OR (date GLOB '[12][0-9][0-9][0-9]-[01][0-9]' AND substr(date,6,2) BETWEEN '01' AND '12')
                   OR (date GLOB '[12][0-9][0-9][0-9]-[01][0-9]-[0-3][0-9]' AND date(date) = date)),
    note       TEXT,
    source_ref TEXT,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    deleted_at TEXT,
    CHECK (person_id IS NOT NULL OR coalesce(free_text, '') <> '')
) STRICT;
CREATE INDEX recommendations_entry ON recommendations(entry_id);
CREATE INDEX recommendations_person ON recommendations(person_id);

CREATE TABLE tags (
    id         INTEGER PRIMARY KEY,
    user_id    INTEGER NOT NULL REFERENCES users(id),
    name       TEXT NOT NULL COLLATE NOCASE CHECK (name <> ''),
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    deleted_at TEXT
) STRICT;
CREATE UNIQUE INDEX tags_name ON tags(user_id, name) WHERE deleted_at IS NULL;

CREATE TABLE entry_tags (
    entry_id INTEGER NOT NULL REFERENCES library_entries(id),
    tag_id   INTEGER NOT NULL REFERENCES tags(id),
    PRIMARY KEY (entry_id, tag_id)
) STRICT;
CREATE INDEX entry_tags_tag ON entry_tags(tag_id);

-- One time the user consumed a work. For shows, season_work_id says which
-- season. ongoing: in progress, caught up, still releasing.
CREATE TABLE passes (
    id             INTEGER PRIMARY KEY,
    entry_id       INTEGER NOT NULL REFERENCES library_entries(id),
    season_work_id INTEGER REFERENCES works(id),
    status         TEXT NOT NULL CHECK (status IN ('in_progress','paused','done','dropped')),
    ongoing        INTEGER NOT NULL DEFAULT 0 CHECK (ongoing IN (0,1)),
    started        TEXT CHECK (started IS NULL
                       OR started GLOB '[12][0-9][0-9][0-9]'
                       OR (started GLOB '[12][0-9][0-9][0-9]-[01][0-9]' AND substr(started,6,2) BETWEEN '01' AND '12')
                       OR (started GLOB '[12][0-9][0-9][0-9]-[01][0-9]-[0-3][0-9]' AND date(started) = started)),
    finished       TEXT CHECK (finished IS NULL
                       OR finished GLOB '[12][0-9][0-9][0-9]'
                       OR (finished GLOB '[12][0-9][0-9][0-9]-[01][0-9]' AND substr(finished,6,2) BETWEEN '01' AND '12')
                       OR (finished GLOB '[12][0-9][0-9][0-9]-[01][0-9]-[0-3][0-9]' AND date(finished) = finished)),
    score          INTEGER CHECK (score BETWEEN 1 AND 10),
    notes          TEXT,
    format         TEXT,  -- print | ebook | audio | cinema | ...
    platform       TEXT,  -- PC, Switch, ...
    completion     TEXT CHECK (completion IN ('beaten','100%','endless')),
    hours          REAL CHECK (hours >= 0),
    progress       TEXT,  -- free text: "vol 7"
    details        TEXT CHECK (details IS NULL OR (json_valid(details) AND json_type(details) = 'object')), -- venue, city, performers
    is_repeat      INTEGER NOT NULL DEFAULT 0 CHECK (is_repeat IN (0,1)), -- a rewatch whose earlier pass isn't recorded
    source_ref     TEXT,
    source_order   INTEGER,
    created_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    deleted_at     TEXT,
    started_year   INTEGER GENERATED ALWAYS AS (CAST(substr(started, 1, 4) AS INTEGER)) VIRTUAL,
    finished_year  INTEGER GENERATED ALWAYS AS (CAST(substr(finished, 1, 4) AS INTEGER)) VIRTUAL,
    -- Compared at the coarser of the two precisions: started 2019-03,
    -- finished 2019 is fine.
    CHECK (started IS NULL OR finished IS NULL
           OR substr(finished, 1, min(length(started), length(finished)))
              >= substr(started, 1, min(length(started), length(finished))))
) STRICT;
CREATE INDEX passes_entry ON passes(entry_id);
CREATE INDEX passes_season ON passes(season_work_id) WHERE season_work_id IS NOT NULL;

CREATE TABLE pass_people (
    pass_id   INTEGER NOT NULL REFERENCES passes(id),
    person_id INTEGER NOT NULL REFERENCES people(id),
    PRIMARY KEY (pass_id, person_id)
) STRICT;
CREATE INDEX pass_people_person ON pass_people(person_id);

-- "Consumed in year Y" evidence that isn't a pass's start or finish, e.g.
-- an ongoing serial read in 2024.
CREATE TABLE activity (
    id         INTEGER PRIMARY KEY,
    entry_id   INTEGER NOT NULL REFERENCES library_entries(id),
    pass_id    INTEGER REFERENCES passes(id),
    date       TEXT NOT NULL CHECK (
                   date GLOB '[12][0-9][0-9][0-9]'
                   OR (date GLOB '[12][0-9][0-9][0-9]-[01][0-9]' AND substr(date,6,2) BETWEEN '01' AND '12')
                   OR (date GLOB '[12][0-9][0-9][0-9]-[01][0-9]-[0-3][0-9]' AND date(date) = date)),
    note       TEXT,
    source_ref TEXT,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    deleted_at TEXT,
    year       INTEGER GENERATED ALWAYS AS (CAST(substr(date, 1, 4) AS INTEGER)) VIRTUAL
) STRICT;
CREATE INDEX activity_entry ON activity(entry_id);

-- Board games have plays instead of passes.
CREATE TABLE plays (
    id         INTEGER PRIMARY KEY,
    entry_id   INTEGER NOT NULL REFERENCES library_entries(id),
    date       TEXT CHECK (date IS NULL
                   OR date GLOB '[12][0-9][0-9][0-9]'
                   OR (date GLOB '[12][0-9][0-9][0-9]-[01][0-9]' AND substr(date,6,2) BETWEEN '01' AND '12')
                   OR (date GLOB '[12][0-9][0-9][0-9]-[01][0-9]-[0-3][0-9]' AND date(date) = date)),
    outcome    TEXT CHECK (outcome IN ('competitive','coop_win','coop_loss')),
    notes      TEXT,
    source_ref TEXT,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    deleted_at TEXT,
    year       INTEGER GENERATED ALWAYS AS (CAST(substr(date, 1, 4) AS INTEGER)) VIRTUAL
) STRICT;
CREATE INDEX plays_entry ON plays(entry_id);

-- The user is a player row with is_self = 1 and no person.
CREATE TABLE play_players (
    play_id   INTEGER NOT NULL REFERENCES plays(id),
    person_id INTEGER REFERENCES people(id),
    is_self   INTEGER NOT NULL DEFAULT 0 CHECK (is_self IN (0,1)),
    is_winner INTEGER NOT NULL DEFAULT 0 CHECK (is_winner IN (0,1)),
    score     INTEGER,
    CHECK ((is_self = 1) = (person_id IS NULL))
) STRICT;
CREATE UNIQUE INDEX play_players_person ON play_players(play_id, coalesce(person_id, 0));

-- Groupings across types. user_id NULL: shared, filled from providers.
CREATE TABLE collections (
    id           INTEGER PRIMARY KEY,
    user_id      INTEGER REFERENCES users(id),
    name         TEXT NOT NULL CHECK (name <> ''),
    kind         TEXT NOT NULL CHECK (kind IN ('series','franchise','creator','custom')),
    external_ids TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(external_ids) AND json_type(external_ids) = 'object'),
    notes        TEXT,
    created_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    deleted_at   TEXT
) STRICT;

CREATE TABLE collection_works (
    collection_id INTEGER NOT NULL REFERENCES collections(id),
    work_id       INTEGER NOT NULL REFERENCES works(id),
    position      INTEGER,
    PRIMARY KEY (collection_id, work_id)
) STRICT;
CREATE INDEX collection_works_work ON collection_works(work_id);

-- Written only by the audit triggers. op: insert | update | delete
-- (deleted_at set, or a link row removed) | restore (deleted_at cleared) |
-- purge (a row with deleted_at hard-deleted, by a deliberate CLI action).
-- user_id is the owner of the row (NULL for the shared catalog).
CREATE TABLE change_log (
    id         INTEGER PRIMARY KEY,
    user_id    INTEGER,
    table_name TEXT NOT NULL,
    row_id     INTEGER NOT NULL,
    op         TEXT NOT NULL CHECK (op IN ('insert','update','delete','restore','purge')),
    before     TEXT CHECK (before IS NULL OR json_valid(before)),
    after      TEXT CHECK (after IS NULL OR json_valid(after)),
    at         TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
) STRICT;
CREATE INDEX change_log_row ON change_log(table_name, row_id);
CREATE INDEX change_log_user ON change_log(user_id, id);

-- Live rows only, with the owning user, so the views below stay short.
CREATE VIEW v_passes AS
SELECT p.*, e.user_id, e.work_id
FROM passes p
JOIN library_entries e ON e.id = p.entry_id AND e.deleted_at IS NULL
WHERE p.deleted_at IS NULL;

-- Year membership: which years each entry counts as consumed in. via says
-- which rule put it there:
--  started/finished: a pass started or finished in that year;
--  span: a pass that isn't ongoing covers every year from start to finish;
--        an in_progress one with no finish extends to the current year;
--  activity: an activity row; play: a board game play.
-- Ongoing passes count only through started/finished and activity, so a
-- serial paused for years doesn't claim them. Use DISTINCT entry_id, year.
CREATE VIEW v_entry_years AS
WITH RECURSIVE
  now_year(y) AS (SELECT CAST(strftime('%Y', 'now', 'localtime') AS INTEGER)),
  spans(pass_id, entry_id, y, last) AS (
    SELECT id, entry_id, started_year,
           CASE WHEN finished_year IS NOT NULL THEN finished_year
                WHEN status = 'in_progress' THEN max(started_year, (SELECT y FROM now_year))
                ELSE started_year END
    FROM v_passes
    WHERE ongoing = 0 AND started_year IS NOT NULL
    UNION ALL
    SELECT pass_id, entry_id, y + 1, last FROM spans WHERE y < last
  )
SELECT entry_id, y AS year, 'span' AS via, pass_id FROM spans
UNION ALL
SELECT entry_id, started_year, 'started', id FROM v_passes WHERE started_year IS NOT NULL
UNION ALL
SELECT entry_id, finished_year, 'finished', id FROM v_passes WHERE finished_year IS NOT NULL
UNION ALL
SELECT a.entry_id, a.year, 'activity', a.pass_id FROM activity a
  JOIN library_entries e ON e.id = a.entry_id AND e.deleted_at IS NULL
  WHERE a.deleted_at IS NULL
UNION ALL
SELECT pl.entry_id, pl.year, 'play', NULL FROM plays pl
  JOIN library_entries e ON e.id = pl.entry_id AND e.deleted_at IS NULL
  WHERE pl.deleted_at IS NULL AND pl.year IS NOT NULL;

-- The latest pass of each entry: by finish date, else start date, then
-- creation. Its status is the entry's status.
CREATE VIEW v_latest_pass AS
SELECT e.id AS entry_id, p.id AS pass_id, p.status, p.ongoing
FROM library_entries e
JOIN passes p ON p.id = (
  SELECT q.id FROM passes q
  WHERE q.entry_id = e.id AND q.deleted_at IS NULL
  ORDER BY coalesce(q.finished, q.started) DESC NULLS LAST, q.created_at DESC, q.id DESC
  LIMIT 1)
WHERE e.deleted_at IS NULL;

-- The score shown for an entry: the board-game score on the entry, else
-- the most recent scored pass (by finished date, then started, then
-- created).
CREATE VIEW v_current_score AS
SELECT e.id AS entry_id,
       coalesce(e.score, (
         SELECT p.score FROM passes p
         WHERE p.entry_id = e.id AND p.deleted_at IS NULL AND p.score IS NOT NULL
         ORDER BY p.finished DESC NULLS LAST, p.started DESC NULLS LAST, p.created_at DESC, p.id DESC
         LIMIT 1)) AS score
FROM library_entries e
WHERE e.deleted_at IS NULL;

-- One row per live library entry, with the common joins done. status is
-- the latest pass's, except that a show whose every season has a done
-- pass is done; NULL means no passes (with in_backlog = 1: backlog only).
-- first_year/last_year come from v_entry_years. Names are joined with ', '.
CREATE VIEW v_library AS
SELECT
  b.entry_id, b.user_id, b.work_id,
  b.type, b.title, b.original_title, b.release_year, b.is_custom,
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
         w.type, w.title, w.original_title, w.release_year, w.is_custom,
         (SELECT count(*) FROM works s WHERE s.parent_id = w.id AND s.deleted_at IS NULL) AS seasons_total,
         (SELECT count(*) FROM works s WHERE s.parent_id = w.id AND s.deleted_at IS NULL
            AND EXISTS (SELECT 1 FROM v_passes p
                        WHERE p.entry_id = e.id AND p.season_work_id = s.id AND p.status = 'done')) AS seasons_done
  FROM library_entries e
  JOIN works w ON w.id = e.work_id
  WHERE e.deleted_at IS NULL
) b;
