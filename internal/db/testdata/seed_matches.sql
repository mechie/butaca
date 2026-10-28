-- Matching sample data, on top of seed.sql: the imported custom works
-- being matched to providers. Iron Garden and A Quiet Engine wait for
-- review (A Quiet Engine found nothing); Northbound was accepted; Small
-- Hours was kept as entered.
INSERT INTO matches (user_id, work_id, status, hints, candidates, score, source, source_id, decided_by, into_work_id) VALUES
  (1, 10, 'review', '{"key": "comic:iron-garden", "year": 2023}',
   '[{"source": "anilist", "id": "9001", "title": "Iron Garden", "score": 0.95}, {"source": "comicvine", "id": "4001", "title": "Iron Gardens", "score": 0.8}]',
   0.95, NULL, NULL, NULL, NULL),
  (1, 3, 'review', '{"key": "book:a-quiet-engine"}', '[]', NULL, NULL, NULL, NULL, NULL),
  (1, 9, 'accepted', '{"key": "movie:northbound"}', '[]', 1.1, 'tmdb', '101', 'auto', 9),
  (1, 13, 'kept_custom', '{"key": "podcast:small-hours"}', '[]', NULL, NULL, NULL, 'user', NULL);
