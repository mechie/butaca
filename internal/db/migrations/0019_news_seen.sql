-- When the user last skipped an entry's news in the inbox (a show's new
-- seasons): seasons out before then, and announced ones known by then,
-- aren't news any more. NULL: never skipped.
ALTER TABLE library_entries ADD COLUMN news_seen_at TEXT;
