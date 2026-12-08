-- Every entry of a work, trashed ones too: library_entries_work keeps
-- only live ones, for uniqueness. A match's first seen year reads them.
CREATE INDEX library_entries_work_all ON library_entries(work_id);
