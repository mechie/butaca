-- Without a score, a pass (or a board game, scored on its entry) is still
-- to be rated, or the user chose to give it none: score_declined = 1.
ALTER TABLE passes ADD COLUMN score_declined INTEGER NOT NULL DEFAULT 0
    CHECK (score_declined IN (0, 1) AND (score_declined = 0 OR score IS NULL));
ALTER TABLE library_entries ADD COLUMN score_declined INTEGER NOT NULL DEFAULT 0
    CHECK (score_declined IN (0, 1) AND (score_declined = 0 OR score IS NULL));
