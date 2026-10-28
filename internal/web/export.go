package web

import (
	"bytes"
	"mime"
	"net/http"
	"strconv"

	"github.com/mechie/butaca/internal/export"
)

// export downloads the signed-in user's data (see internal/export), as
// JSON or a zip of CSV files. It's built in memory first so a failure
// still gets an error page rather than a truncated file.
func (s *server) export(w http.ResponseWriter, r *http.Request) {
	write, ext, ctype := export.JSON, "json", "application/json"
	switch r.PathValue("format") {
	case "json":
	case "csv":
		write, ext, ctype = export.CSV, "zip", "application/zip"
	default:
		s.notFound(w, r)
		return
	}
	var buf bytes.Buffer
	if err := write(r.Context(), s.DB, userID(r), s.now(), &buf); err != nil {
		s.fail(w, r, err)
		return
	}
	name := "butaca-export-" + s.today(r).Format("2006-01-02") + "." + ext
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	h.Set("Content-Length", strconv.Itoa(buf.Len()))
	h.Set("Cache-Control", "no-store")
	w.Write(buf.Bytes())
}
