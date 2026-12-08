-- Steam games in the inbox show their IGDB game's cover. IGDB names it in
-- the same answer that maps the app to the game; the sync then downloads
-- it like any other cover.
ALTER TABLE steam_games ADD COLUMN cover_url TEXT;  -- the IGDB cover; '': none (no game, no cover, or it couldn't be had); NULL: not asked yet
ALTER TABLE steam_games ADD COLUMN cover_path TEXT; -- the downloaded file; NULL: none (yet)
