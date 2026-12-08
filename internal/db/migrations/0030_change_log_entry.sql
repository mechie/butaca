-- The entry a change belongs to, so an entry's history is read from an
-- index rather than from every change the user made. The audit triggers
-- fill it from now on; rows logged before take the entry History found
-- them by: their own, the one in their JSON, or their pass's or play's.
ALTER TABLE change_log ADD COLUMN entry_id INTEGER;

UPDATE change_log SET entry_id = CASE table_name
    WHEN 'library_entries' THEN row_id
    WHEN 'pass_people' THEN (SELECT entry_id FROM passes WHERE id = coalesce(after ->> 'pass_id', before ->> 'pass_id'))
    WHEN 'play_players' THEN (SELECT entry_id FROM plays WHERE id = coalesce(after ->> 'play_id', before ->> 'play_id'))
    ELSE coalesce(after ->> 'entry_id', before ->> 'entry_id')
END
WHERE table_name IN ('library_entries', 'passes', 'pass_people', 'activity', 'recommendations',
    'entry_tags', 'plays', 'play_players', 'year_ranks');

CREATE INDEX change_log_entry ON change_log(user_id, entry_id, id) WHERE entry_id IS NOT NULL;
