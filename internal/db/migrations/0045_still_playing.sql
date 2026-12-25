ALTER TABLE passes ADD COLUMN still_on TEXT CHECK (still_on GLOB '[12][0-9][0-9][0-9]-[01][0-9]-[0-3][0-9]'); -- the day the user said it's still in progress, though Steam hadn't seen it played for months
ALTER TABLE steam_games ADD COLUMN unrecorded_at TEXT; -- when a sync last found old play in it that no earlier one had seen; NULL: never
