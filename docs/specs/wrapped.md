# Butaca Wrapped

A year in review told as a short story of cards: the year's stats from
`better-stats.md`, put as statements about the user rather than as
charts to read, each card easy to send to someone as an image. The year
in review stays the place to look things up; Wrapped is the one to tap
through in December and share.

## Where it lives

- **`/stats/{year}/wrapped`**, for any year with something in it.
- **Offered from the year in review** ("Your 2026, wrapped") for a past
  year, and for this year from December 1. A Home card from December 1
  to January 15 offering the year just ending is left for later.

## The story

- **Without JavaScript** the page is the cards stacked, each a screen
  tall on a phone, snapping into place as it's scrolled
  (`scroll-snap`), a column of cards from 60rem.
- **With JavaScript** the same page plays as a story: one card at a
  time, full screen, progress marks at the top and "6 of 10" for screen
  readers. Tapping the right two thirds goes on, the left third goes
  back; swiping sideways does the same, arrow keys too. Swiping down,
  Escape or ✕ closes it onto the scrolling page at that card. No timer:
  a card stays until it's tapped, so there's time to read it and share
  it. The URL's fragment (`#people`) follows the card, so Back and a
  reload land where they were.
- **Motion**: with motion allowed a card's figure fades in as it
  arrives; with reduced motion, cards just swap.

## The cards

Each card is a kicker, a big figure, one sentence about it and a detail
or two, words in the top half and its picture in the bottom half. A card
with nothing to say for the year is skipped (rule: skip a step that has
nothing to decide). Counts come first ("12 movies", "12 pel·lícules").

1. **Your year**: the total, "titles logged" (or "so far this year"),
   and the change from the year before as a badge, over a spiral of
   marks, one per title, by type.
2. **The mix**: the leading type, "12 of your 40 titles, then 10
   movies", over a bar per type in its colour, labelled count first.
3. **Time**: hours watched when known, the other amounts on one line
   (episodes, pages, audiobook hours, board game plays); else the first
   amount known. Over the hours as tally marks.
4. **Month by month**: the busiest month, marked over a column per
   month in the types' colours; when the months after it match it,
   "opened your busiest run … through June".
5. **Longest streak**: weeks in a row, how many of the year's weeks had
   something, over a strip of every week of the year (this year's up to
   this week) with the run in navy under its dates.
6. **How you score** (from 3 scores on): the average, how many 9s and
   10s, the type you were kindest to and toughest on (from 3 scored
   each), over the 1-10 histogram, the 9s and 10s in navy.
7. **Your people**: who you shared most with, how often, what you
   shared and who was new, the three with their photos (or initials)
   in rings, one per time together where there's room. With names
   hidden, the images lead with "6 times" and the initials.
8. **First and latest**: the two covers with their dates, and "From 19
   February to 16 December" when they differ, over a line through the
   year with both marked.
9. **Best of the year**: each type's top title (the ranking's #1, else
   the top score), up to six, the same on the page and the image, over a
   band per pick in its cover's tint.
10. **That was {year}**: the best covers and six numbers (titles, hours
    watched, mostly, busiest month, streak, most with), with links to
    the year in review and the year in Library.

## Sharing

Butaca is reachable on a tailnet only, so nothing is shared as a link:
a card leaves as a picture, the way people send these.

- **Each card is a JPEG**, 1080×1920, drawn by the server
  (`/stats/{year}/wrapped/{card}.jpg`) in the card's colours with Figtree
  and a small "butaca" footer, so it looks the same from every phone and
  needs no canvas code. Covers and people's photos come from the local
  cache. JPEG, not PNG: photos, covers and drawn backgrounds are a
  fraction of the size.
- **"Share this card"** on each card opens a sheet with the image's
  preview. With the Web Share API and file sharing, "Share image" hands
  the picture to the phone's share menu; otherwise it's a download link (and
  that link is what the page has without JavaScript).
- **"Share all"** sends every card at once where the share menu takes
  several files, else downloads them as one zip
  (`/stats/{year}/wrapped.zip`).
- **Hide names**, a switch in the sheet, on by default: people on the
  images become their initials ("A. R."), and their photos become
  initial avatars. It changes the images only; the page keeps names and
  links. The switch is remembered on the device.
- **Text the font can't draw** (a title in Japanese, say) is drawn in
  the fallback font where it has the glyphs, and otherwise the card
  shows the cover without the title.

## Looks

- **Words on top, art below**: on the page and the image, the text keeps
  to the top half and the chart, covers or people to the bottom half,
  never under words; images keep a footer band for "butaca"
  (`storycard.WordsEnd`, `ArtEnd`, and `ImageSlots` for where covers
  and photos sit). A card on the page is 9:16 with the same bands as
  rows (960, 756 and the rest of 1920, the share button in the last)
  and the image's margins, so a background drawn for the image lines up
  on the page; a band only grows past its share when what's in it can't
  fit (a narrow phone, a long recap). The people's photos and the
  covers (first and latest, Best of, the recap's five in one row) sit
  where the image has them, as a share of the card, and a big figure is
  no bigger than the image's, so a long one keeps to a line: the page
  links `/stats/{year}/wrapped.css`, rules made from the image's layout
  (`wrapped_slots.go`), as the CSP lets a page carry no style of its
  own. Photos and covers start lower only when the page's words run
  longer than the image's.
- **A drawing per card, one look in either theme**: each card is its
  own cut-paper drawing (decision "Wrapped card backgrounds",
  `internal/wrapbg`), wired in by `s.wrappedBackground`
  (`internal/web/wrapped_bg.go`): a ground of the card's colour, its
  words in the one colour, ink or cream, the ground keeps contrast with,
  its shapes edged in a deeper shade where they'd fade into it,
  and its art in the band under them, the same on the page (inline SVG,
  anchored to the card's top) as in its picture. Your year and Best of
  are dark navy; the others take turns per user and year, no two
  neighbours alike. Art that draws the card's chart (the mix, months,
  streak, scores) replaces it, and rings and joins the covers and
  photos where `ImageSlots` puts them.

## Rules

- **Same numbers as Stats**: every figure comes from the store calls
  the year in review uses, so the page, the images and the year in
  review never disagree.
- **Words first**: the charts (mix bars, months, streak strip, score
  histogram) only illustrate the sentence above them; each figure is in
  text for screen readers (a chart a background draws is listed in
  words, as the background is hidden from them), and the page has one
  `h1` and an `h2` per card.
- **People and titles link** as on the year in review (Library filtered
  to the person and year; the entry), on the page only.
- **Images carry no IDs**: no row IDs, URLs or anything from the
  library but what the card shows.
- **Both languages**, every sentence in `en.go` and `ca.go`, the images
  in the user's language.
- **The demo library** has a year with every card.
