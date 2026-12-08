package web

import (
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
)

func TestListsGrow(t *testing.T) {
	t.Parallel()
	c := newApp(t, dbtest.Migrated(t), func(c *Config) { c.ListBatch = 2 })
	for _, title := range []string{"Ash Garden", "Brine Tower", "Copper Kite"} {
		c.post("/add", form("type", "book", "title", title, "then", "backlog"))
	}
	for _, name := range []string{"Alex Moss", "Bea Lund", "Cai Rook"} {
		c.post("/people", form("name", name))
	}

	lib := c.get("/library?sort=title")
	contains(t, "first batch", lib, "Ash Garden", "Brine Tower", `href="/library?n=4&amp;sort=title" data-grow="2"`, "3 titles")
	lacks(t, "first batch", lib, "Copper Kite")
	rest := c.get("/library?sort=title&n=4&from=2")
	contains(t, "next batch", rest, "Copper Kite")
	lacks(t, "next batch", rest, "Ash Garden", `data-hook="grow"`)
	if all := c.get("/library?sort=title&n=4"); !strings.Contains(all, "Ash Garden") || !strings.Contains(all, "Copper Kite") {
		t.Error("n=4 should show every row")
	}

	people := c.get("/people")
	contains(t, "people", people, "3 people", `href="/people?n=4" data-grow="2"`)
	found := c.get("/people?q=bea")
	contains(t, "search", found, "1 person", "Bea Lund")
	lacks(t, "search", found, "Alex Moss", `data-hook="grow"`)
	none := c.get("/people?q=zz")
	contains(t, "no match", none, "Nothing matches.", "/people/new")
	lacks(t, "no match", none, "No one here yet.")
}
