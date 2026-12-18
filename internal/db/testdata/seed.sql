-- Invented sample data covering the acceptance questions in
-- docs/schema.md. User 2 exists to catch queries that leak across users.
INSERT INTO users (id, display_name, auth_subject) VALUES
  (1, 'Alex', 'alex@example.com'),
  (2, 'Robin', 'robin@example.com');

INSERT INTO people (id, user_id, name) VALUES
  (1, 1, 'Sam'), (2, 1, 'Jordan'), (3, 1, 'Riley'),
  (4, 2, 'Sam');
INSERT INTO person_aliases (user_id, alias, person_id) VALUES
  (1, 'S', 1), (1, 'crew', 2), (1, 'crew', 3);

INSERT INTO works (id, type, title, parent_id, sort_index, release_date, is_custom) VALUES
  (1,  'book',       'The Long Orbit',   NULL, NULL, '2019', 1),
  (2,  'book',       'Salt and Static',  NULL, NULL, '2021-05', 1),
  (3,  'book',       'A Quiet Engine',   NULL, NULL, NULL, 1),
  (4,  'game',       'Hollow Lanterns',  NULL, NULL, '2020', 1),
  (5,  'game',       'Tidebreaker',      NULL, NULL, NULL, 1),
  (6,  'show',       'Paper Moons',      NULL, NULL, '2022', 1),
  (7,  'show',       'Paper Moons S1',   6,    1,    '2022', 1),
  (8,  'show',       'Paper Moons S2',   6,    2,    '2024', 1),
  (9,  'movie',      'Northbound',       NULL, NULL, '2024-03-08', 1),
  (10, 'comic',      'Iron Garden',      NULL, NULL, NULL, 1),
  (11, 'board_game', 'Harbor Lights',    NULL, NULL, NULL, 1),
  (12, 'live_event', 'The Glass Opera',  NULL, NULL, NULL, 1),
  (13, 'podcast',    'Small Hours',      NULL, NULL, NULL, 1),
  (14, 'podcast',    'Deep Field',       NULL, NULL, NULL, 1),
  (15, 'game',       'Starfall Tactics', NULL, NULL, NULL, 1),
  (16, 'game',       'Quiet Valley',     NULL, NULL, NULL, 1),
  (17, 'live_event', 'Night Choir',      NULL, NULL, NULL, 1),
  (18, 'book',       'Lanterns at Sea',  NULL, NULL, NULL, 1);

-- Lengths come from provider data (works.minutes and friends follow by
-- trigger): a film's runtime, a season's episodes.
UPDATE works SET metadata = '{"runtime":132}' WHERE id = 9;
UPDATE works SET metadata = '{"episodes":[{"episode_number":1,"air_date":"2022-01-07","runtime":50},{"episode_number":2,"air_date":"2022-01-14","runtime":45}]}' WHERE id = 7;
UPDATE works SET metadata = '{"episodes":[{"episode_number":1,"air_date":"2024-02-02","runtime":40},{"episode_number":2,"air_date":"2024-02-09","runtime":40},{"episode_number":3,"air_date":"2099-01-01","runtime":null}]}' WHERE id = 8;

-- Genres: a custom work's are the ones picked on its edit form; a show's
-- seasons carry the show's (works.genres follows by trigger).
UPDATE works SET custom_genres = '["science_fiction"]' WHERE id IN (1, 2, 15);
UPDATE works SET custom_genres = '["drama","mystery"]' WHERE id IN (6, 9);
UPDATE works SET custom_genres = '["fantasy","indie"]' WHERE id = 4;

INSERT INTO library_entries (id, user_id, work_id, in_backlog, backlog_rank, score) VALUES
  (1, 1, 1, 0, NULL, NULL), (2, 1, 2, 0, NULL, NULL), (3, 1, 3, 0, NULL, NULL),
  (4, 1, 4, 0, NULL, NULL), (5, 1, 5, 0, NULL, NULL), (6, 1, 6, 0, NULL, NULL),
  (9, 1, 9, 0, NULL, NULL), (10, 1, 10, 0, NULL, NULL), (11, 1, 11, 0, NULL, 7),
  (12, 1, 12, 0, NULL, NULL), (13, 1, 13, 0, NULL, NULL), (14, 1, 14, 0, NULL, NULL),
  (15, 1, 15, 1, 'a1', NULL), (16, 1, 16, 1, 'a0', NULL), (17, 1, 17, 0, NULL, NULL),
  (18, 2, 9, 0, NULL, NULL), (19, 1, 18, 0, NULL, NULL);

INSERT INTO passes (id, entry_id, season_work_id, status, ongoing, started, finished, score, format, platform, completion, hours, details, is_repeat) VALUES
  (1,  1,  NULL, 'done',        0, '2023-04',    '2023-05',    9,    'print', NULL, NULL,   NULL, NULL, 0),
  (2,  2,  NULL, 'done',        0, '2024',       '2024',       7,    'audio', NULL, NULL,   NULL, NULL, 0),
  (3,  2,  NULL, 'done',        0, '2026-01',    '2026-02',    8,    'ebook', NULL, NULL,   NULL, NULL, 0),
  (4,  3,  NULL, 'done',        0, '2021',       '2021',       10,   NULL,    NULL, NULL,   NULL, NULL, 0),
  (5,  4,  NULL, 'done',        0, '2022',       '2025',       8,    NULL,    'PC', '100%', 62.5, NULL, 0),
  (6,  5,  NULL, 'in_progress', 0, '2025',       NULL,         NULL, NULL,    'PC', NULL,   12,   NULL, 0),
  (7,  6,  7,    'done',        0, '2024-01',    '2024-03',    8,    NULL,    NULL, NULL,   NULL, NULL, 0),
  (8,  6,  8,    'in_progress', 0, '2024-10',    NULL,         NULL, NULL,    NULL, NULL,   NULL, NULL, 0),
  (9,  9,  NULL, 'done',        0, '2024-06-14', '2024-06-14', 6,    'cinema', NULL, NULL,  NULL, NULL, 0),
  (10, 10, NULL, 'in_progress', 1, '2022',       NULL,         NULL, NULL,    NULL, NULL,   NULL, NULL, 0),
  (11, 12, NULL, 'done',        0, '2025-05-03', '2025-05-03', 9,    NULL,    NULL, NULL,   NULL, '{"city":"Lisbon","venue":"Teatro Azul"}', 0),
  (12, 17, NULL, 'done',        0, '2024-11-02', '2024-11-02', 7,    NULL,    NULL, NULL,   NULL, '{"city":"Chicago"}', 0),
  (13, 13, NULL, 'done',        0, '2025-02',    '2025-09',    NULL, NULL,    NULL, NULL,   NULL, NULL, 0),
  (14, 14, NULL, 'paused',      0, '2025-03',    NULL,         NULL, NULL,    NULL, NULL,   NULL, NULL, 0),
  (15, 18, NULL, 'done',        0, '2024-07',    '2024-07',    2,    NULL,    NULL, NULL,   NULL, NULL, 0),
  (16, 19, NULL, 'dropped',     0, '2024-02',    NULL,         5,    NULL,    NULL, NULL,   NULL, NULL, 0);

INSERT INTO pass_people (pass_id, person_id) VALUES (7, 1), (8, 1), (9, 1), (15, 4);

INSERT INTO activity (entry_id, pass_id, date) VALUES (10, 10, '2024'), (10, 10, '2025');

INSERT INTO recommendations (entry_id, person_id, free_text) VALUES
  (1, 2, NULL), (9, 1, NULL), (4, 1, NULL), (2, NULL, 'a podcast episode'), (18, 4, NULL);

INSERT INTO plays (id, entry_id, date, outcome) VALUES
  (1, 11, '2026-01-10', 'competitive'),
  (2, 11, '2026-02-01', 'competitive'),
  (3, 11, '2026-03-01', 'coop_win'),
  (4, 11, '2025-12-01', 'competitive');
INSERT INTO play_players (play_id, person_id, is_self, is_winner, score) VALUES
  (1, NULL, 1, 1, 82), (1, 1, 0, 0, 75),
  (2, NULL, 1, 0, 60), (2, 1, 0, 1, 71),
  (3, NULL, 1, 0, NULL), (3, 2, 0, 0, NULL),
  (4, NULL, 1, 1, NULL);

INSERT INTO tags (id, user_id, name) VALUES (1, 1, 'comfort');
INSERT INTO entry_tags (entry_id, tag_id) VALUES (1, 1);

-- 2024's book ranking. The Long Orbit (2023 only) was ranked in 2024 by
-- mistake: it isn't in that year, so it doesn't show.
INSERT INTO year_ranks (user_id, year, entry_id, rank) VALUES
  (1, 2024, 2, 'V'), (1, 2024, 19, 'k'), (1, 2024, 1, 'a'),
  (2, 2024, 18, 'V');

-- The movie has a Catalan title (from TMDB, in a real library).
UPDATE works SET titles = '{"ca": "Rumb al Nord"}' WHERE id = 9;
