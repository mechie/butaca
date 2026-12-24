# Butaca Wrapped

A year in review told as a short story of cards: the year's stats from
`better-stats.md`, put as statements about the user rather than as
charts to read, each card easy to send to someone as an image. The year
in review stays the place to look things up; Wrapped is the one to tap
through in December and share.

## Where it lives

- **`/stats/{year}/wrapped`**, for any year with something in it.
- **Offered from the year in review** ("Your 2026, wrapped", at the foot
  of the year's headline, in Wrapped's navy) for a past
  year, and for this year from December 1. A Home card from December 1
  to January 15 offering the year just ending is left for later.

## The story

- **Without JavaScript** the page is the cards stacked, each a screen
  tall on a phone, in columns from 60rem. They don't snap as they're
  scrolled: the page's header and foot aren't cards, so it sprang back
  from them.
- **With JavaScript** the same page plays as a story: one card at a
  time, full screen, progress marks at the top and "6 of 12" for screen
  readers. On a phone with room for more than a 9:16 card between the
  marks and its bottom safe area, the card is laid out to its screen
  and fills it, the marks lying over the card's top in its ink
  (app.js tells the server the screen's size and safe areas, the
  "screen" cookie, on every page and as the phone turns); on any other,
  or before any page has set the cookie (Wrapped as a browser's first
  page; the demo site, whose service worker can't read it), it keeps
  9:16 under the marks. Tapping the right two thirds goes on, the left third goes
  back; swiping sideways does the same, arrow keys too. Swiping down,
  Escape or ✕, at the top right, goes back to the year in review: the
  stacked page is only for a browser without JavaScript. Every
  card's covers and photos load as the story opens, not as each card
  shows. The URL's fragment (`#people`) follows the card, so Back and a
  reload land where they were, and so does an entry's back
  link (app.js keeps the page with its fragment as it's left).
- **It goes on by itself**: a card gives way to the next after 8
  seconds, its progress mark filling as they pass; the last one stays.
  The pause button, at the top left, stops and starts it, and on the last
  card plays it again from the first. The time also waits under a held
  finger (letting go isn't a tap), while a share sheet is open, while the
  keyboard is on one of the card's links, as a link is followed and while
  the app is out of sight. With reduced motion it starts paused.
- **Motion**: with motion allowed a card's figure fades in as it
  arrives; with reduced motion, cards just swap.

## The cards

Each card says one thing in large type, with a detail or two, among
shapes that count the same thing. A card with nothing to say for the
year is skipped (rule: skip a step that has nothing to decide). Counts
come first ("12 movies", "12 pel·lícules").

1. **Your year**: the total, "titles logged" (or "so far this year"),
   and the change from the year before as a badge, under a mark per
   title (past 3,000, one for several), by type.
2. **The mix**: the leading type across the card, "12 of your 40
   titles", and a row per type, a tile per title, with its count.
3. **Time**: hours watched when known, under a tally mark per hour (past
   2,500, one for several, as the card says), then
   the other amounts (episodes, pages, audiobook hours, board game
   plays); else the first amount known.
4. **Month by month**: the busiest month and its count, with the months
   that match it, else the quietest or how many had nothing, over a
   column per month, a tile per title; tiles too small to see are one
   solid piece as long as they'd be, as on the mix and the scores.
5. **Longest streak**: weeks in a row and when, beside a bar per week of
   the year (this year's up to this week), the streak's the tallest.
6. **How you score** (from 3 scores on): the average, how many 9s and
   10s, the type you were kindest to and toughest on (from 3 scored
   each), over a column per score, its tiles from white for a 1 to navy for a 10.
7. **Your people**: who you shared most with, how often, what you
   shared, the next two and who was new, under rings, one per time
   together, as many as show, each disc's shadow darkening what it
   falls on.
8. **Achievements** (from 1 dated Steam unlock): how many, in how many
   games, over a mountain per game, a layer per unlock (ten, in a year
   with over 70 in one game), those under 10% of players gold at its top,
   with the rarest at their foot, foil when under 1%.
9. **100% club** (from 1 game): a playing card per game taken to 100% in
   the year, dealt from fewest achievements to most, its count and a
   medal in the corners. Past 36 the last is face down with how many more.
10. **Time played** (from a game played for half an hour): the hours, and
    the longest run of days in a row, over a paper snake with a stripe
    per hour in its games' colours: the four most played, then the other
    new ones and the others played before, each a line of its key. A
    game played in an earlier year has a loop by its name. Past 750
    hours a stripe is several; the card never says what one is worth.
11. **Game of the month** (from 3 months with one): a sticker album with
    each month's most played game, a motif of its own where a month has
    none.
12. **Welcome back**: the game gone back to after the longest without it,
    at least 12 months: how many, or from 24 in years, a calendar leaf
    for each month and a pad for each whole year.
13. **First and last**: the two covers with their dates, over a
   calendar of the year with the days between them in navy.
14. **Best of the year**: each type's top title (the ranking's #1, else
   the top score), up to six, each a ticket (the cover, and under it the
   type and two lines of title), in rows of two or, from five, three, each
   row in the middle of the card, on a soft shadow, over a band per pick
   in its cover's tint, striped once per point, together covering the
   card.
15. **That was {year}**: the best covers, each whole, in a staggered
    row, and six numbers (titles, hours watched, mostly, busiest month,
    streak, most with), with links to the year in review and the year in
    Library.

## Sharing

Butaca is reachable on a tailnet only, so nothing is shared as a link:
a card leaves as a picture, the way people send these.

- **Each card is a JPEG**, 1080×1920, drawn by the server
  (`/stats/{year}/wrapped/{card}.jpg`) as the page shows the card, with
  "Wrapped {year}" and "butaca" in the corner the page has its share
  button in. It looks the same from every phone and needs no canvas
  code. Covers and people's photos come from the local cache. JPEG, not PNG: photos, covers and drawn backgrounds are a
  fraction of the size.
- **"Share this card"** on each card opens a sheet with the image's
  preview. With the Web Share API and file sharing, "Share image" hands
  the picture to the phone's share menu; otherwise it's a download link (and
  that link is what the page has without JavaScript).
- **"Share all"**, in the last card's sheet, sends every card at once
  where the share menu takes several files, else downloads them as one
  zip (`/stats/{year}/wrapped.zip`).
- **Hide names**, a switch in the sheet, on by default: people on the
  images become their initials ("A. R."), and their photos become
  initial avatars. It changes the images only; the page keeps names and
  links. The switch is remembered on the device, and waits while a
  preview is drawn or a picture is shared.
- **Text the font can't draw** (a title in Japanese, say) is drawn in
  the fallback font where it has the glyphs; otherwise the picture
  says the work's type, and "?" for a name.

## Looks

Decision "Wrapped cards": each card is cut paper in a composition of its
own, 9:16, the same on the page as in its picture and in either theme;
on a taller phone whose screen cookie the request carries, the page's
is the picture's with the room left over between the words at its top
and its foot (`wrapbg.Frame`). Without one, or when the screen less the
story bar and safe areas is no taller than 9:16 (a 412×740 screen:
684px left, 732px needed), it is the picture's.
`internal/wrapbg` lays it out and `internal/web/wrapped_bg.go` puts it on
the page.

## Rules

- **Same numbers as Stats**: every figure comes from the store calls
  the year in review uses, so the page, the images and the year in
  review never disagree.
- **Words first**: the shapes only illustrate the card's words; what they
  count is listed in text for screen readers, as the drawing is hidden
  from them, and the page has one
  `h1` and an `h2` per card.
- **People and titles link** as on the year in review (Library filtered
  to the person and year; the entry), on the page only.
- **Images carry no IDs**: no row IDs, URLs or anything from the
  library but what the card shows.
- **Both languages**, every sentence in `en.go` and `ca.go`, the images
  in the user's language.
- **The demo library** has a year with every card.
