-- Which playthrough each stretch of Steam play belongs to. What was recorded
-- before is included: each sync copied Steam's whole total until now.
ALTER TABLE steam_playtime ADD COLUMN state TEXT NOT NULL DEFAULT 'included'
    CHECK (state IN ('waiting', 'later', 'added', 'included', 'skipped'));
ALTER TABLE steam_playtime ADD COLUMN entry_id INTEGER REFERENCES library_entries(id); -- the one it was last answered on
ALTER TABLE steam_playtime ADD COLUMN pass_id INTEGER REFERENCES passes(id);
ALTER TABLE steam_playtime ADD COLUMN added INTEGER NOT NULL DEFAULT 0; -- minutes of it counted into pass_id's hours
ALTER TABLE steam_playtime ADD COLUMN updated_at TEXT;
CREATE INDEX steam_playtime_open ON steam_playtime(user_id, app_id) WHERE state IN ('waiting', 'later');
CREATE INDEX steam_playtime_pass ON steam_playtime(pass_id) WHERE pass_id IS NOT NULL;

ALTER TABLE passes ADD COLUMN stopped_at TEXT;     -- UTC; when it was paused, finished or given up here; NULL: in progress, or from before this was kept
ALTER TABLE passes ADD COLUMN hours_typed_at TEXT; -- UTC; when its hours were last typed: they include the play up to then
