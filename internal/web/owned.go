package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"

	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
)

// ownedPicker is the form that says where the user owns a game: Stores,
// those the item page shows, and every service as a choice, the owned
// ones first.
type ownedPicker struct {
	Stores   []string
	Choices  []ownedChoice
	Platform string // the physical copy's console
	// Platforms are the user's, to pick from.
	Platforms []string
	Was       string // the form as filled, for wasField
}

// ownedChoice is a service to tick. Locked: its store says it's owned.
type ownedChoice struct {
	Service    string
	On, Locked bool
}

func ownedPickerOf(owned []store.Owned, platforms []string) *ownedPicker {
	d := &ownedPicker{Stores: store.Stores(owned), Platforms: platforms}
	was := url.Values{}
	for _, o := range owned {
		d.Choices = append(d.Choices, ownedChoice{Service: o.Service, On: true, Locked: o.Synced})
		if !o.Synced {
			was.Add("store", o.Service)
		}
		if o.Service == store.ServicePhysical {
			d.Platform = o.Platform
		}
	}
	was.Set("platform", d.Platform)
	d.Was = filled(was).Get(wasField)
	for _, v := range store.Services {
		if !slices.Contains(d.Stores, v) {
			d.Choices = append(d.Choices, ownedChoice{Service: v})
		}
	}
	return d
}

// sent is the picker as a refused form left it.
func (d ownedPicker) sent(f url.Values) *ownedPicker {
	d.Choices = slices.Clone(d.Choices)
	for i, c := range d.Choices {
		d.Choices[i].On = c.Locked || slices.Contains(f["store"], c.Service)
	}
	for _, v := range f["store"] {
		if !slices.Contains(store.Services, v) {
			d.Choices = append(d.Choices, ownedChoice{Service: v, On: true})
		}
	}
	d.Platform = f.Get("platform")
	if f.Has(wasField) {
		d.Was = f.Get(wasField)
	}
	return &d
}

// ownedEdit is what the form sent changes: the stores ticked and unticked
// since it was filled, so one changed elsewhere meanwhile stays.
func ownedEdit(f url.Values) store.OwnedEdit {
	was := filledWith(f)
	without := func(a, b []string) []string {
		return slices.DeleteFunc(slices.Clone(a), func(v string) bool { return slices.Contains(b, v) })
	}
	edit := store.OwnedEdit{Add: without(f["store"], was["store"]), Remove: without(was["store"], f["store"])}
	if platform := f.Get("platform"); f.Has("platform") && platform != was.Get("platform") {
		edit.Platform = &platform
	}
	return edit
}

func (s *server) entryOwned(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	t, err := s.undoToast(r, id, "toast.owned", func(ctx context.Context) error {
		return s.store.SetOwned(ctx, userID(r), id, ownedEdit(r.PostForm))
	})
	if err != nil {
		s.entryFormError(w, r, id, "owned", err)
		return
	}
	if t.From != 0 {
		s.setToast(w, t)
	}
	redirect(w, r, s.entryURL(id))
}

// startsOn is where starting a game is unless the user says otherwise:
// Steam when it's in their library there, else the one store they own it
// on. The zero Owned for none, or several.
func startsOn(owned []store.Owned) store.Owned {
	for _, o := range owned {
		if o.Synced {
			return o
		}
	}
	if len(owned) == 1 {
		return owned[0]
	}
	return store.Owned{}
}

// nowOwned is the toast (its message and title) of a playthrough just
// added on a service the game wasn't owned on, "" when nothing needs
// saying. Other has no name to say.
func nowOwned(p *i18n.Printer, before []store.Owned, service string, start bool) (msg, title string) {
	if service == "" || service == "other" || slices.Contains(store.Stores(before), service) {
		return "", ""
	}
	msg = "toast.logged_owned"
	if start {
		msg = "toast.started_owned"
	}
	if service == store.ServicePhysical {
		return msg + "_physical", ""
	}
	return msg, serviceName(p, service)
}

// ownedLabel says which services a filter wants a game owned on, any of
// them: by name while they fit a chip, else how many.
func ownedLabel(p *i18n.Printer, on []string) string {
	var stores []string
	for _, v := range store.Services {
		if slices.Contains(on, v) {
			stores = append(stores, serviceName(p, v))
		}
	}
	none := slices.Contains(on, store.None)
	switch n := len(stores); {
	case n == 0:
		return p.T("library.owned_none")
	case n > 2 && none:
		return p.T("library.owned_many_or_none", n)
	case n > 2:
		return p.T("library.owned_many", n)
	case n == 2 && none:
		return p.T("library.owned_or_none", p.T("list.or", stores[0], stores[1]))
	case none:
		return p.T("library.owned_or_none", stores[0])
	case n == 2:
		return p.T("library.owned_on", p.T("list.or", stores[0], stores[1]))
	}
	return p.T("library.owned_on", stores[0])
}
