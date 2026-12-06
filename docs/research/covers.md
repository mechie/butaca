# What cover URLs return

What each provider's cover URL serves, measured from the URL the client builds
(`internal/provider/*`) and fetched like `internal/covers` does: no `Accept`
header, redirects followed. Survey of 2026-10-31: about 10 popular works per
provider plus outliers (very old books, indie games, wide boxes, works without
a cover), and 40 consecutive BoardGameGeek IDs for a less popular sample. Done
through the paced exploration script (see `providers.md`), with images at
1 req/s per host.

## Per provider

| Provider (URL) | Content-Type seen | Width × height | Bytes | Sample |
| --- | --- | --- | --- | --- |
| TMDB (`w500` poster) | jpeg | 500 × 732–750 | 34–138 KB | 11 movies and shows, 1922–2023 |
| IGDB (`t_cover_big_2x`) | jpeg | always 528 × 704, whatever the source (600×800 to 2600×3467); `t_cover_big` is 264 × 352 | 7–79 KB | 11 games, Pong to indie |
| AniList (`coverImage.extraLarge`) | jpeg, sometimes png | ~460 × 636–717; old entries only have the ~230 px file, which `large` always is | 22–490 KB (the png is the big one) | 5 anime, 5 manga |
| Open Library (`/b/id/<cover_i>-L.jpg`) | jpeg | ~285–338 × 475–500 | 20–67 KB | 11 books, 1478 to 2021 |
| Hardcover (`image.url`) | jpeg | 327×500 to 1695×2560; full-size upload | 32–457 KB | 10 books |
| ComicVine (`image.medium_url`) | jpeg (one labelled gif) | 204×300 to 720×960 | 14–302 KB | 10 volumes, 1938–2021 |
| BoardGameGeek (`<image>`) | jpeg, ~1 in 6 png | 115×144 to 6478×4673; full-size upload, often landscape or square | 9.6 KB – 3.2 MB | 11 popular games + 36 by ID |

- **Content-Type can lie.** ComicVine served a JPEG as `image/gif` (Bone).
  `covers.Shrink` goes by the bytes (`image.DecodeConfig`), never the
  header; keep it that way.
- **AniList's `large` is the `/cover/medium/` file, `extraLarge` the
  `/cover/large/` one.** Entries without a large file (2 of 10, both
  old, file names without the `bx` prefix) give the medium URL for
  `extraLarge` too; their `/cover/large/` URL is a 404. The placeholder
  is `/cover/medium/default.jpg` in both fields.
- **Hardcover's `image.width`/`height`** matched the served file every time,
  so they can be trusted before downloading.
- **BoardGameGeek has no size choice.** The `<image>` URL is a signed
  `__original` URL, and `<thumbnail>` is `fit-in/200x150`, too small for a
  cover. Four of 47 images were over 1 MB; the largest, Chess, was 3.2 MB
  and 30 megapixels, under the caps (`covers.maxBytes` and the memory
  budget in `covers.Shrink`; see below).

## When there is no cover

| Provider | What the API gives | What the image host does |
| --- | --- | --- |
| TMDB | `poster_path: null` (2 of 20 results searching "Untitled") | — |
| IGDB | `cover` left out of the game; about 14% of main games (`game_type = 0`) have none | — |
| AniList | A real URL, `…/cover/medium/default.jpg`; 1 of the 25 newest anime had it (the client drops it) | 200, a 220×330 placeholder JPEG (22 KB) |
| Open Library | `cover_i` left out of the search hit (the web serial *Pact*) | An unknown cover ID returns **200 with a 1×1 GIF** (43 bytes); with `?default=false` it returns 404 |
| Hardcover | `image: null`, even on books with 1,000+ readers | — |
| ComicVine | A real URL ending `-blank.png` (the client already drops it) | 200, a 960×960 placeholder PNG (129 KB) |
| BoardGameGeek | `<image>` left out (4 of 40 IDs) | — |

Open Library's 1×1 GIF only matters for a cover ID that doesn't exist; the
client only builds URLs from `cover_i`.

## Host behaviour

| Host | Redirects | `Cache-Control` | Serves WebP if asked |
| --- | --- | --- | --- |
| image.tmdb.org | none | `public, max-age=31919000` | **yes**: `Accept: image/webp` gives WebP (19 KB instead of 34 KB) |
| images.igdb.com | none | `public, max-age=31536000, immutable` | no |
| s4.anilist.co | none | `max-age=2678400` | no |
| covers.openlibrary.org | most covers 302 to `ia*.us.archive.org` (`view_archive.php`), some through `archive.org/download/…` first | `public`, `Expires` a century out | no |
| assets.hardcover.app | none | `max-age=14400` | no |
| comicvine.gamespot.com | none | `public, max-age=604800` | no |
| cf.geekdo-images.com | none | `max-age=157680000,public` (`Vary: Accept`) | no, for this image |

- Open Library's redirects are why `covers.archiveHost` allows `archive.org`
  and its subdomains.
- One Open Library fetch returned a transient **502 `text/html`**; the retry
  worked. The provider client treats 5xx as retryable, and decoding
  keeps an HTML error page out of the cover store.

## Memory when decoding

Peak RSS of `covers.Shrink` on synthetic images, each alone in a fresh
process with `GOGC` at its default. "Killed" means OOM-killed in a Docker
container limited to 128 MiB (no swap), with 40 MiB of heap allocated first
to stand in for the running app; "after" uses 48 MiB, to allow for a body at
the 8 MB cap as well. The app itself wasn't run in these containers.

| Image | File | Decoder needs | Before: peak, at 128 MiB | After, at 128 MiB |
| --- | --- | --- | --- | --- |
| 6478×4673 JPEG, baseline 4:2:0 | 0.5 MB | 1.5 B/px, 45 MB | 134 MB, killed | 101 MB |
| Same, progressive 4:2:0 | 0.1 MB | 7.5 B/px | 312 MB, killed | refused |
| Same, progressive 4:4:4 | 0.2 MB | 15 B/px | 534 MB, killed | refused |
| 6300×6300 PNG, 8-bit RGBA | 0.9 MB | 4 B/px | 274 MB, killed | refused |
| 6300×6300 PNG, 16-bit RGBA | 1.2 MB | 8 B/px | 430 MB, killed | refused |
| 6300×6300 PNG, 16-bit gray | 0.5 MB | 2 B/px | 196 MB, killed | refused |
| 1×40,000,000 PNG, gray | 77 KB | 1 B/px | 3.8 GB, killed | 94 MB |
| 3500×3500 PNG, 8-bit RGBA (at the budget) | 0.3 MB | 4 B/px | not run | 106 MB |
| 2000×3200 JPEG, progressive 4:2:0 (at the budget) | 18 KB | 7.5 B/px | not run | 103 MB |
| 2400×2500 PNG, interlaced RGBA (at the budget) | 46 KB | 8 B/px | not run | 104 MB |
| 6324×6324 PNG, gray | 0.2 MB | 1 B/px | not run | 97 MB |
| 1630×1630 PNG of noise (near the body cap) | 7.8 MB | 4 B/px | not run | 81 MB |

Bursts through `Store.Preview`, each from its own host and all at once, in
the same container with 40 MiB allocated first. The test's own TLS server ran
in that process too, so these overstate a little. Five runs of each with the
final code. Without slots the first three were killed; the fourth wasn't run
that way.

| Burst | Peak | Time |
| --- | --- | --- |
| 200 PNGs of 1 MB | 118–121 MB | 7.5 s |
| 30 PNGs of 7.8 MB | 98 MB | 5.5 s |
| 8 JPEGs of 30 megapixels | 102 MB | 11 s |
| 8 PNGs at the budget | 105 MB | 5 s |

One big cover with an 8 MiB body downloading beside it, in the same
container (three runs each; the test server served files from disk):

| Code | Big cover | Peak |
| --- | --- | --- |
| 8 MB bodies, 48 MiB decoding | PNG of 7.7 MB, 3460×3460 RGBA (at the budget) | 130 MB |
| Bodies share 20 MiB, 44 MiB decoding | PNG of 17 MB, 3000×3000 RGBA (podcast art at its largest size) | 115 MB |
| Same | PNG of 19.8 MB, 3390×3390 RGBA (at both caps) | 120 MB |

The container is killed at about 134 MB. The 8 JPEGs take longer than the
10 seconds `/add/thumb` waits, so the last of such a burst would show no
picture.

- **Why peaks beat the pixels.** `draw.CatmullRom.Scale` allocates a buffer of
  `output width × source height × 32 bytes`, which is what makes a 77 KB
  sliver the worst case of all. Reducing first bounds it at about 20 MB.
- **`image.DecodeConfig` hides most of the cost of a JPEG**: it says
  `YCbCr` for 4:2:0 and 4:4:4 alike, and nothing about progressive files,
  which keep 4 bytes of coefficients per sample until the end, or RGB
  ones, which get a further 4-byte copy.
- **A WebP's size can be trusted**: the decoder refuses a frame that doesn't
  match the `VP8X` canvas. Its colour model can't: a `VP8X` header says
  `YCbCr` even over a lossless frame, hence 4 B/px for all of them.
