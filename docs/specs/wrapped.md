# Butaca Wrapped

A year in review told as a short sequence of cards: the year's stats
from `better-stats.md`, put as statements about the user rather than as
charts to read. The year in review stays the place to look things up;
Wrapped is the one to scroll through in December.

## Where it lives

- **`/stats/{year}/wrapped`**, for any year with something in it.
- **Offered from the year in review** ("Your 2026, wrapped") for a past
  year, and for this year from December 1. On Home, a card from December
  1 to January 15 offers the year just ending.
- **One page, cards stacked**, each a screen tall on a phone and
  snapping into place as it's scrolled (`scroll-snap`, no script), a
  column of cards from 60rem. Works without JavaScript and without
  motion; with motion allowed, a card's figure fades in as it arrives.

## The cards

Each card is a big figure, one sentence about it, and at most one
detail. A card with nothing to say for the year is skipped (rule: skip a
step that has nothing to decide).

1. **The year**: the total ("143 things in 2026"), the change from the
   year before, the year's fanned tickets art.
2. **The mix**: the leading type in words ("Mostly films: 45") and every
   type as a chip in its colour.
3. **Time**: hours watched, episodes, pages read, board game plays:
   whichever are known.
4. **Your months**: the busiest month and its count, over the month by
   month columns.
5. **Your streak**: the longest run of weeks in a row, with its weeks.
6. **People**: who you shared most with ("Alex, 12 times") with what
   you shared most, the next two, and how many people were new.
7. **How you score**: the average, how many 9s and 10s, the type you
   were kindest to and toughest on (from 3 scored each), and the top
   scored item.
8. **Best of the year**: each type's top cover (the ranking's #1, else
   the top score), as on the year in review.
9. **Firsts and lasts**: the first thing finished in the year and the
   latest.
10. **The end**: links to the year in review and the year in Library.

## Rules

- **Same numbers as Stats**: every figure comes from the store calls
  the year in review uses, so the two pages never disagree.
- **Words, not charts**, except the months' columns; each figure is in
  text for screen readers, and the page has one `h1` and an `h2` per
  card.
- **People and titles link** as on the year in review (Library filtered
  to the person and year; the entry).
- **No sharing out**: Butaca is reachable on a tailnet only, so there's
  no public link or image export; a card is sized to screenshot well.
- **Both languages**, every sentence in `en.go` and `ca.go`.
- **The demo library** has a year with every card.
