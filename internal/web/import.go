package web

import (
	"errors"
	"io"
	"net/http"

	"github.com/mechie/butaca/internal/export"
	"github.com/mechie/butaca/internal/i18n"
)

// importPath is the page that imports an export. Its form alone takes a
// file as large as an export can be (parseForm).
const importPath = "/import"

type importData struct {
	Empty bool // the library holds nothing, so the form shows
}

// importPage shows the import form, or for a library that isn't empty,
// why there's none.
func (s *server) importPage(w http.ResponseWriter, r *http.Request) {
	empty, err := export.Empty(r.Context(), s.DB, userID(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "import", "home", "import.title", importData{Empty: empty})
}

// importSave imports the export sent into the user's empty library,
// queues the matching it left pending and goes Home, whose toast says
// what came in. A file it refuses comes back with why.
func (s *server) importSave(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	data, err := importFile(r)
	var rep export.Report
	if err == nil {
		rep, err = export.Import(ctx, s.DB, u, data, s.IDs, false)
	}
	var refused *export.Error
	if errors.As(err, &refused) {
		s.importRefused(w, r, refused)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if s.Matcher != nil {
		pending, err := s.store.PendingMatches(ctx, u)
		if err == nil {
			err = s.Matcher.QueueMatches(ctx, u, pending)
		}
		if err != nil {
			// Imported all the same: Match imported titles in Review queues them.
			s.Log.Error("queueing an import's matches", "err", err)
		}
	}
	p := reqCtx(ctx).printer
	s.setToast(w, toast{Msg: "toast.imported", Title: importCounts(p, rep)})
	seeOther(w, r, "/")
}

// importFile reads the export sent in the form's file field.
func importFile(r *http.Request) (*export.Data, error) {
	if r.MultipartForm == nil || len(r.MultipartForm.File["file"]) == 0 {
		return nil, &export.Error{Code: "no_file"}
	}
	f, err := r.MultipartForm.File["file"][0].Open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, export.MaxSize+1))
	if err != nil {
		return nil, err
	}
	if len(b) > export.MaxSize {
		return nil, &export.Error{Code: export.CodeTooLarge}
	}
	return export.Read(b)
}

// importRefused shows the page again with why the file was refused (a
// row the schema refused by its table and row).
func (s *server) importRefused(w http.ResponseWriter, r *http.Request, e *export.Error) {
	empty, err := export.Empty(r.Context(), s.DB, userID(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if e.Code == export.CodeInvalid {
		// The schema's own words are English: the log keeps them.
		s.Log.Info("import refused", "detail", e.Detail)
	}
	msg := refusedMessage(reqCtx(r.Context()).printer, e)
	s.renderPage(w, r, http.StatusUnprocessableEntity, "import",
		&page{Nav: "home", Title: "import.title", Data: importData{Empty: empty}, Error: msg, Field: "file"})
}

// refusedMessage says why an export was refused, in the user's language.
func refusedMessage(p *i18n.Printer, e *export.Error) string {
	switch {
	case e.Code != export.CodeInvalid:
		return p.T("import.error." + e.Code)
	case e.Row > 0:
		return p.T("import.error.invalid", e.Table, e.Row)
	default:
		return p.T("import.error.invalid_table", e.Table)
	}
}

// importCounts says what an import brought in: its titles, and the
// people and tags when there are any.
func importCounts(p *i18n.Printer, rep export.Report) string {
	parts := []string{p.N("import.n_titles", rep.Entries())}
	if n := rep.Rows["people"]; n > 0 {
		parts = append(parts, p.N("import.n_people", n))
	}
	if n := rep.Rows["tags"]; n > 0 {
		parts = append(parts, p.N("import.n_tags", n))
	}
	return andList(p, parts)
}
