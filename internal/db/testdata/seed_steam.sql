-- Steam sample data, on top of seed.sql (which some tests load into
-- schemas older than migration 0008). Hollow Lanterns is tracked by
-- its app, Tidebreaker by its IGDB game; the rest are in the inbox
-- (Paper Harbor ignored).
UPDATE works SET external_ids = '{"steam": "999004"}' WHERE id = 4;
UPDATE works SET external_ids = '{"igdb": 7005}' WHERE id = 5;
UPDATE users SET steam_id = '76561190000000001' WHERE id = 1;
INSERT INTO steam_games (user_id, app_id, name, minutes, last_played, igdb_id, matched_at, ignored_at, synced_at) VALUES
  (1, 999004, 'Hollow Lanterns', 3600, '2025-11-02T20:00:00Z', NULL, '2026-10-01T03:30:00Z', NULL, '2026-10-01T03:30:00Z'),
  (1, 999005, 'Tidebreaker',     900,  '2026-09-12T19:00:00Z', 7005, '2026-10-01T03:30:00Z', NULL, '2026-10-01T03:30:00Z'),
  (1, 999006, 'Lantern Drift',   600,  '2026-09-28T21:00:00Z', 7006, '2026-10-01T03:30:00Z', NULL, '2026-10-01T03:30:00Z'),
  (1, 999007, 'Moss Circuit',    0,    NULL,                   7007, '2026-10-01T03:30:00Z', NULL, '2026-10-01T03:30:00Z'),
  (1, 999008, 'Paper Harbor',    120,  '2024-01-05T18:00:00Z', NULL, '2026-10-01T03:30:00Z', '2026-10-02T09:00:00Z', '2026-10-01T03:30:00Z'),
  (2, 999006, 'Lantern Drift',   30,   '2026-08-01T10:00:00Z', 7006, '2026-10-01T03:30:00Z', NULL, '2026-10-01T03:30:00Z');
