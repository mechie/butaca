-- v_owned as 0047 has it, but for Steam's games: they count only while an
-- account is connected, as other stores' do, and once it's been read: when
-- another is connected, the app clears counted and last_played of the games
-- of the one before, which a sync sets again.
DROP VIEW v_owned;
CREATE VIEW v_owned AS
SELECT g.user_id, g.entry_id, 'steam' AS service, 'sync' AS via, NULL AS platform
FROM v_steam_games g
WHERE (SELECT u.steam_id FROM users u WHERE u.id = g.user_id) IS NOT NULL
  AND (SELECT s.synced_at FROM steam_games s WHERE s.user_id = g.user_id AND s.app_id = g.app_id
        AND (s.counted IS NOT NULL OR s.last_played IS NOT NULL))
    = (SELECT max(m.synced_at) FROM steam_games m WHERE m.user_id = g.user_id)
UNION ALL
SELECT g.user_id, g.entry_id, g.service, 'sync', NULL
FROM v_store_games g
WHERE NOT EXISTS (SELECT 1 FROM entry_owned o WHERE o.entry_id = g.entry_id AND o.service = g.service AND o.state = 'not_owned')
   OR EXISTS (SELECT 1 FROM store_accounts a WHERE a.user_id = g.user_id AND a.service = g.service AND a.connected)
UNION ALL
SELECT p.user_id, p.entry_id, p.service, 'pass', CASE WHEN p.service = 'physical' THEN p.platform END
FROM v_passes p
WHERE p.service IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM entry_owned o WHERE o.entry_id = p.entry_id AND o.service = p.service AND o.state = 'not_owned')
UNION ALL
SELECT e.user_id, e.id, o.service, 'hand', o.platform
FROM library_entries e JOIN entry_owned o ON o.entry_id = e.id
WHERE e.deleted_at IS NULL AND o.state = 'owned';
