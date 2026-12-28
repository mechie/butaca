-- Wishlists at stores other than Steam, which keeps its own
-- (steam_wishlist), offered in the inbox with it.
ALTER TABLE store_accounts ADD COLUMN wishlist INTEGER CHECK (wishlist = 1); -- 1: read its wishlist too; NULL: don't
ALTER TABLE store_accounts ADD COLUMN wishlist_at TEXT;                      -- UTC; when that was last read whole; NULL: never

-- A mirror of each store's list. Rows are never deleted: which were
-- skipped is the user's call.
CREATE TABLE store_wishes (
    id           INTEGER PRIMARY KEY,
    user_id      INTEGER NOT NULL REFERENCES users(id),
    service      TEXT NOT NULL CHECK (service <> ''), -- a key of store.Services
    game_id      TEXT NOT NULL CHECK (game_id <> ''), -- the store's own for what it sells, which may not be store_games'
    name         TEXT NOT NULL,
    wished_at    TEXT,          -- UTC; when it was put there; NULL: the store doesn't say
    seen_at      TEXT NOT NULL, -- UTC; the first sync that listed it
    synced_at    TEXT NOT NULL, -- UTC; the last one: before the account's wishlist_at, it's off the wishlist
    coming       INTEGER NOT NULL DEFAULT 0 CHECK (coming IN (0, 1)), -- 1: not out there yet
    release      TEXT CHECK (release GLOB '[12][0-9][0-9][0-9]-[01][0-9]-[0-3][0-9]'), -- the store's day for it; NULL: it gives none
    out_at       TEXT CHECK (out_at GLOB '[12][0-9][0-9][0-9]-[01][0-9]-[0-3][0-9]'),  -- the day a sync saw it had come out; NULL: it was out when first listed, or isn't
    igdb_uids    TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(igdb_uids)), -- what IGDB may know it by at the store, best first
    igdb_id      INTEGER,       -- its IGDB game; NULL: none found (or not asked yet)
    igdb_release TEXT CHECK (igdb_release GLOB '[12][0-9][0-9][0-9]' OR igdb_release GLOB '[12][0-9][0-9][0-9]-[01][0-9]'
                          OR igdb_release GLOB '[12][0-9][0-9][0-9]-[01][0-9]-[0-3][0-9]'), -- as precise as IGDB knows it
    igdb_quarter INTEGER CHECK (igdb_quarter IS NULL OR igdb_quarter BETWEEN 1 AND 4 AND igdb_release IS NOT NULL AND length(igdb_release) = 4), -- of that year; NULL: not known
    asked_at     TEXT,          -- UTC; when IGDB was last asked; NULL: not yet
    igdb_cover   TEXT,          -- its cover's URL there; NULL: none known
    store_cover  TEXT,          -- the store's own cover's URL, for when IGDB has none; NULL: none
    cover_path   TEXT,          -- the downloaded file; NULL: none (yet)
    cover_from   TEXT,          -- the URL cover_path is from or, without one, that it couldn't be had from
    skipped_at   TEXT,          -- UTC; hidden from the inbox
    UNIQUE (user_id, service, game_id)
) STRICT;
