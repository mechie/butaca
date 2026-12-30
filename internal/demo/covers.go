package demo

import (
	"bytes"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"

	"github.com/mechie/butaca/internal/covers"
)

// coverShape is a stand-in cover: the size and format a provider sends
// for that kind of work (from a survey of real responses), so
// pages lay out as they would with real covers. The picture is a
// generated block of colour; no real art is stored or fetched.
type coverShape struct {
	w, h   int
	format string // jpg, png or gif
}

var (
	tmdbPoster     = coverShape{500, 750, "jpg"}  // TMDB w500
	tmdbShort      = coverShape{500, 732, "jpg"}  // TMDB, a slightly short poster
	aniList        = coverShape{460, 640, "png"}  // AniList coverImage.extraLarge, a PNG one
	igdbCover      = coverShape{528, 704, "jpg"}  // IGDB t_cover_big_2x, always this size
	openLibrary    = coverShape{313, 500, "jpg"}  // Open Library -L
	hardcoverCover = coverShape{800, 1208, "jpg"} // Hardcover serves originals, larger than the 400 px kept
	squarish       = coverShape{485, 500, "jpg"}  // an odd edition's scan
	comicVine      = coverShape{400, 618, "jpg"}  // ComicVine medium_url
	comicGIF       = coverShape{467, 720, "gif"}  // ComicVine, a GIF one
	bggWide        = coverShape{800, 571, "jpg"}  // BoardGameGeek original, a wide box
	bggSquare      = coverShape{500, 501, "png"}  // BoardGameGeek, a square PNG
)

// demoCovers gives some of the library's works a stand-in cover, by
// title, in the shape their provider sends. Podcasts (their art isn't
// downloaded), live events, "other", a work whose provider had no
// picture and most custom works stay without one, as they would for real.
var demoCovers = map[string]coverShape{
	"The Lighthouse Keeper": tmdbPoster, "Paper Moons": tmdbPoster, "A Quiet Orbit": tmdbPoster,
	"Borrowed Summers": tmdbPoster, "The Glass Orchard": tmdbPoster, "Midnight Tram": tmdbPoster,
	"Atlas of Rain": tmdbPoster, "The Last Projectionist": tmdbPoster, "Velvet Tide": tmdbPoster,
	"Concrete Gardens": tmdbShort, "Kettle Weather": tmdbPoster, "The Unfinished Map": tmdbPoster, "Ferryman's Song": tmdbPoster,
	"Return to the Glass Orchard": tmdbShort, "The Long Way Round": tmdbPoster, "Lantern Festival": tmdbPoster,
	"Small Hours": squarish, // a custom work with a cover the user uploaded… or found
	"Night Ferry": tmdbPoster, "The Borrowed Kitchen": tmdbPoster, "Dunes of Ash": tmdbShort, "The Tidewater Inn": tmdbPoster,
	"Kites over Lisbon": tmdbPoster, "The Signal Box": tmdbPoster, "Starlight Courier": aniList, "Salt and Static": aniList,
	"A Field Guide to Fog": hardcoverCover, "The Cartographer's Daughter": hardcoverCover, "Under the Copper Sky": hardcoverCover,
	"Letters from the Lowlands": hardcoverCover, "A Lamplighter's Companion to the Northern Harbours: Being a Practical Primer on Wicks, Weather and the Keeping of Small Lights": hardcoverCover, "Ninety Lanterns": openLibrary, "How to Build a Boat": openLibrary,
	"Orchards of the North": openLibrary,
	"Notes from the Margin": hardcoverCover, // a series entry not in the library
	"Starfall Saga, Vol. 1": comicGIF, "Starfall Saga, Vol. 2": comicVine, "Ga to Rantan": aniList,
	"Orbit Gardener": igdbCover, "Tidebound": igdbCover, "Lantern Market": igdbCover, "Clockwork Lighthouse": igdbCover, "Endless Pastures": igdbCover, "Copper Canyon Line": igdbCover, "Moth Hotel": igdbCover, "Brass Orchard": igdbCover, "Kettle Station": igdbCover,
	"Harbour Masters": bggWide, "Lighthouse Rescue": bggSquare, "Harbour Masters: Storm Season": bggWide,
}

// demoPhotos gives some people a stand-in photo, by name, in a skin tone
// of their own; the rest keep their initial.
var demoPhotos = map[string]color.RGBA{
	"Alex":  {224, 179, 142, 255},
	"Riley": {141, 96, 66, 255},
}

// writePhoto draws a stand-in photo (a head and shoulders on a soft
// background, taken a little off-centre and landscape, as a phone would)
// and saves it as an upload of a person's photo is saved.
func writePhoto(dir string, skin color.RGBA) (string, error) {
	const w, h = 900, 600
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.RGBA{170, 190, 150, 255}}, image.Point{}, draw.Src)
	disc := func(cx, cy, rx, ry int, c color.RGBA) {
		for y := max(0, cy-ry); y < min(h, cy+ry); y++ {
			for x := max(0, cx-rx); x < min(w, cx+rx); x++ {
				dx, dy := float64(x-cx)/float64(rx), float64(y-cy)/float64(ry)
				if dx*dx+dy*dy <= 1 {
					img.Set(x, y, c)
				}
			}
		}
	}
	disc(500, 640, 260, 200, color.RGBA{61, 111, 138, 255}) // shoulders
	disc(500, 250, 120, 140, color.RGBA{59, 38, 24, 255})   // hair
	disc(500, 290, 105, 125, skin)                          // face
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		return "", err
	}
	return covers.SavePhoto(dir, buf.Bytes(), &covers.Frame{X: 0.25, Y: 0, W: 0.45, H: 0.675})
}

// coverImage draws a stand-in: a colour from the title, a darker band
// low down and a pale block where a title would be.
func coverImage(title string, w, h int) *image.RGBA {
	f := fnv.New32a()
	f.Write([]byte(title))
	n := f.Sum32()
	base := color.RGBA{uint8(60 + n%150), uint8(60 + (n>>8)%150), uint8(60 + (n>>16)%150), 255}
	dark := color.RGBA{base.R / 2, base.G / 2, base.B / 2, 255}
	pale := color.RGBA{240, 236, 228, 255}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{base}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(0, h*68/100, w, h*84/100), &image.Uniform{dark}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(w/10, h/10, w*9/10, h/10+h/9), &image.Uniform{pale}, image.Point{}, draw.Src)
	return img
}

// writeCover saves a stand-in in dir as the cover store saves a
// download (shrunk, under a new name) and returns the file name.
func writeCover(dir, title string, c coverShape) (string, error) {
	img := coverImage(title, c.w, c.h)
	var buf bytes.Buffer
	var err error
	switch c.format {
	case "jpg":
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85})
	case "png":
		err = png.Encode(&buf, img)
	case "gif":
		err = gif.Encode(&buf, img, nil)
	default:
		err = fmt.Errorf("unknown cover format %q", c.format)
	}
	if err != nil {
		return "", err
	}
	return covers.Save(dir, buf.Bytes())
}
