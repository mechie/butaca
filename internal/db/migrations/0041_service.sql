-- The store or launcher a game was played on; platform is the device.
ALTER TABLE passes ADD COLUMN service TEXT CHECK (service <> ''); -- a key of store.Services

-- Playthroughs whose hours came from Steam are Steam's: an entry's, when
-- they add up to Steam's total to within an hour, and the one each sync
-- copies the total to. Not those on a platform Steam isn't on.
WITH games AS (
    SELECT e.id AS entry_id, e.user_id,
        CAST(w.external_ids ->> '$.steam' AS INTEGER) AS steam, CAST(w.external_ids ->> '$.igdb' AS INTEGER) AS igdb
    FROM library_entries e JOIN works w ON w.id = e.work_id
    WHERE e.deleted_at IS NULL AND w.deleted_at IS NULL AND w.type = 'game' AND w.parent_id IS NULL
), totals AS (
    SELECT coalesce((SELECT min(g.entry_id) FROM games g WHERE g.user_id = s.user_id AND g.steam = s.app_id),
        (SELECT min(g.entry_id) FROM games g WHERE g.user_id = s.user_id AND g.igdb = s.igdb_id)) AS entry_id,
        sum(s.minutes) / 60.0 AS hours
    FROM steam_games s WHERE s.minutes > 0 GROUP BY 1
), logged AS (
    SELECT p.entry_id, t.hours, sum(p.hours) AS sum, count(*) = 1 AS only,
        max(lower(coalesce(p.platform, 'pc')) NOT IN ('pc', 'pc (microsoft windows)', 'windows', 'mac', 'macos', 'linux',
            'steamos', 'steam deck', 'steam')) AS elsewhere
    FROM passes p JOIN totals t ON t.entry_id = p.entry_id
    WHERE p.deleted_at IS NULL GROUP BY p.entry_id
)
UPDATE passes SET service = 'steam' FROM logged l
WHERE l.entry_id = passes.entry_id AND passes.deleted_at IS NULL AND NOT l.elsewhere
    AND (abs(l.sum - l.hours) < 1 AND passes.hours IS NOT NULL
        OR l.only AND passes.status = 'in_progress' AND passes.is_repeat = 0 AND coalesce(passes.hours, 0) < l.hours + 1);
