-- When Steam games were played. Steam only gives totals, so each sync
-- records how much a game's grew; Steam's yearly Replay gives past months.
ALTER TABLE steam_games ADD COLUMN counted INTEGER CHECK (counted >= 0); -- the total up to which play is recorded or was before recording began; NULL: the next sync's is where it begins
ALTER TABLE steam_games ADD COLUMN counted_at TEXT; -- UTC; the last sync that saw that much, so what's new was played since
-- 0 minutes of a game with a last-played date was a bad answer once saved.
UPDATE steam_games SET counted = minutes, counted_at = synced_at WHERE minutes > 0 OR last_played IS NULL;

CREATE TABLE steam_playtime (
    id        INTEGER PRIMARY KEY,
    user_id   INTEGER NOT NULL REFERENCES users(id),
    steam_id  TEXT NOT NULL,                       -- the account that played
    app_id    INTEGER NOT NULL CHECK (app_id > 0),
    minutes   INTEGER NOT NULL CHECK (minutes > 0), -- how much the total grew
    since     TEXT NOT NULL,                       -- UTC; the last sync to see the total before
    seen_at   TEXT NOT NULL,                       -- UTC; the sync that saw it
    played_at TEXT,                                -- UTC; Steam's last-played time then; NULL: it didn't say
    UNIQUE (user_id, steam_id, app_id, seen_at)
) STRICT;

CREATE TABLE steam_months (
    id               INTEGER PRIMARY KEY,
    user_id          INTEGER NOT NULL REFERENCES users(id),
    steam_id         TEXT NOT NULL,
    app_id           INTEGER NOT NULL CHECK (app_id > 0),
    month            TEXT NOT NULL CHECK (month GLOB '[12][0-9][0-9][0-9]-[01][0-9]'),
    minutes          INTEGER NOT NULL CHECK (minutes >= 0),
    sessions         INTEGER NOT NULL DEFAULT 0 CHECK (sessions >= 0),
    windows_sessions INTEGER NOT NULL DEFAULT 0 CHECK (windows_sessions >= 0),
    macos_sessions   INTEGER NOT NULL DEFAULT 0 CHECK (macos_sessions >= 0),
    linux_sessions   INTEGER NOT NULL DEFAULT 0 CHECK (linux_sessions >= 0),
    deck_sessions    INTEGER NOT NULL DEFAULT 0 CHECK (deck_sessions >= 0),
    UNIQUE (user_id, steam_id, app_id, month)
) STRICT;

-- Which years' Replays were asked for.
CREATE TABLE steam_years (
    id       INTEGER PRIMARY KEY,
    user_id  INTEGER NOT NULL REFERENCES users(id),
    steam_id TEXT NOT NULL,
    year     INTEGER NOT NULL,
    asked_at TEXT NOT NULL,
    read_at  TEXT,          -- when steam_months was last filled from it; NULL: never
    UNIQUE (user_id, steam_id, year)
) STRICT;
