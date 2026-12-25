-- Steam achievements. Each sync counts what the user has unlocked in the
-- games they've played; a job per game whose count changed then reads
-- which, and when. Names, rarity and icons are the game's, not the
-- user's, and are read only for games in someone's library.
ALTER TABLE steam_games ADD COLUMN achievements INTEGER NOT NULL DEFAULT 0 CHECK (achievements >= 0); -- how many the game has; 0: none, or not asked yet
ALTER TABLE steam_games ADD COLUMN unlocked INTEGER NOT NULL DEFAULT 0 CHECK (unlocked >= 0);         -- how many of them the user has
ALTER TABLE steam_games ADD COLUMN unlocks_for INTEGER; -- the unlocked count steam_unlocks was last read for; NULL: never
ALTER TABLE steam_games ADD COLUMN undated_at TEXT;     -- when Steam last wouldn't give their dates; NULL: it did, or wasn't asked

-- A game's achievements, as Steam describes them. Shared by everyone who
-- owns it, rewritten when read again (monthly).
CREATE TABLE steam_achievements (
    id          INTEGER PRIMARY KEY,
    app_id      INTEGER NOT NULL CHECK (app_id > 0),
    key         TEXT NOT NULL,              -- Steam's internal name
    name        TEXT NOT NULL,              -- English: Steam has no Catalan
    description TEXT NOT NULL DEFAULT '',
    hidden      INTEGER NOT NULL DEFAULT 0 CHECK (hidden IN (0, 1)), -- a secret until it's unlocked
    rarity      REAL CHECK (rarity BETWEEN 0 AND 100), -- percentage of the game's players who have it; NULL: unknown
    icon        TEXT NOT NULL DEFAULT '',   -- its file name at Steam
    icon_path   TEXT,                       -- the downloaded file; '': it couldn't be had; NULL: not yet
    fetched_at  TEXT NOT NULL,
    UNIQUE (app_id, key)
) STRICT;
CREATE INDEX steam_achievements_icon ON steam_achievements(icon_path) WHERE icon_path <> '';

-- What each user has unlocked. A key may have no steam_achievements row
-- (the game isn't in a library, or the achievement was withdrawn).
CREATE TABLE steam_unlocks (
    id          INTEGER PRIMARY KEY,
    user_id     INTEGER NOT NULL REFERENCES users(id),
    app_id      INTEGER NOT NULL CHECK (app_id > 0),
    key         TEXT NOT NULL,
    unlocked_at TEXT,                       -- UTC; NULL: Steam gave no date
    UNIQUE (user_id, app_id, key)
) STRICT;

CREATE INDEX steam_games_igdb ON steam_games(user_id, igdb_id) WHERE igdb_id IS NOT NULL;

-- A live game entry's Steam apps: the one its work names, and those of its
-- IGDB game that no other entry names; the first entry's, if several could
-- have one. Usually one; two when the user owns two editions of a game.
CREATE INDEX works_steam ON works(CAST(external_ids ->> '$.steam' AS INTEGER)) WHERE external_ids ->> '$.steam' IS NOT NULL;
CREATE INDEX works_igdb ON works(CAST(external_ids ->> '$.igdb' AS INTEGER)) WHERE external_ids ->> '$.igdb' IS NOT NULL;
CREATE VIEW v_steam_games AS
SELECT e.user_id, e.id AS entry_id, g.app_id, g.minutes, g.last_played, g.unlocked, g.achievements
FROM library_entries e
JOIN works w ON w.id = e.work_id AND w.type = 'game' AND w.deleted_at IS NULL
JOIN steam_games g ON g.user_id = e.user_id AND g.app_id = CAST(w.external_ids ->> '$.steam' AS INTEGER)
WHERE e.deleted_at IS NULL AND NOT EXISTS (
    SELECT 1 FROM works sw JOIN library_entries se ON se.work_id = sw.id AND se.user_id = e.user_id AND se.deleted_at IS NULL
    WHERE se.id < e.id AND sw.type = 'game' AND sw.deleted_at IS NULL AND sw.external_ids ->> '$.steam' IS NOT NULL
      AND CAST(sw.external_ids ->> '$.steam' AS INTEGER) = g.app_id)
UNION ALL
SELECT e.user_id, e.id, g.app_id, g.minutes, g.last_played, g.unlocked, g.achievements
FROM library_entries e
JOIN works w ON w.id = e.work_id AND w.type = 'game' AND w.deleted_at IS NULL
JOIN steam_games g ON g.user_id = e.user_id AND g.igdb_id = CAST(w.external_ids ->> '$.igdb' AS INTEGER)
WHERE e.deleted_at IS NULL AND NOT EXISTS (
    SELECT 1 FROM works sw JOIN library_entries se ON se.work_id = sw.id AND se.user_id = e.user_id AND se.deleted_at IS NULL
    WHERE sw.type = 'game' AND sw.deleted_at IS NULL AND sw.external_ids ->> '$.steam' IS NOT NULL
      AND CAST(sw.external_ids ->> '$.steam' AS INTEGER) = g.app_id)
  AND NOT EXISTS (
    SELECT 1 FROM works sw JOIN library_entries se ON se.work_id = sw.id AND se.user_id = e.user_id AND se.deleted_at IS NULL
    WHERE se.id < e.id AND sw.type = 'game' AND sw.deleted_at IS NULL AND sw.external_ids ->> '$.igdb' IS NOT NULL
      AND CAST(sw.external_ids ->> '$.igdb' AS INTEGER) = g.igdb_id);

-- Those with achievements.
CREATE VIEW v_steam_progress AS
SELECT user_id, entry_id, app_id, unlocked, achievements, unlocked >= achievements AS complete
FROM v_steam_games WHERE achievements > 0;

-- Two new problems: a game with every achievement unlocked that no pass
-- marks as 100% (its fingerprint is how many achievements that was), and
-- one played on Steam with no pass (whether all were unlocked).
-- SQLite can't change a CHECK in place, so the table is rebuilt.
PRAGMA legacy_alter_table = ON;
ALTER TABLE health_dismissals RENAME TO health_dismissals_old;
CREATE TABLE health_dismissals (
    id              INTEGER PRIMARY KEY,
    user_id         INTEGER NOT NULL REFERENCES users(id),
    problem         TEXT NOT NULL CHECK (problem IN ('dates', 'people', 'twice', 'covers', 'unmarked', 'unlogged')),
    pass_id         INTEGER REFERENCES passes(id),
    entry_id        INTEGER REFERENCES library_entries(id),
    other_entry_id  INTEGER REFERENCES library_entries(id),
    person_id       INTEGER REFERENCES people(id),
    other_person_id INTEGER REFERENCES people(id),
    fingerprint     TEXT NOT NULL,
    created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    deleted_at      TEXT,
    CHECK ((pass_id IS NOT NULL) = (problem = 'dates')
       AND (entry_id IS NOT NULL) = (problem IN ('covers', 'twice', 'unmarked', 'unlogged'))
       AND (other_entry_id IS NOT NULL) = (problem = 'twice')
       AND (person_id IS NOT NULL) = (problem = 'people')
       AND (other_person_id IS NOT NULL) = (problem = 'people'))
) STRICT;
INSERT INTO health_dismissals SELECT * FROM health_dismissals_old;
DROP TABLE health_dismissals_old;
CREATE INDEX health_dismissals_live ON health_dismissals(user_id, problem, pass_id, entry_id) WHERE deleted_at IS NULL;
PRAGMA legacy_alter_table = OFF;
