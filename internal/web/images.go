package web

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/store"
)

// The image field ("image_field" in partials.html) is the same for a
// custom work's cover and a person's photo: a file (image), the part of
// it to keep as framed in the browser (image_frame: x y w h, fractions of
// the image as shown), and a box to remove the one there is
// (image_remove). Both go through the covers package, with the limits a
// downloaded cover has.

// imageChange is what an image field asks for.
type imageChange struct {
	body   []byte        // a new image; nil for none
	frame  *covers.Frame // its framing; nil for none
	remove bool
}

func (c imageChange) none() bool { return c.body == nil && !c.remove }

// errImage marks the field when the file isn't an image Butaca can use.
var errImage = &store.ValidationError{Field: "image", Msg: "error.image"}

// imageForm reads the image field from a multipart form.
func imageForm(r *http.Request) (imageChange, error) {
	var c imageChange
	c.remove = r.PostFormValue("image_remove") != ""
	if r.MultipartForm == nil || len(r.MultipartForm.File["image"]) == 0 {
		return c, nil
	}
	fh := r.MultipartForm.File["image"][0]
	size := fh.Size
	if size == 0 {
		return c, nil // no file picked
	}
	if size > maxUpload { // parseForm refuses it sooner
		return c, errImage
	}
	f, err := fh.Open()
	if err != nil {
		return c, err
	}
	defer f.Close()
	c.body = make([]byte, size)
	if _, err = io.ReadFull(f, c.body); err != nil {
		return c, err
	}
	c.remove = false
	c.frame = parseFrame(r.PostFormValue("image_frame"))
	return c, nil
}

// parseFrame reads "x y w h"; nil unless it's four fractions with some
// area.
func parseFrame(s string) *covers.Frame {
	parts := strings.Fields(s)
	if len(parts) != 4 {
		return nil
	}
	var v [4]float64
	for i, p := range parts {
		f, err := strconv.ParseFloat(p, 64)
		if err != nil || f < -1 || f > 2 {
			return nil
		}
		v[i] = f
	}
	if v[2] <= 0 || v[3] <= 0 {
		return nil
	}
	return &covers.Frame{X: v[0], Y: v[1], W: v[2], H: v[3]}
}

// saveImage stores a new image with save and returns its file; "" when
// there's none.
func (s *server) saveImage(c imageChange, save func(dir string, body []byte, fr *covers.Frame) (string, error)) (string, error) {
	if c.body == nil {
		return "", nil
	}
	name, err := save(s.Covers.Dir, c.body, c.frame)
	if errors.Is(err, covers.ErrImage) {
		return "", errImage
	}
	return name, err
}

// dropImage deletes an image file nothing uses any more; a failure only
// leaves a stray file behind.
func (s *server) dropImage(name string) {
	if name == "" {
		return
	}
	if err := s.Covers.Remove(name); err != nil {
		s.Log.Error("removing an image", "file", name, "err", err)
	}
}

func (s *server) photo(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if s.Covers == nil || !covers.FileName.MatchString(name) {
		s.notFound(w, r)
		return
	}
	ok, err := s.store.PhotoVisible(r.Context(), userID(r), name)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !ok {
		s.notFound(w, r)
		return
	}
	s.Covers.ServeHTTP(w, r)
}

// cover serves a cover the user may see; any other name is not found, so
// covers can't be walked to learn what other users have.
func (s *server) cover(w http.ResponseWriter, r *http.Request) {
	if s.Covers == nil {
		s.notFound(w, r)
		return
	}
	ok, err := s.store.CoverVisible(r.Context(), userID(r), covers.CoverOf(r.PathValue("name")))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !ok {
		s.notFound(w, r)
		return
	}
	s.Covers.ServeHTTP(w, r)
}
