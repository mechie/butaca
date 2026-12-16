# Spec: importing an export

Status: proposed (2026-12-16). Once built, what stays true moves to
`schema.md` ("Import") and `decisions.md`, and this page goes.

## What it's for

Getting a library back from a portable export (`schema.md`, "Export"):
moving to a new server, restoring one user without rolling back the
whole database, or giving a second login on the same server a copy.
The SQLite snapshot stays the way to restore a whole server.

## What it does

- **Into an empty library only.** The target user has no rows of their
  own yet (no entries, people, tags, collections, views, ranks, Steam
  games or matches, trashed ones included). Nothing existing is merged,
  overwritten or deduplicated, so nothing needs a conflict rule. Merging
  into a library in use is a later step (open question 1).
- **Everything the export holds comes in**, trashed rows with their
  `deleted_at`, merged entries and people with their `merged_into`.
- **Every row gets a new ID**, and every reference is remapped. Which
  columns reference what is read from the schema's foreign keys
  (`pragma_foreign_key_list`), so a new table or column needs no import
  code unless it's special (below). A reference to the user is the
  target user.
- **Shared rows are reused when the server has them.**
  - A live provider work (`is_custom = 0`, no parent) is the server's
    live work of the same type with the same ID at its source (the
    first of `registry.Sources` its `external_ids` has), as adding from
    the catalog finds it. Its seasons are that work's seasons of the
    same number. What the server has is kept as it is.
  - A shared collection (`user_id` NULL) is the server's live one of
    the same kind with an equal ID in `external_ids`; its works are the
    server's.
  - Anything else is added: custom works (which stay per add, with
    `created_by` the target user), provider works the server lacks
    (without a snapshot: the refresh chore fetches it, cover included),
    trashed or merged works, collections.
- **What the export doesn't carry stays empty.** Covers and photos
  aren't exported: new works, people and Steam games get none
  (`cover_path`, `photo_path`, Steam `cover_url` NULL), provider works
  fetch theirs again, custom ones and people need theirs again by hand.
  Lengths (`minutes`, `episodes`) come back with the snapshot.
- **Settings fill gaps.** The user's `locale`, `theme` and `steam_id`
  are set from the export only where they are unset. The login and
  display name stay the target's.
- **Saved views keep their filters.** A view's query names tags and
  people by opaque ID (`internal/pid`). One that decodes with this
  server's key to a row in the export is rewritten to the new row; one
  that doesn't (an export from another server) loses that filter, and
  the report counts it.
- **Matching carries on.** Match rows keep their status; pending ones
  are queued (web) or wait for Match imported titles in /review (CLI).
- **One transaction.** Any row the schema refuses (a CHECK, a unique
  index, a reference to a row the export lacks in a NOT NULL column)
  aborts the whole import, naming the table and row. A missing
  reference in a nullable column becomes NULL.

## Which exports

- JSON (`butaca-export-*.json`) and CSV (`butaca-export-*.zip`). Values
  are read by the target column's type; in CSV an empty field is NULL
  in a nullable column (so `''` and NULL don't survive the round trip
  there, as `schema.md` already says).
- `format` must be `butaca-export`, `version` 1. A `schema_version`
  newer than the server's is refused ("update Butaca first"); an older
  one is read by column name, and a column the server no longer has is
  refused rather than dropped.
- Up to 64 MB (a large library's JSON is a few MB).

## Where

- **CLI**: `butaca import export -login LOGIN [-dry-run] FILE`. Takes a
  snapshot first, like the AntennaPod import; `-dry-run` reports
  without writing. Undo is restoring that snapshot.
- **Web**: Settings → Your data → Import, a page of its own
  (`/settings/import`): a file field and Import, with a line on what it
  does. A non-empty library gets the page without the form, saying why.
  After importing it goes to Home with a toast saying what came in. The
  page takes no snapshot of its own (the daily one is there), so its
  text says the library must be empty and that the import can't be
  undone from the app.
- Home's empty state for a new user links to the page.

## The report

Counts by kind: entries, passes, people, tags, collections, views;
works reused from the catalog vs added; filters dropped from views;
settings filled; matches pending.

## Open questions

1. **A library that isn't empty.** (a) refuse, as above; (b) merge:
   add what's missing, an entry of a work already in the library gains
   the export's passes and activity, people and tags join by name; (c)
   replace: trash the current library, then import. Pick: (a) now, (b)
   later if wanted; (c) is a footgun with Trash as the only undo.
2. **Web undo.** No Undo on the toast: trashing a whole library row by
   row is slow and leaves a full Trash. Restoring the snapshot stays an
   operator's job.
