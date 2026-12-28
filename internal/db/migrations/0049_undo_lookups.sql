-- Whether an assistant's action can still be undone depends on what was
-- done since to the rows it changed, to those on its passes, and to the
-- entries it added (store.undoRefused). The row and entry indexes find
-- most of it; these find the changes of rows on a pass, whichever table
-- and entry they're of (a companion, Steam play, a dismissed problem),
-- and the entries merged into another, without reading everything the
-- user changed since.
CREATE INDEX change_log_pass_before ON change_log(before ->> 'pass_id') WHERE before ->> 'pass_id' IS NOT NULL;
CREATE INDEX change_log_pass_after ON change_log(after ->> 'pass_id') WHERE after ->> 'pass_id' IS NOT NULL;
CREATE INDEX library_entries_merged ON library_entries(merged_into) WHERE merged_into IS NOT NULL;
