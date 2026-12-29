# What cover URLs return

What each provider's cover URL serves, measured from the URL the client builds
(`internal/provider/*`) and fetched like `internal/covers` does: no `Accept`
header, redirects followed. Survey of 2026-10-31: about 10 popular works per
provider plus outliers (very old books, indie games, wide boxes, works without
a cover), and 40 consecutive BoardGameGeek IDs for a less popular sample, fetched
at a slow, steady pace.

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
| shared.akamai.steamstatic.com | none | `public, max-age=315318144` | no |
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

The limits (`internal/covers/covers.go`, `shrink.go`): bodies share 20 MiB,
decoding gets 44 MiB, two download slots, 2 req/s per host. They were set by
measuring `covers.Shrink` on synthetic images and bursts of `Store.Preview`
in a container limited to 128 MiB with 40 MiB of heap already allocated.
Without them, a 77 KB 1x40,000,000 PNG, a progressive 4:4:4 JPEG of 30
megapixels or a 16-bit 6300x6300 PNG (all under 1.2 MB on the wire) needed
300 MB to 3.8 GB and were OOM-killed; with them, such images are refused and
the worst accepted cases (a cover at both caps, 8 big JPEGs at once) peak
around 120 MB. The 8 JPEGs take longer than the 10 seconds `/add/thumb`
waits, so the last of such a burst shows no picture.

`GOMEMLIMIT` (`compose.example.yml`), measured 2026-12-24 with the same
container and heap, counting memory that can't be reclaimed:

| Burst of `Store.Preview` | No limit | `100MiB` | `110MiB` |
| --- | --- | --- | --- |
| 24 ordinary covers (1000×1500, 475 KB) | 126 MiB, 5 s | 98 MiB, 5–6 s | 107 MiB, 6 s |
| 8 JPEGs of 30 megapixels, 4.5 MB | 99 MiB, 16 s | 98 MiB, 20 s, 2.5× the CPU | 99 MiB, 16 s |
| 1 JPEG of 30 megapixels, 16 MB | 106 MiB, 2.5 s | 104 MiB, 3–4 s | 104 MiB, 3 s |

Ordinary covers are what fills the container: one under 1600 pixels a side
that takes 8 MiB or less skips the `debug.FreeOSMemory` calls in `load`.
SQLite's memory is mapped outside Go's heap, so `GOMEMLIMIT` doesn't count
it and needs room left for it. Nor does it count files in a tmpfs, as the
container's `/tmp` is, so large uploads go to the data folder.

Uploads, measured 2026-12-24 on the whole server (about 40 MB idle) with
a 128 MB limit and no swap. "Before" had no budget, read an export whole
and kept large files in `/tmp`:

| Upload | Before | Now |
| --- | --- | --- |
| 2 JPEGs of 28 megapixels, 20 MB, at once | killed | |
| 6 of them at once | | 126 MB |
| An export of 16 MB (13,800 titles) | killed | imported |
| An export of 63 MB (51,700 titles) | | imported |

An import's peaks say little, as they include disk cache the kernel takes
back when it needs to: the server's own memory stays under 60 MB at
either size. With the file in `/tmp`, one of 63 MB was killed by the file
alone.

- **Why peaks beat the pixels.** `draw.CatmullRom.Scale` allocates a buffer of
  `output width × source height × 32 bytes`, which is what makes a 77 KB
  sliver the worst case of all. Reducing first bounds it at about 20 MB.
- **`image.DecodeConfig` hides most of the cost of a JPEG**: it says
  `YCbCr` for 4:2:0 and 4:4:4 alike, and nothing about progressive files,
  which keep their coefficients until the end (4 bytes a sample in
  `image/jpeg`, 2 in the `jpeg16` copy Butaca decodes with), or RGB ones,
  which get a further 4-byte copy. With `jpeg16`, a 1616×2445 progressive
  4:4:4 cover takes 34 MiB instead of 57, and an 1800×2700 one 42 MiB
  instead of 70.
- **A PNG's and a GIF's header hide some too.** A grey PNG with a
  transparent colour (a `tRNS` chunk) decodes to 4 bytes a pixel instead of
  1, or 8 instead of 2 with 16 bits: a 54 KB one of 4800×4800 allocates
  184 MB. An interlaced GIF is copied to put its rows in order, 2 bytes a
  pixel.
- **A WebP's size can be trusted**: the decoder refuses a frame that doesn't
  match the `VP8X` canvas. Its colour model can't: a `VP8X` header says
  `YCbCr` even over a lossless frame. A lossy one takes 1.5 bytes a pixel
  and a copy of the file, and transparency 1 more, plus a lossless image
  when it's compressed. A lossless one takes 4 to 7 bytes a pixel, and
  about 80 KB at most for each of up to 2,600 groups of codes: one of
  192×200 pixels and 1.2 MB allocates 198 MB. On 400 made by libwebp,
  `covers.webpBytes` was within 70 KB of what the decoder allocated.
