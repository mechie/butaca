// Command butaca-demo seeds a database with invented sample data
// (internal/demo) and, for trying it in a browser, runs a proxy that adds
// the identity header Tailscale Serve adds in production.
//
//	butaca-demo -db FILE [-login L] [-long]  add the sample library to L's,
//	                                         with stand-in covers in covers/ beside FILE;
//	                                         -long makes every name, title and note long
//	butaca-demo -db FILE -imported JSON [-login L]  add only the works in JSON (a list
//	                                         of storetest.ImportedWork) to L's library,
//	                                         as the Keep import left its history
//	butaca-demo -proxy ADDR -to ADDR [-login L]  serve ADDR, forwarding to the app as L
//	butaca-demo -site DIR [-src site]        write the demo site's files to DIR
//	                                         (all but the wasm build; see make site)
//
// It is for local use only: the proxy lets anyone who reaches ADDR in as L.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/demo"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/store/storetest"
)

func main() {
	dbPath := flag.String("db", "", "database to seed (created and migrated if missing)")
	login := flag.String("login", "demo@example.com", "login whose library gets the sample data, or that the proxy signs in as")
	proxy := flag.String("proxy", "", "address to serve the header-adding proxy on, e.g. 127.0.0.1:8080")
	to := flag.String("to", "", "with -proxy: the app's address, e.g. 127.0.0.1:8081")
	imported := flag.String("imported", "", "with -db: a JSON file of imported works to add instead of the sample library")
	long := flag.Bool("long", false, "with -db: make every name, title and note in the sample library long")
	siteDir := flag.String("site", "", "folder to write the demo site's files to")
	src := flag.String("src", "site", "with -site: the folder with sw.js and index.html")
	flag.Parse()
	var err error
	switch {
	case *dbPath != "" && *proxy == "" && *siteDir == "" && !(*long && *imported != ""):
		err = seed(context.Background(), *dbPath, *login, *imported, *long)
	case *siteDir != "" && *dbPath == "" && *proxy == "" && *imported == "" && !*long:
		err = buildSite(context.Background(), *siteDir, *src)
	case *proxy != "" && *to != "" && *dbPath == "" && *siteDir == "" && *imported == "" && !*long:
		err = serveProxy(*proxy, *to, *login)
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "butaca-demo:", err)
		os.Exit(1)
	}
}

func seed(ctx context.Context, path, login, imported string, long bool) error {
	d, err := db.Open(ctx, path)
	if err != nil {
		return err
	}
	defer d.Close()
	if _, err := db.Migrate(ctx, d, db.Migrations); err != nil {
		return err
	}
	s := &store.Store{DB: d}
	u, err := (&store.Shared{DB: d}).EnsureUser(ctx, login, "Demo")
	if err != nil {
		return err
	}
	if imported != "" {
		return addImported(ctx, s, u.ID, imported)
	}
	var n int
	if err := d.QueryRowContext(ctx, `SELECT count(*) FROM library_entries WHERE user_id = ?`, u.ID).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return errors.New(login + " already has a library here; seed an empty database")
	}
	if long {
		if err := demo.Fresh(ctx, d, u.ID); err != nil {
			return fmt.Errorf("-long rewrites every row: %w", err)
		}
	}
	// The app keeps covers in covers/ inside its data folder, beside the database.
	if err := demo.Seed(ctx, s, u.ID, time.Now(), filepath.Join(filepath.Dir(path), "covers")); err != nil {
		return err
	}
	if long {
		if err := demo.Lengthen(ctx, d, u.ID); err != nil {
			return fmt.Errorf("-long rewrites every row: %w", err)
		}
	}
	fmt.Println("seeded", path, "for", login)
	return nil
}

func addImported(ctx context.Context, s *store.Store, userID int64, file string) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	n, err := storetest.AddJSON(ctx, s, userID, b)
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	fmt.Println("added", n, "imported works")
	return nil
}

func serveProxy(addr, to, login string) error {
	if _, _, err := net.SplitHostPort(to); err != nil {
		return fmt.Errorf("-to: %w", err)
	}
	target := &url.URL{Scheme: "http", Host: to}
	srv := &http.Server{
		Addr:              addr,
		ReadHeaderTimeout: 10 * time.Second,
		Handler: &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Host = r.In.Host
			r.Out.Header.Set("Tailscale-User-Login", login)
			r.Out.Header.Set("Tailscale-User-Name", "Demo")
		}},
	}
	fmt.Printf("open http://%s (signed in as %s)\n", addr, login)
	return srv.ListenAndServe()
}
