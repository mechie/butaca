-- Three new problems, each about a game: hours that differ from Steam's,
-- dates Steam knows, and a break that may be between two playthroughs.
-- SQLite can't change a CHECK in place, so the table is rebuilt.
PRAGMA legacy_alter_table = ON;
ALTER TABLE health_dismissals RENAME TO health_dismissals_old;
CREATE TABLE health_dismissals (
    id              INTEGER PRIMARY KEY,
    user_id         INTEGER NOT NULL REFERENCES users(id),
    problem         TEXT NOT NULL CHECK (problem IN ('dates', 'people', 'twice', 'covers', 'unmarked', 'unlogged', 'playtime', 'steam_dates', 'split')),
    pass_id         INTEGER REFERENCES passes(id),
    entry_id        INTEGER REFERENCES library_entries(id),
    other_entry_id  INTEGER REFERENCES library_entries(id),
    person_id       INTEGER REFERENCES people(id),
    other_person_id INTEGER REFERENCES people(id),
    fingerprint     TEXT NOT NULL,
    created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    deleted_at      TEXT,
    CHECK ((pass_id IS NOT NULL) = (problem = 'dates')
       AND (entry_id IS NOT NULL) = (problem IN ('covers', 'twice', 'unmarked', 'unlogged', 'playtime', 'steam_dates', 'split'))
       AND (other_entry_id IS NOT NULL) = (problem = 'twice')
       AND (person_id IS NOT NULL) = (problem = 'people')
       AND (other_person_id IS NOT NULL) = (problem = 'people'))
) STRICT;
INSERT INTO health_dismissals SELECT * FROM health_dismissals_old;
DROP TABLE health_dismissals_old;
CREATE INDEX health_dismissals_live ON health_dismissals(user_id, problem, pass_id, entry_id) WHERE deleted_at IS NULL;
PRAGMA legacy_alter_table = OFF;
