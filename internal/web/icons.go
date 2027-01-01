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
	"copy":        "M9 9h10v10H9zM5 15V5h10",
	"backlog":     "M9 6h11M9 12h11M9 18h11M4.5 6h.01M4.5 12h.01M4.5 18h.01",
	"stats":       "M5 20V11M11 20V5M17 20v-6M3 20h18",
	"search":      "M17.5 11a6.5 6.5 0 1 1-13 0 6.5 6.5 0 0 1 13 0zM20 20l-4.2-4.2",
	"link":        "M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71",
	"more":        "M5 12h.01M12 12h.01M19 12h.01",
	"back":        "M15 5l-7 7 7 7",
	"chevron":     "M9 5l7 7-7 7",
	"play":        "M9 6.5v11l8.5-5.5z",                  // filled (app.css)
	"pause":       "M7.5 6.5h2v11h-2zM14.5 6.5h2v11h-2z", // filled (app.css)
	"down":        "M6 9l6 6 6-6",
	"check":       "M5 12.5l4.5 4.5L19 7",
	"lock":        "M7 11V8a5 5 0 0 1 10 0v3M5.5 11h13v9h-13z",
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
	"health":      "M3 12h4l3-7 4 14 3-7h4",
	"trash":       "M5 7h14M10 7V4h4v3M7 7l1 13h8l1-13",
	"settings":    "M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6zM19.4 15a1.6 1.6 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.6 1.6 0 0 0-2.7 1.1V21a2 2 0 1 1-4 0v-.1a1.6 1.6 0 0 0-2.7-1.1l-.1.1a2 2 0 1 1-2.8-2.8l.1-.1a1.6 1.6 0 0 0-1.1-2.7H3a2 2 0 1 1 0-4h.1a1.6 1.6 0 0 0 1.1-2.7l-.1-.1a2 2 0 1 1 2.8-2.8l.1.1a1.6 1.6 0 0 0 2.7-1.1V3a2 2 0 1 1 4 0v.1a1.6 1.6 0 0 0 2.7 1.1l.1-.1a2 2 0 1 1 2.8 2.8l-.1.1a1.6 1.6 0 0 0 1.1 2.7H21a2 2 0 1 1 0 4h-.1a1.6 1.6 0 0 0-1.5 1.3z",
	"clock":       "M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0zM12 7v5l3 2",
	"star":        "M12 3.5l2.6 5.3 5.9.9-4.3 4.1 1 5.8-5.2-2.7-5.2 2.7 1-5.8-4.3-4.1 5.9-.9z",
	"filter":      "M4 6h16M7 12h10M10 18h4",
	"sort":        "M7 4v16M3 16l4 4 4-4M17 20V4M13 8l4-4 4 4",
	"shuffle":     "M3 7h3.500c4.500 0 6 10 10.500 10H21M3 17h3.500c1.800 0 3-1.600 4.100-3.500M13.400 10.500C14.500 8.600 15.700 7 17.500 7H21M18 4l3 3-3 3M18 14l3 3-3 3",
	"import":      "M12 4v11M7 10l5 5 5-5M5 20h14",
	"share":       "M7.5 12l9-6.5M7.5 12l9 6.5M9.400 12a1.900 1.900 0 1 1-3.800 0 1.900 1.900 0 0 1 3.800 0zM18.400 5.500a1.900 1.900 0 1 1-3.800 0 1.900 1.900 0 0 1 3.800 0zM18.400 18.500a1.900 1.900 0 1 1-3.800 0 1.900 1.900 0 0 1 3.800 0z", // filled dots (app.css)
	"external":    "M14 4h6v6M20 4l-9 9M18 14v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1h5",

	"type-movie":      "M5 5h14a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7a2 2 0 0 1 2-2zM7.5 5v14M16.5 5v14M3 9.7h4.5M3 14.3h4.5M16.5 9.7H21M16.5 14.3H21",
	"type-show":       "M5 7h14a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V9a2 2 0 0 1 2-2zM8 3l4 4 4-4M9 22h6",
	"type-book":       "M12 6.5C10 5 7 4.500 4 5v13c3-.5 6 0 8 1.500 2-1.500 5-2 8-1.500V5c-3-.5-6 0-8 1.500zM12 6.500v13",
	"type-comic":      "M6 3h12a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2zM4 10.500h16M10.500 3v7.500M15.500 10.500l-3 10.500",
	"type-game":       "M7.500 7h9a5.500 5.500 0 0 1 0 11h-9a5.500 5.500 0 0 1 0-11zM7 10.500v4M5 12.500h4M15.500 11.300h.01M18 13.700h.01",
	"type-podcast":    "M12 3a3 3 0 0 1 3 3v5a3 3 0 0 1-6 0V6a3 3 0 0 1 3-3zM6 11a6 6 0 0 0 12 0M12 17v4M9 21h6",
	"type-board_game": "M7.500 4h9A3.500 3.500 0 0 1 20 7.500v9a3.500 3.500 0 0 1-3.500 3.500h-9A3.500 3.500 0 0 1 4 16.500v-9A3.500 3.500 0 0 1 7.500 4zM8.600 8.600h.01M12 12h.01M15.400 15.400h.01",
	"type-other":      "M12 8a4 4 0 1 1-8 0 4 4 0 0 1 8 0zM14.500 12.500h4a2 2 0 0 1 2 2v4a2 2 0 0 1-2 2h-4a2 2 0 0 1-2-2v-4a2 2 0 0 1 2-2z",
}

// typeIcon is a work type's glyph, for a title with no cover.
func typeIcon(typ string) (template.HTML, error) {
	name := "type-" + typ
	if typ == "live_event" {
		name = "star"
	} else if _, ok := icons[name]; !ok {
		name = "type-other"
	}
	return icon(name)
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
