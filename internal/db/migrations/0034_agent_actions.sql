-- What an assistant connected with write access did: one row per tool
-- call that changed something, naming the change_log rows its
-- transaction wrote (first_change to last_change; SQLite has one writer,
-- so they are contiguous). tool names the call and subject what it
-- acted on (a title), count how many entries it touched. An action is
-- undone as a whole, once; undone by the assistant, the rows that undo
-- wrote are undo_first to undo_last (entry history credits them to it).
-- A log, so not audited; not exported.
CREATE TABLE agent_actions (
    id           INTEGER PRIMARY KEY,
    user_id      INTEGER NOT NULL REFERENCES users(id),
    grant_id     INTEGER NOT NULL REFERENCES oauth_grants(id),
    tool         TEXT NOT NULL,
    subject      TEXT NOT NULL,
    count        INTEGER NOT NULL,
    first_change INTEGER NOT NULL,
    last_change  INTEGER NOT NULL,
    at           TEXT NOT NULL,
    undone_at    TEXT,
    undone_by    TEXT CHECK (undone_by IN ('user', 'assistant')),
    undo_first   INTEGER,
    undo_last    INTEGER,
    CHECK (first_change <= last_change),
    CHECK ((undo_first IS NULL) = (undo_last IS NULL) AND (undo_first IS NULL OR undone_by = 'assistant')),
    CHECK ((undone_at IS NULL) = (undone_by IS NULL))
) STRICT;
CREATE INDEX agent_actions_grant ON agent_actions(grant_id, id);
CREATE INDEX agent_actions_changes ON agent_actions(user_id, first_change);

-- A grant the user deleted from Settings once it ended: no longer listed.
-- Kept, as user rows are, for its actions and entry history.
ALTER TABLE oauth_grants ADD COLUMN deleted_at TEXT;
