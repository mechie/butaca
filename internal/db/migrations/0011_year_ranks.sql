-- Year rankings ("my #1 book of 2024"): per user, year and work type, an
-- ordered list of entries consumed that year (v_entry_years). The type is
-- the entry's work's. rank is a fractional key like backlog_rank (compare
-- as text, ascending = #1), so a move rewrites one row. A link table:
-- removing an entry from a ranking deletes the row, and the change log
-- keeps it. A row whose entry is trashed or no longer in the year stays,
-- hidden, and shows again when that's undone.
CREATE TABLE year_ranks (
    user_id    INTEGER NOT NULL REFERENCES users(id),
    year       INTEGER NOT NULL CHECK (year BETWEEN 1000 AND 2999),
    entry_id   INTEGER NOT NULL REFERENCES library_entries(id),
    rank       TEXT NOT NULL CHECK (rank <> ''),
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    PRIMARY KEY (user_id, year, entry_id)
) STRICT;
CREATE INDEX year_ranks_entry ON year_ranks(entry_id);
