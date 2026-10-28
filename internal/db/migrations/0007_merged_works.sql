-- Catalog works can be merged: an anime show added from a later season
-- turns out to be a show that already exists (internal/store/anime.go).
-- The merged work is soft-deleted and points at the one it went into, and
-- so does an entry whose passes moved into the user's entry for that one
-- (it stays out of the Trash: there's nothing left to restore).
ALTER TABLE works ADD COLUMN merged_into INTEGER REFERENCES works(id);
ALTER TABLE library_entries ADD COLUMN merged_into INTEGER REFERENCES library_entries(id);
