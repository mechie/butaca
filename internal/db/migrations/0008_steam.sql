-- Steam (M4). Each user may set their own SteamID64 in Settings; the
-- daily sync then mirrors the games that account owns into steam_games,
-- which feeds the Steam inbox and the hours on tracked games' passes.
ALTER TABLE users ADD COLUMN steam_id TEXT
    CHECK (steam_id IS NULL OR (length(steam_id) = 17 AND steam_id NOT GLOB '*[^0-9]*'));

-- One row per user and owned Steam app, rewritten by every sync. A game
-- is tracked when the user has a live game entry whose work's
-- external_ids name this app (steam) or its IGDB game (igdb): that's
-- derived, not stored, so a game added from the add page counts too. Not
-- audited: a mirror of Steam's data; the one choice it holds (ignore) is
-- undone from the inbox. Rows are never deleted; a game missing from the
-- latest sync (refunded, removed) keeps its old synced_at.
CREATE TABLE steam_games (
    id          INTEGER PRIMARY KEY,
    user_id     INTEGER NOT NULL REFERENCES users(id),
    app_id      INTEGER NOT NULL CHECK (app_id > 0),
    name        TEXT NOT NULL,
    minutes     INTEGER NOT NULL DEFAULT 0 CHECK (minutes >= 0), -- lifetime playtime
    last_played TEXT,     -- UTC; NULL: never played
    igdb_id     INTEGER,  -- the app's IGDB game; NULL: none found (or not asked yet)
    matched_at  TEXT,     -- when IGDB was asked; NULL: not yet
    ignored_at  TEXT,     -- hidden from the inbox by the user
    created_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    synced_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')), -- last seen in a sync
    UNIQUE (user_id, app_id)
) STRICT;
