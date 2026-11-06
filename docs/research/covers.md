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
  and 30 megapixels, under the caps (`provider.MaxBodyBytes`, 8 MB, and
  40 megapixels in `covers.Shrink`).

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
