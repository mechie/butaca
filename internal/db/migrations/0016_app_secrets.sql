-- Keys the app makes for itself and keeps with the data, so a snapshot
-- restored elsewhere works the same. 'pid': the key of the opaque IDs in
-- URLs and remote MCP (internal/pid); losing it only changes those URLs.
-- Not audited, not exported.
CREATE TABLE app_secrets (
    name  TEXT PRIMARY KEY,
    value BLOB NOT NULL CHECK (length(value) >= 32)
) STRICT;

INSERT INTO app_secrets (name, value) VALUES ('pid', randomblob(32));
