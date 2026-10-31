-- The user who entered a custom work (and its seasons). Kept once the work
-- is matched to a provider and joins the shared catalog, so its history,
-- which holds what that user typed, stays theirs: change_log rows on the
-- work are owned by created_by (internal/db/audit.go). NULL: a provider
-- work, whose history is provider data.
ALTER TABLE works ADD COLUMN created_by INTEGER REFERENCES users(id);

-- Works that started custom (their logged insert says so, or they still
-- are) belong to the first user with an entry on them or their show.
UPDATE works SET created_by = (
    SELECT e.user_id FROM library_entries e
    WHERE e.work_id = coalesce(works.parent_id, works.id)
    ORDER BY e.id LIMIT 1)
WHERE is_custom = 1 OR id IN (
    SELECT row_id FROM change_log
    WHERE table_name = 'works' AND op = 'insert' AND after ->> 'is_custom' = 1);

-- Their earlier history moves to that user.
UPDATE change_log SET user_id = (SELECT created_by FROM works WHERE id = change_log.row_id)
WHERE table_name = 'works' AND user_id IS NULL
    AND row_id IN (SELECT id FROM works WHERE created_by IS NOT NULL);
