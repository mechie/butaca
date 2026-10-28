-- Matching imported works to providers (M3). The Keep import writes every
-- work as a custom work; a match row per work tracks finding its provider
-- work: queued, waiting for the user (the review queue), accepted (the
-- custom work became, or merged into, a provider work) or kept custom.
-- internal/match does the matching; internal/store/matches.go the rest.
--
-- Not audited: the candidates are provider search results, and what an
-- accepted match does to works and entries is logged on those tables.
-- Rows are never deleted.
CREATE TABLE matches (
    id           INTEGER PRIMARY KEY,
    user_id      INTEGER NOT NULL REFERENCES users(id),
    work_id      INTEGER NOT NULL REFERENCES works(id), -- the imported custom work
    status       TEXT NOT NULL DEFAULT 'pending'
                 CHECK (status IN ('pending', 'review', 'accepted', 'kept_custom', 'failed')),
    -- What the import knew (works.metadata.keep at queueing time: other
    -- titles, year, creator, series, links, doubts), kept here because an
    -- accepted match replaces the work's metadata with the provider's.
    hints        TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(hints)),
    candidates   TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(candidates) AND json_type(candidates) = 'array'),
    score        REAL,     -- the best candidate's score, or the accepted one's
    source       TEXT,     -- accepted: the provider ...
    source_id    TEXT,     -- ... and its ID for the work
    decided_by   TEXT CHECK (decided_by IN ('auto', 'user')),
    into_work_id INTEGER REFERENCES works(id), -- accepted: the work it is now (itself, or the one it merged into)
    error        TEXT,     -- why it failed, or a note (no provider configured)
    created_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    UNIQUE (user_id, work_id)
) STRICT;
CREATE INDEX matches_status ON matches(user_id, status);
