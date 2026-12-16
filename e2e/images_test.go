package e2e

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"github.com/chromedp/chromedp"
)

// picture writes a w×h JPEG to pick in a file input: two colours side
// by side, so a frame shows which part was kept.
func picture(t *testing.T, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.RGBA{106, 79, 176, 255}}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(w/2, 0, w, h), &image.Uniform{color.RGBA{230, 190, 120, 255}}, image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "picked.jpg")
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// shot saves a screenshot to BUTACA_QA_SHOTS/images, when set (make qa).
func (s *session) shot(name string) {
	dir := os.Getenv("BUTACA_QA_SHOTS")
	if dir == "" {
		return
	}
	dir = filepath.Join(dir, "images")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.t.Fatal(err)
	}
	png := step(s, "screenshot "+name, chromedp.CaptureScreenshot())
	if err := os.WriteFile(filepath.Join(dir, name+".png"), png, 0o644); err != nil {
		s.t.Fatal(err)
	}
}

const (
	imageInput = `[data-image-field] input[name=image]`
	framerDone = `[data-hook=frame-done]`
	editSave   = `form[enctype="multipart/form-data"] [data-hook=save]`
)

// A custom title's cover: picked, framed (it isn't 2:3), shown before
// Save; then removed, taken back, and removed for good.
func TestCustomCover(t *testing.T) {
	s := start(t)
	s.addByHand("live_event", "Moonlight Fair", "none", "")
	entry := s.path()
	s.open(entry + "/edit")
	s.shot("cover-empty")
	step(s, "pick a landscape image", chromedp.SetUploadFiles(imageInput, []string{picture(t, 900, 600)}))
	s.reach(`[data-hook=framer] canvas`)
	s.shot("cover-framer")
	s.tap(framerDone)
	if s.count(`[data-image-field] canvas`) != 1 {
		t.Fatal("no preview after framing")
	}
	if s.value(`input[name=image_frame]`) == "" {
		t.Error("no frame sent")
	}
	// What's sent is the copy read at the pick, not the picked file,
	// which a phone may no longer hand over by Save.
	if s.value(imageInput) != "" {
		t.Error("the file input still holds the picked file")
	}
	s.shot("cover-picked")
	s.tapToLoad(editSave)
	if s.count(`header img[src^="/covers/"]`) != 1 {
		t.Fatal("no cover on the entry page")
	}

	s.open(entry + "/edit")
	s.tap(`[data-hook=image-menu] > summary`)
	s.settle()
	s.shot("cover-menu")
	s.tap(`label:has(input[name=image_remove])`)
	if s.count(`[data-image-field].removing`) != 1 {
		t.Error("Remove didn't mark the cover")
	}
	s.shot("cover-removing")
	s.tap(`[data-image-field] button`)
	if s.count(`[data-image-field].removing`) != 0 || s.count(`input[name=image_remove]:checked`) != 0 {
		t.Error("Keep it didn't take Remove back")
	}
	s.tap(`[data-hook=image-menu] > summary`)
	s.tap(`label:has(input[name=image_remove])`)
	s.tapToLoad(editSave)
	if s.count(`header img[src^="/covers/"]`) != 0 {
		t.Error("the cover is still there")
	}
}

// A person's photo is always framed in a circle, then shows wherever
// they do.
func TestPersonPhoto(t *testing.T) {
	s := start(t, seeded)
	s.open("/people")
	s.shot("people")
	// The person whose edit form holds the name Jordan.
	jordan := step(s, "find Jordan", chromedp.Evaluate[string](`(async () => {
		for (const a of document.querySelectorAll('main a[href^="/people/"]')) {
			const page = await (await fetch(a.getAttribute("href") + "?edit=1")).text();
			const name = new DOMParser().parseFromString(butacaPages.createHTML(page), "text/html").querySelector("input[name=name]");
			if (name && name.value === "Jordan") return a.getAttribute("href");
		}
		return "";
	})()`, chromedp.EvalAwaitPromise))
	if jordan == "" {
		t.Fatal("no Jordan on People")
	}
	s.open(jordan + "?edit=1")
	s.shot("photo-empty")
	step(s, "pick a photo", chromedp.SetUploadFiles(imageInput, []string{picture(t, 900, 600)}))
	s.reach(`[data-hook=framer] canvas`)
	s.shot("photo-framer")
	s.tap(framerDone)
	s.shot("photo-picked")
	s.tapToLoad(editSave)
	if s.count(`header img[src^="/photos/"]`) != 1 {
		t.Fatal("no photo in the person's heading")
	}
	s.open("/people")
	if n := s.count(`li img[src^="/photos/"]`); n != 3 {
		t.Errorf("%d photos on People, want Alex's, Riley's and Jordan's", n)
	}
	s.open(jordan + "?edit=1")
	s.shot("photo-set")
}
