-- Which stores a user has a game on. Most of it is derived (v_owned): the
-- Steam library as last synced, and the stores of its playthroughs. This
-- table is what the user says besides: one they own it on, or one they
-- don't though a playthrough is on it (sold, borrowed).
CREATE TABLE entry_owned (
    entry_id INTEGER NOT NULL REFERENCES library_entries(id),
    service  TEXT NOT NULL CHECK (service <> ''),  -- a key of store.Services
    state    TEXT NOT NULL CHECK (state <> ''),    -- owned or not_owned; no list here, so another state needs no rebuild
    platform TEXT CHECK (platform <> ''),          -- a physical copy's console; NULL: not said
    PRIMARY KEY (entry_id, service)
) STRICT;

-- v_owned asks for each user's last sync.
CREATE INDEX steam_games_synced ON steam_games(user_id, synced_at);

-- Every reason to say an entry is owned on a service, one row each (via):
-- sync (the store's own list), pass (a playthrough on it) or hand (the
-- user said so). Use DISTINCT entry_id, service. A store that can be asked
-- what a user owns is one more branch like the first (which has no join:
-- without statistics, as on a new server, SQLite would start from it).
CREATE VIEW v_owned AS
SELECT g.user_id, g.entry_id, 'steam' AS service, 'sync' AS via, NULL AS platform
FROM v_steam_games g
WHERE (SELECT s.synced_at FROM steam_games s WHERE s.user_id = g.user_id AND s.app_id = g.app_id)
    = (SELECT max(m.synced_at) FROM steam_games m WHERE m.user_id = g.user_id)
UNION ALL
SELECT p.user_id, p.entry_id, p.service, 'pass', CASE WHEN p.service = 'physical' THEN p.platform END
FROM v_passes p
WHERE p.service IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM entry_owned o WHERE o.entry_id = p.entry_id AND o.service = p.service AND o.state = 'not_owned')
UNION ALL
SELECT e.user_id, e.id, o.service, 'hand', o.platform
FROM library_entries e JOIN entry_owned o ON o.entry_id = e.id
WHERE e.deleted_at IS NULL AND o.state = 'owned';

-- A new problem: a playthrough that doesn't say its store, of a game the
-- user owns on one. SQLite can't change a CHECK in place, so the table is
-- rebuilt.
PRAGMA legacy_alter_table = ON;
ALTER TABLE health_dismissals RENAME TO health_dismissals_old;
CREATE TABLE health_dismissals (
    id              INTEGER PRIMARY KEY,
    user_id         INTEGER NOT NULL REFERENCES users(id),
    problem         TEXT NOT NULL CHECK (problem IN ('dates', 'people', 'twice', 'covers', 'unmarked', 'unlogged', 'playtime', 'steam_dates', 'split', 'no_store')),
    pass_id         INTEGER REFERENCES passes(id),
    entry_id        INTEGER REFERENCES library_entries(id),
    other_entry_id  INTEGER REFERENCES library_entries(id),
    person_id       INTEGER REFERENCES people(id),
    other_person_id INTEGER REFERENCES people(id),
    fingerprint     TEXT NOT NULL,
    created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    deleted_at      TEXT,
    CHECK ((pass_id IS NOT NULL) = (problem IN ('dates', 'no_store'))
       AND (entry_id IS NOT NULL) = (problem IN ('covers', 'twice', 'unmarked', 'unlogged', 'playtime', 'steam_dates', 'split'))
       AND (other_entry_id IS NOT NULL) = (problem = 'twice')
       AND (person_id IS NOT NULL) = (problem = 'people')
       AND (other_person_id IS NOT NULL) = (problem = 'people'))
) STRICT;
INSERT INTO health_dismissals SELECT * FROM health_dismissals_old;
DROP TABLE health_dismissals_old;
CREATE INDEX health_dismissals_live ON health_dismissals(user_id, problem, pass_id, entry_id) WHERE deleted_at IS NULL;
PRAGMA legacy_alter_table = OFF;
