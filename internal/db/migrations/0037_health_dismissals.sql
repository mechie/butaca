-- A problem the library health page found that the user said isn't one
-- (store.DismissHealth): problem is the page's check, and what it's about
-- is the pass (dates), the entry (covers), or the two entries (twice) or
-- people (people) of a pair, in either order. fingerprint holds what made
-- it a problem (a pass's years, the names that fold alike): once those
-- change, the dismissal no longer matches and the problem shows again.
-- Shown again by the user: deleted_at.
CREATE TABLE health_dismissals (
    id              INTEGER PRIMARY KEY,
    user_id         INTEGER NOT NULL REFERENCES users(id),
    problem         TEXT NOT NULL CHECK (problem IN ('dates', 'people', 'twice', 'covers')),
    pass_id         INTEGER REFERENCES passes(id),
    entry_id        INTEGER REFERENCES library_entries(id),
    other_entry_id  INTEGER REFERENCES library_entries(id),
    person_id       INTEGER REFERENCES people(id),
    other_person_id INTEGER REFERENCES people(id),
    fingerprint     TEXT NOT NULL,
    created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    deleted_at      TEXT,
    CHECK ((pass_id IS NOT NULL) = (problem = 'dates')
       AND (entry_id IS NOT NULL) = (problem IN ('covers', 'twice'))
       AND (other_entry_id IS NOT NULL) = (problem = 'twice')
       AND (person_id IS NOT NULL) = (problem = 'people')
       AND (other_person_id IS NOT NULL) = (problem = 'people'))
) STRICT;
CREATE INDEX health_dismissals_live ON health_dismissals(user_id, problem, pass_id, entry_id) WHERE deleted_at IS NULL;
