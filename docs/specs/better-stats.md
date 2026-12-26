# Better stats

The README's planned "better stats": what the year in review and all
time add, built from data Butaca already holds, and what Butaca Wrapped
(`wrapped.md`) reads. It extends decision "Stats is the year in review";
nothing here needs a migration or a new provider request.

## What's missing today

The year in review says how much, of what, the best, with whom, and how
scores spread. It can't say when in the year things happened, whether
there was a run of them, how scoring differs by type, or how much was
read. Page counts were left for later (decisions: "Page counts and
genres, when built, are read from `works.metadata` at query time").

## Additions

### Month by month (year in review)

A section after "By type": what was finished each month, a column per
month stacked by type in the type colours, with the busiest month in
words under it.

- **Counts finishes**: done passes finished in the year whose date has
  a month, one per item (a show's season, as elsewhere). A year's other
  activity (starts, sightings, plays) has no single month to land in, and
  passes' finish dates are the dates people log.
- **Undated finishes are said**, not hidden: "Plus 9 finished in 2026
  with no month", or "9 finished in 2026, none with a month" with no
  chart. The chart shows only when at least one finish has a month. A
  show counts by its seasons, as By type counts it: a pass of the whole
  show adds nothing in a year one of its seasons was finished.
- **No links on the columns**: Library has no month filter, and the
  rule is to link only what Library can filter.
- This year's months to come show as empty columns, so the chart keeps
  its shape.

### Streak (year in review)

A tile in "In numbers": the longest run of weeks in a row with
something logged, with its first and last week under it ("Mar 2 to
May 3"), and "still going" when it reaches this week or the one before
(this week may not have had its turn yet).

- **Weeks, Monday to Sunday**, not days: logging is by the day a thing
  ended, so a day streak measures logging habits, not watching ones.
- **Anything dated to the day counts**: a pass started or finished, an
  activity row, a board game play. Dates with only a month or a year
  can't be placed in a week and are left out.
- A run must lie within the year (a run across New Year counts in both
  years, cut at the boundary). Shown from 2 weeks.

### Scores by type (year in review)

Under "Scores", each type's average score for the year beside its all
time average ("Books 7.0 · all time 7.4"), most generous first.

- **Items as the spread counts them**: the mean of each item's scored
  passes in the year (`v_year_score` per item), board games by their
  entry's score.
- **From 3 scored items** a type gets a line; fewer would mislead, as
  the recommenders' averages already decide.

### Pages read (year in review, all time)

A tile beside "Watched": pages in books finished in the year (all time:
ever), each done pass counting its book's page count again, as rewatches
count runtimes again.

- **Read from `works.metadata` at query time** (`$.books[0].pages`,
  Hardcover's). Open Library works carry no page count; comics and manga
  count issues and volumes, not pages, and are left out.
- **Coverage is said when partial** ("from 4 of 9 books"), unlike
  runtimes: page counts come from one provider, so a bare total could
  stand for a third of what was read.
- **Audiobooks aren't read**: a pass with format audio adds no pages and
  isn't one of the books. Its logged hours count instead toward
  "Audiobook time" ("from 2 of 3 audiobooks" when some have none).
  Butaca keeps no provider's audiobook length (Hardcover has one on its
  editions; fetching it is a provider change), so only logged hours
  count.

### Hours played (year in review, all time)

A tile beside "Watched", and a section: the hours by platform, each with
its stores, how many playthroughs have hours, and the four most played
games. How time is counted: decision "Time played".

### All time

The tiles gain "Watched", "Played", "Pages read" and "Audiobook time" over all
time, when known.

### Assistants

`year_summary` adds pages read next to watched minutes, so an assistant
answers "how much did I read" with the same number.

## Left for later

- **Genres** and **scores against the crowd** need fields Butaca
  doesn't fetch from AniList, IGDB or Hardcover (only TMDB's details
  carry genres and a vote average). Adding them means re-walking anime
  chains and changing three providers' queries, with their budgets.
- **Time of day and weekday** patterns: dates have no time, and day
  dates are a minority of older libraries.
