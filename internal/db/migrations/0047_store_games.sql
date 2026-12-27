-- What a user owns on stores other than Steam, which keeps its own tables:
-- read again by a sync, or brought by the user in a file. No list of
-- services here, so another store needs no migration.

-- Each user's account at a store, or that they brought its games; none
-- once disconnected. The
-- secret is what the store's connector signs in with (a key or a refresh
-- token): never logged, exported or shown.
CREATE TABLE store_accounts (
    user_id       INTEGER NOT NULL REFERENCES users(id),
    service       TEXT NOT NULL CHECK (service <> ''), -- a key of store.Services
    name          TEXT NOT NULL DEFAULT '', -- the account's, for Settings
    secret        TEXT CHECK (secret <> ''), -- NULL: its games were brought in a file
    -- What read-only connections see of the secret, which they can't read.
    connected     INTEGER NOT NULL GENERATED ALWAYS AS (secret IS NOT NULL) STORED,
    signed_out_at TEXT, -- when the store stopped taking the secret; NULL: it does
    synced_at     TEXT, -- when its list was last read whole, or a file brought; NULL: never
    PRIMARY KEY (user_id, service)
) STRICT;

-- A mirror of each store's list. Not audited: the one choice it holds
-- (ignore) is undone where it's made. Rows are never deleted.
CREATE TABLE store_games (
    id          INTEGER PRIMARY KEY,
    user_id     INTEGER NOT NULL REFERENCES users(id),
    service     TEXT NOT NULL CHECK (service <> ''),
    game_id     TEXT NOT NULL CHECK (game_id <> ''), -- the store's own
    name        TEXT NOT NULL,
    minutes     INTEGER NOT NULL DEFAULT 0 CHECK (minutes >= 0), -- lifetime playtime; 0: none, or the store doesn't say
    last_played TEXT,    -- UTC; NULL: never, or the store doesn't say
    igdb_uids   TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(igdb_uids)), -- what IGDB may know it by at the store, best first
    igdb_id     INTEGER, -- its IGDB game; NULL: none found (or not asked yet)
    igdb_picked INTEGER NOT NULL DEFAULT 0 CHECK (igdb_picked IN (0, 1)), -- 1: igdb_id is the game the user moved its entry to, which no sync replaces
    matched_at  TEXT,    -- when IGDB was asked; NULL: not yet
    igdb_cover  TEXT,    -- its cover's URL there; NULL: none known
    store_cover TEXT,    -- the store's own cover's URL, for when IGDB has none; NULL: none
    cover_path  TEXT,    -- the downloaded file; NULL: none (yet)
    cover_from  TEXT,    -- the URL cover_path is from or, without one, that it couldn't be had from
    bundled     INTEGER NOT NULL DEFAULT 0 CHECK (bundled IN (0, 1)), -- owned only as part of a bundle: owned, but not offered to add
    ignored_at  TEXT,    -- hidden by the user
    created_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    gone_at     TEXT,    -- when a sync no longer listed it; NULL: it's there
    UNIQUE (user_id, service, game_id)
) STRICT;
CREATE INDEX store_games_igdb ON store_games(user_id, igdb_id) WHERE igdb_id IS NOT NULL;

-- The games that followed an entry to another work, for undoing that.
CREATE TABLE store_game_moves (
    change_id     INTEGER NOT NULL REFERENCES change_log(id) ON DELETE CASCADE, -- the entry's change of work
    store_game_id INTEGER NOT NULL REFERENCES store_games(id) ON DELETE CASCADE,
    was_igdb_id   INTEGER, -- store_games' igdb_id and igdb_picked before
    was_picked    INTEGER NOT NULL CHECK (was_picked IN (0, 1)),
    igdb_id       INTEGER, -- and its igdb_id after
    PRIMARY KEY (change_id, store_game_id)
) STRICT;
CREATE INDEX store_game_moves_game ON store_game_moves(store_game_id);

-- The store IDs in game works' external_ids, one row each, which triggers
-- keep: an index on external_ids would need one per store. Steam's has
-- its own (works_steam).
CREATE TABLE work_store_ids (
    work_id INTEGER NOT NULL REFERENCES works(id) ON DELETE CASCADE,
    service TEXT NOT NULL,
    game_id TEXT NOT NULL,
    PRIMARY KEY (work_id, service)
) STRICT;
CREATE INDEX work_store_ids_game ON work_store_ids(service, game_id, work_id);

CREATE TRIGGER work_store_ids_insert AFTER INSERT ON works WHEN NEW.type = 'game' BEGIN
    INSERT INTO work_store_ids (work_id, service, game_id)
    SELECT NEW.id, x.key, CAST(x.value AS TEXT) FROM json_each(NEW.external_ids) x
    WHERE x.type IN ('text', 'integer') AND x.key NOT IN ('steam', 'igdb', 'igdb_url', 'igdb_collection');
END;
CREATE TRIGGER work_store_ids_update AFTER UPDATE OF external_ids, type ON works
WHEN OLD.external_ids IS NOT NEW.external_ids OR OLD.type IS NOT NEW.type BEGIN
    DELETE FROM work_store_ids WHERE work_id = NEW.id;
    INSERT INTO work_store_ids (work_id, service, game_id)
    SELECT NEW.id, x.key, CAST(x.value AS TEXT) FROM json_each(NEW.external_ids) x
    WHERE NEW.type = 'game' AND x.type IN ('text', 'integer') AND x.key NOT IN ('steam', 'igdb', 'igdb_url', 'igdb_collection');
END;
INSERT INTO work_store_ids (work_id, service, game_id)
SELECT w.id, x.key, CAST(x.value AS TEXT) FROM works w, json_each(w.external_ids) x
WHERE w.type = 'game' AND x.type IN ('text', 'integer') AND x.key NOT IN ('steam', 'igdb', 'igdb_url', 'igdb_collection');

-- A live game entry's games on those stores, as v_steam_games has Steam's
-- apps: the ones its work names, and those of its IGDB game that no other
-- entry names; the first entry's, if several could have one. One whose
-- game the user picked goes by that alone. Those that left the account
-- (gone_at) are here for a rematch, which they follow. CROSS JOIN
-- keeps SQLite from reading every game for each entry, as it would
-- without statistics (on a new server).
CREATE VIEW v_store_copies AS
SELECT e.user_id, e.id AS entry_id, g.service, g.game_id, g.minutes, g.last_played, g.gone_at
FROM library_entries e
JOIN works w ON w.id = e.work_id AND w.type = 'game' AND w.deleted_at IS NULL
JOIN work_store_ids i ON i.work_id = w.id
CROSS JOIN store_games g ON g.user_id = e.user_id AND g.service = i.service AND g.game_id = i.game_id
WHERE e.deleted_at IS NULL AND NOT g.igdb_picked AND NOT EXISTS (
    SELECT 1 FROM work_store_ids si JOIN works sw ON sw.id = si.work_id AND sw.deleted_at IS NULL
    JOIN library_entries se ON se.work_id = sw.id AND se.user_id = e.user_id AND se.deleted_at IS NULL
    WHERE se.id < e.id AND si.service = g.service AND si.game_id = g.game_id)
UNION ALL
SELECT e.user_id, e.id, g.service, g.game_id, g.minutes, g.last_played, g.gone_at
FROM library_entries e
JOIN works w ON w.id = e.work_id AND w.type = 'game' AND w.deleted_at IS NULL
JOIN store_games g ON g.user_id = e.user_id AND g.igdb_id = CAST(w.external_ids ->> '$.igdb' AS INTEGER)
WHERE e.deleted_at IS NULL AND (g.igdb_picked OR NOT EXISTS (
    SELECT 1 FROM work_store_ids si JOIN works sw ON sw.id = si.work_id AND sw.deleted_at IS NULL
    JOIN library_entries se ON se.work_id = sw.id AND se.user_id = e.user_id AND se.deleted_at IS NULL
    WHERE si.service = g.service AND si.game_id = g.game_id))
  AND NOT EXISTS (
    SELECT 1 FROM works sw JOIN library_entries se ON se.work_id = sw.id AND se.user_id = e.user_id AND se.deleted_at IS NULL
    WHERE se.id < e.id AND sw.type = 'game' AND sw.deleted_at IS NULL AND sw.external_ids ->> '$.igdb' IS NOT NULL
      AND CAST(sw.external_ids ->> '$.igdb' AS INTEGER) = g.igdb_id);

CREATE VIEW v_store_games AS
SELECT user_id, entry_id, service, game_id, minutes, last_played FROM v_store_copies WHERE gone_at IS NULL;

-- v_owned as 0046 has it, with those stores as a second sync branch. A
-- list no connected account reads again (a file's) has only the user to
-- correct it, so not_owned counts there.
DROP VIEW v_owned;
CREATE VIEW v_owned AS
SELECT g.user_id, g.entry_id, 'steam' AS service, 'sync' AS via, NULL AS platform
FROM v_steam_games g
WHERE (SELECT s.synced_at FROM steam_games s WHERE s.user_id = g.user_id AND s.app_id = g.app_id)
    = (SELECT max(m.synced_at) FROM steam_games m WHERE m.user_id = g.user_id)
UNION ALL
SELECT g.user_id, g.entry_id, g.service, 'sync', NULL
FROM v_store_games g
WHERE NOT EXISTS (SELECT 1 FROM entry_owned o WHERE o.entry_id = g.entry_id AND o.service = g.service AND o.state = 'not_owned')
   OR EXISTS (SELECT 1 FROM store_accounts a WHERE a.user_id = g.user_id AND a.service = g.service AND a.connected)
UNION ALL
SELECT p.user_id, p.entry_id, p.service, 'pass', CASE WHEN p.service = 'physical' THEN p.platform END
FROM v_passes p
WHERE p.service IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM entry_owned o WHERE o.entry_id = p.entry_id AND o.service = p.service AND o.state = 'not_owned')
UNION ALL
SELECT e.user_id, e.id, o.service, 'hand', o.platform
FROM library_entries e JOIN entry_owned o ON o.entry_id = e.id
WHERE e.deleted_at IS NULL AND o.state = 'owned';
