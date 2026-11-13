package web

import (
	"fmt"
	"html/template"
)

// icons are the UI's line icons: 24-unit paths drawn with a 2px round
// stroke in the text colour (app.css, svg.icon). An icon is decoration:
// the button or link around it carries the label.
var icons = map[string]string{
	"home":        "M3 10.5 12 3l9 7.5V20a1 1 0 0 1-1 1h-5v-6H9v6H4a1 1 0 0 1-1-1z",
	"library":     "M4 4h4v16H4zM10 4h4v16h-4zM15.5 5.2l3.4-.9 3.1 14.8-3.4.9z",
	"plus":        "M12 5v14M5 12h14",
	"backlog":     "M9 6h11M9 12h11M9 18h11M4.5 6h.01M4.5 12h.01M4.5 18h.01",
	"stats":       "M5 20V11M11 20V5M17 20v-6M3 20h18",
	"search":      "M17.5 11a6.5 6.5 0 1 1-13 0 6.5 6.5 0 0 1 13 0zM20 20l-4.2-4.2",
	"more":        "M5 12h.01M12 12h.01M19 12h.01",
	"back":        "M15 5l-7 7 7 7",
	"chevron":     "M9 5l7 7-7 7",
	"down":        "M6 9l6 6 6-6",
	"check":       "M5 12.5l4.5 4.5L19 7",
	"close":       "M6 6l12 12M18 6 6 18",
	"calendar":    "M4 6h16v14H4zM4 10h16M8 3v4M16 3v4",
	"trophy":      "M8 4h8v5a4 4 0 0 1-8 0zM8 6H5a3 3 0 0 0 3 4M16 6h3a3 3 0 0 1-3 4M12 13v4M8 20h8M10 17h4",
	"pencil":      "M4 20h4L19 9l-4-4L4 16zM14 6l4 4",
	"grip":        "M9 6h.01M15 6h.01M9 12h.01M15 12h.01M9 18h.01M15 18h.01",
	"info":        "M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0zM12 11v5M12 8h.01",
	"bookmark":    "M6 4h12v16l-6-4-6 4z",
	"inbox":       "M4 13h4l2 3h4l2-3h4M5 5h14l1 8v6H4v-6z",
	"people":      "M9 11a3.5 3.5 0 1 0 0-7 3.5 3.5 0 0 0 0 7zM3 20c0-3.3 2.7-6 6-6s6 2.7 6 6M17 11a3 3 0 1 0 0-6M21 20c0-2.6-1.5-4.8-3.7-5.6",
	"collections": "M4 6h16M4 12h16M4 18h10",
	"trash":       "M5 7h14M10 7V4h4v3M7 7l1 13h8l1-13",
	"settings":    "M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6zM19.4 15a1.6 1.6 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.6 1.6 0 0 0-2.7 1.1V21a2 2 0 1 1-4 0v-.1a1.6 1.6 0 0 0-2.7-1.1l-.1.1a2 2 0 1 1-2.8-2.8l.1-.1a1.6 1.6 0 0 0-1.1-2.7H3a2 2 0 1 1 0-4h.1a1.6 1.6 0 0 0 1.1-2.7l-.1-.1a2 2 0 1 1 2.8-2.8l.1.1a1.6 1.6 0 0 0 2.7-1.1V3a2 2 0 1 1 4 0v.1a1.6 1.6 0 0 0 2.7 1.1l.1-.1a2 2 0 1 1 2.8 2.8l-.1.1a1.6 1.6 0 0 0 1.1 2.7H21a2 2 0 1 1 0 4h-.1a1.6 1.6 0 0 0-1.5 1.3z",
	"clock":       "M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0zM12 7v5l3 2",
	"star":        "M12 3.5l2.6 5.3 5.9.9-4.3 4.1 1 5.8-5.2-2.7-5.2 2.7 1-5.8-4.3-4.1 5.9-.9z",
	"filter":      "M4 6h16M7 12h10M10 18h4",
	"sort":        "M7 4v16M3 16l4 4 4-4M17 20V4M13 8l4-4 4 4",
	"external":    "M14 4h6v6M20 4l-9 9M18 14v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1h5",
}

// icon draws one of icons, or fails the page on an unknown name.
func icon(name string) (template.HTML, error) {
	d, ok := icons[name]
	if !ok {
		return "", fmt.Errorf("no icon %q", name)
	}
	// #nosec G203 -- d comes from the constant table above.
	return template.HTML(`<svg class="icon icon-` + name + `" viewBox="0 0 24 24" aria-hidden="true" focusable="false"><path d="` + d + `"/></svg>`), nil
}
