// Minimal "serve" stand-in for measuring binary size and idle RSS per driver.
// Builds with ncruces by default; -tags modernc for the other driver.
package main

import (
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"os"
)

func main() {
	db, err := sql.Open(driverName, "file:"+os.Args[1]+"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		log.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS works(id INTEGER PRIMARY KEY, title TEXT) STRICT; INSERT INTO works(title) VALUES ('Dune')`); err != nil {
		log.Fatal(err)
	}
	http.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM works`).Scan(&n); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		fmt.Fprintln(w, "ok", n)
	})
	log.Fatal(http.ListenAndServe(os.Args[2], nil))
}
