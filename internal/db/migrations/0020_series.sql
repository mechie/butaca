-- Shared collections filled from a provider's series (a Hardcover series,
-- a TMDB collection). synced_at: when the series was last read from the
-- provider. number: the provider's own number for an entry ("2", "2.5"),
-- NULL in the user's own collections.
ALTER TABLE collections ADD COLUMN synced_at TEXT;
ALTER TABLE collection_works ADD COLUMN number TEXT;
