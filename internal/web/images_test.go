package web

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db/dbtest"
)

// upload posts a multipart form, with file (if any) as its image.
func (c *client) upload(path string, fields map[string]string, file []byte) *httptest.ResponseRecorder {
	c.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	if file != nil {
		fw, err := mw.CreateFormFile("image", "picked.jpg")
		if err != nil {
			c.t.Fatal(err)
		}
		fw.Write(file)
	}
	mw.Close()
	r := httptest.NewRequest(http.MethodPost, "https://butaca.example.ts.net"+path, &body)
	r.Header.Set(loginHeader, c.login)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	return w
}

// A new image comes whole with its framing, and wins over removing the
// one there is.
func TestImageForm(t *testing.T) {
	t.Parallel()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	mw.WriteField("image_remove", "1")
	mw.WriteField("image_frame", "0.25 0 0.5 1")
	fw, err := mw.CreateFormFile("image", "picked.jpg")
	if err != nil {
		t.Fatal(err)
	}
	image := bytes.Repeat([]byte("tide"), 2<<20) // large enough to go to disk
	fw.Write(image)
	mw.Close()
	r := httptest.NewRequest(http.MethodPost, "/", &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	if err := parseForm(httptest.NewRecorder(), r); err != nil {
		t.Fatal(err)
	}
	defer r.MultipartForm.RemoveAll()
	c, err := imageForm(r)
	if err != nil || !bytes.Equal(c.body, image) || c.remove || c.frame == nil || *c.frame != (covers.Frame{X: 0.25, W: 0.5, H: 1}) {
		t.Errorf("%d bytes of %d, frame %+v, remove %t, %v", len(c.body), len(image), c.frame, c.remove, err)
	}
}

func TestImageFormSize(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	for size, refused := range map[int64]bool{0: false, maxUpload: false, maxUpload + 1: true} {
		r.MultipartForm = &multipart.Form{File: map[string][]*multipart.FileHeader{"image": {{Size: size}}}}
		if _, err := imageForm(r); errors.Is(err, errImage) != refused {
			t.Errorf("%d bytes: %v", size, err)
		}
	}
}

func testJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.RGBA{90, 60, 160, 255}}, image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func newImagesClient(t *testing.T) (*client, *client, string) {
	dir := t.TempDir()
	a := newApp(t, dbtest.Migrated(t), withCovers(dir))
	return a, a.as(robin), dir
}

var imageSrc = regexp.MustCompile(`src="/(covers|photos)/([a-z2-7]{26}\.jpg)"`)

func TestCustomCover(t *testing.T) {
	t.Parallel()
	alex, robin, dir := newImagesClient(t)
	entry := alex.post("/add", form("type", "live_event", "title", "Moonlight Fair", "then", "none"))
	page := alex.get(entry + "/edit")
	contains(t, "edit form", page, `enctype="multipart/form-data"`, `data-image-field="poster"`, `aria-label="Add cover"`, `name="image"`)

	fields := map[string]string{"title": "Moonlight Fair", "type": "live_event", "image_frame": "0.25 0 0.5 1"}
	if w := alex.upload(entry+"/edit", fields, testJPEG(t, 900, 600)); w.Code != http.StatusSeeOther {
		t.Fatalf("upload: %d %s", w.Code, w.Body.String())
	}
	m := imageSrc.FindStringSubmatch(alex.get(entry))
	if m == nil || m[1] != "covers" {
		t.Fatal("no cover on the entry page")
	}
	first := m[2]
	if _, err := os.Stat(filepath.Join(dir, covers.Thumb(first))); err != nil {
		t.Errorf("no thumbnail: %v", err)
	}
	contains(t, "edit form with a cover", alex.get(entry+"/edit"), `aria-label="Change cover"`, "Replace", `name="image_remove"`)
	if w := robin.req(http.MethodGet, "/covers/"+first, nil); w.Code != http.StatusNotFound {
		t.Errorf("another user's cover: %d", w.Code)
	}

	// Replacing it deletes the old file.
	alex.upload(entry+"/edit", fields, testJPEG(t, 400, 600))
	second := imageSrc.FindStringSubmatch(alex.get(entry))[2]
	if _, err := os.Stat(filepath.Join(dir, first)); second == first || !os.IsNotExist(err) {
		t.Errorf("old cover %s still there (%v), new %s", first, err, second)
	}

	// Not an image: the field says so and nothing changes.
	w := alex.upload(entry+"/edit", map[string]string{"title": "Renamed", "type": "live_event"}, []byte("not a picture"))
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "can&#39;t use that file") ||
		!strings.Contains(w.Body.String(), "image-field poster invalid") {
		t.Errorf("bad file: %d", w.Code)
	}
	contains(t, "unchanged", alex.get(entry), "Moonlight Fair", second)

	// Saving without a file keeps it; removing takes it away.
	alex.upload(entry+"/edit", map[string]string{"title": "Moonlight Fair", "type": "live_event"}, nil)
	contains(t, "kept", alex.get(entry), second)
	alex.upload(entry+"/edit", map[string]string{"title": "Moonlight Fair", "type": "live_event", "image_remove": "1"}, nil)
	if imageSrc.MatchString(alex.get(entry)) {
		t.Error("cover still shown after Remove")
	}
	if _, err := os.Stat(filepath.Join(dir, second)); !os.IsNotExist(err) {
		t.Errorf("removed cover's file: %v", err)
	}

	// Nobody else can change it.
	if w := robin.upload(entry+"/edit", fields, testJPEG(t, 400, 600)); w.Code != http.StatusNotFound {
		t.Errorf("another user's entry: %d", w.Code)
	}
}

func TestPersonPhoto(t *testing.T) {
	t.Parallel()
	alex, robin, dir := newImagesClient(t)
	person := alex.post("/people", form("name", "Jo"))
	page := alex.get(person + "?edit=1")
	contains(t, "edit form", page, `enctype="multipart/form-data"`, `data-image-field="circle"`, `aria-label="Add photo"`)

	fields := map[string]string{"name": "Jo", "image_frame": "0.5 0 0.5 1"}
	if w := alex.upload(person+"/edit", fields, testJPEG(t, 900, 600)); w.Code != http.StatusSeeOther {
		t.Fatalf("upload: %d %s", w.Code, w.Body.String())
	}
	m := imageSrc.FindStringSubmatch(alex.get("/people"))
	if m == nil || m[1] != "photos" {
		t.Fatal("no photo on the people page")
	}
	f, err := os.Open(filepath.Join(dir, m[2]))
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := image.DecodeConfig(f)
	f.Close()
	if err != nil || cfg.Width != cfg.Height {
		t.Errorf("photo %dx%d %v", cfg.Width, cfg.Height, err)
	}
	if w := alex.req(http.MethodGet, "/photos/"+m[2], nil); w.Code != http.StatusOK {
		t.Errorf("own photo: %d", w.Code)
	}
	if w := robin.req(http.MethodGet, "/photos/"+m[2], nil); w.Code != http.StatusNotFound {
		t.Errorf("another user's photo: %d", w.Code)
	}
	if w := alex.req(http.MethodGet, "/covers/"+m[2], nil); w.Code != http.StatusNotFound {
		t.Errorf("a photo as a cover: %d", w.Code)
	}
	alex.upload(person+"/edit", map[string]string{"name": "Jo", "image_remove": "1"}, nil)
	if imageSrc.MatchString(alex.get("/people")) {
		t.Error("photo still shown after Remove")
	}
}
