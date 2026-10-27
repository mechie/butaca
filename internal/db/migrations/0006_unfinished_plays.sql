-- A play can be unfinished: stopped before the end (out of time, a
-- campaign abandoned), neither won nor lost, so it stays out of win
-- rates. SQLite can't change a CHECK in place, so plays (and
-- play_players, which references it) are rebuilt. legacy_alter_table
-- keeps the renames from touching the views, which name plays and see the
-- new table once it exists.
PRAGMA legacy_alter_table = ON;
ALTER TABLE play_players RENAME TO play_players_old;
ALTER TABLE plays RENAME TO plays_old;

CREATE TABLE plays (
    id         INTEGER PRIMARY KEY,
    entry_id   INTEGER NOT NULL REFERENCES library_entries(id),
    date       TEXT CHECK (date IS NULL
                   OR date GLOB '[12][0-9][0-9][0-9]'
                   OR (date GLOB '[12][0-9][0-9][0-9]-[01][0-9]' AND substr(date,6,2) BETWEEN '01' AND '12')
                   OR (date GLOB '[12][0-9][0-9][0-9]-[01][0-9]-[0-3][0-9]' AND date(date) = date)),
    outcome    TEXT CHECK (outcome IN ('competitive','coop_win','coop_loss','unfinished')),
    notes      TEXT,
    source_ref TEXT,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    deleted_at TEXT,
    year       INTEGER GENERATED ALWAYS AS (CAST(substr(date, 1, 4) AS INTEGER)) VIRTUAL
) STRICT;
INSERT INTO plays (id, entry_id, date, outcome, notes, source_ref, created_at, updated_at, deleted_at)
    SELECT id, entry_id, date, outcome, notes, source_ref, created_at, updated_at, deleted_at FROM plays_old;

-- The user is a player row with is_self = 1 and no person.
CREATE TABLE play_players (
    play_id   INTEGER NOT NULL REFERENCES plays(id),
    person_id INTEGER REFERENCES people(id),
    is_self   INTEGER NOT NULL DEFAULT 0 CHECK (is_self IN (0,1)),
    is_winner INTEGER NOT NULL DEFAULT 0 CHECK (is_winner IN (0,1)),
    score     INTEGER,
    CHECK ((is_self = 1) = (person_id IS NULL))
) STRICT;
INSERT INTO play_players (rowid, play_id, person_id, is_self, is_winner, score)
    SELECT rowid, play_id, person_id, is_self, is_winner, score FROM play_players_old;

DROP TABLE play_players_old;
DROP TABLE plays_old;
CREATE INDEX plays_entry ON plays(entry_id);
CREATE UNIQUE INDEX play_players_person ON play_players(play_id, coalesce(person_id, 0));
PRAGMA legacy_alter_table = OFF;
