package web

import (
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/i18n"
)

func TestServiceTag(t *testing.T) {
	t.Parallel()
	p := i18n.For("en")
	for _, tc := range []struct{ service, name, logo string }{
		{"steam", "Steam", `viewBox="0 0 24 24" aria-hidden="true" focusable="false"><path d="M11.979 0`},
		{"pico", "PICO", `viewBox="1 3.4 33.3 33.3"`},
		{"physical", "Physical copy", `class="service disc"`},
		{"other", "Other", ""},
		{"a<b", "a&lt;b", ""},
	} {
		tag := string(serviceTag(p, tc.service))
		if tc.logo == "" {
			if want := "<span>" + tc.name + "</span>"; tag != want {
				t.Errorf("%s: %s, want %s", tc.service, tag, want)
			}
			continue
		}
		if !strings.Contains(tag, tc.logo) || !strings.Contains(tag, `title="`+tc.name+`"`) || !strings.Contains(tag, `<span class="sr">`+tc.name+`</span>`) {
			t.Errorf("%s: %s", tc.service, tag)
		}
	}
}
