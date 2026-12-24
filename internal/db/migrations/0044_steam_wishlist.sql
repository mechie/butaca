-- Games on users' Steam wishlists, offered in the inbox.
ALTER TABLE users ADD COLUMN steam_wishlist INTEGER CHECK (steam_wishlist = 1); -- 1: read the Steam wishlist too; NULL: don't

CREATE TABLE steam_wishlist (
    id         INTEGER PRIMARY KEY,
    user_id    INTEGER NOT NULL REFERENCES users(id),
    steam_id   TEXT NOT NULL,                      -- the account whose wishlist it is
    app_id     INTEGER NOT NULL CHECK (app_id > 0),
    name       TEXT NOT NULL DEFAULT '',           -- '': not known yet, and not shown
    wished_at  TEXT,                               -- UTC; when it was put there; NULL: Steam didn't say
    seen_at    TEXT NOT NULL,                      -- UTC; the first sync that listed it
    synced_at  TEXT NOT NULL,                      -- UTC; the last one
    igdb_id    INTEGER,                            -- NULL: IGDB has none, or wasn't asked
    release    TEXT CHECK (release GLOB '[12][0-9][0-9][0-9]' OR release GLOB '[12][0-9][0-9][0-9]-[01][0-9]'
                        OR release GLOB '[12][0-9][0-9][0-9]-[01][0-9]-[0-3][0-9]'), -- as precise as it's known
    quarter    INTEGER CHECK (quarter IS NULL OR quarter BETWEEN 1 AND 4 AND release IS NOT NULL AND length(release) = 4), -- of that year; NULL: not known
    unreleased INTEGER NOT NULL DEFAULT 0 CHECK (unreleased IN (0, 1)),              -- 1: Steam says it isn't out, with no date
    cover_url  TEXT NOT NULL DEFAULT '',
    cover_path TEXT,
    asked_at   TEXT,                               -- UTC; when its details were last asked for
    skipped_at TEXT,                               -- UTC; hidden from the inbox
    UNIQUE (user_id, steam_id, app_id)
) STRICT;
