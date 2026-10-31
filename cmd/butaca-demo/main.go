// Command butaca-demo seeds a database with invented sample data
// (internal/demo) and, for trying it in a browser, runs a proxy that adds
// the identity header Tailscale Serve adds in production.
//
//	butaca-demo -db FILE [-login L]          add the sample library to L's,
//	                                         with stand-in covers in covers/ beside FILE
//	butaca-demo -proxy ADDR -to ADDR [-login L]  serve ADDR, forwarding to the app as L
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
)

func main() {
	dbPath := flag.String("db", "", "database to seed (created and migrated if missing)")
	login := flag.String("login", "demo@example.com", "login whose library gets the sample data, or that the proxy signs in as")
	proxy := flag.String("proxy", "", "address to serve the header-adding proxy on, e.g. 127.0.0.1:8080")
	to := flag.String("to", "", "with -proxy: the app's address, e.g. 127.0.0.1:8081")
	flag.Parse()
	var err error
	switch {
	case *dbPath != "" && *proxy == "":
		err = seed(context.Background(), *dbPath, *login)
	case *proxy != "" && *to != "" && *dbPath == "":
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

func seed(ctx context.Context, path, login string) error {
	d, err := db.Open(ctx, path)
	if err != nil {
		return err
	}
	defer d.Close()
	if _, err := db.Migrate(ctx, d, db.Migrations); err != nil {
		return err
	}
	s := &store.Store{DB: d}
	u, err := s.EnsureUser(ctx, login, "Demo")
	if err != nil {
		return err
	}
	var n int
	if err := d.QueryRowContext(ctx, `SELECT count(*) FROM library_entries WHERE user_id = ?`, u.ID).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return errors.New(login + " already has a library here; seed an empty database")
	}
	// The app keeps covers in covers/ inside its data folder, beside the database.
	if err := demo.Seed(ctx, s, u.ID, time.Now(), filepath.Join(filepath.Dir(path), "covers")); err != nil {
		return err
	}
	fmt.Println("seeded", path, "for", login)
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
