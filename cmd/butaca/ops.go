package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/jobs"
)

// migrateWithSnapshot applies pending migrations, first taking a snapshot
// unless the database is new. If the snapshot fails, nothing is migrated. If
// no migration applies, the snapshot goes: the database is as it was, and a
// container that starts over and over would leave one each time.
func migrateWithSnapshot(ctx context.Context, cfg config, d *sql.DB, log *slog.Logger) ([]db.Migration, error) {
	pending, err := db.Pending(ctx, d, db.Migrations)
	if err != nil || len(pending) == 0 {
		return nil, err
	}
	current, err := db.SchemaVersion(ctx, d)
	if err != nil {
		return nil, err
	}
	var before string
	if current > 0 {
		before, err = db.SnapshotBeforeUpdate(ctx, d, cfg.BackupDir, time.Now())
		if err != nil {
			return nil, fmt.Errorf("snapshot before migrating: %w", err)
		}
		log.Info("snapshot before migrating", "path", before)
	}
	applied, err := db.Migrate(ctx, d, db.Migrations)
	for _, m := range applied {
		log.Info("migration applied", "name", m.Name)
	}
	if len(applied) == 0 && before != "" { // it failed, or another process did it first
		if err := os.Remove(before); err != nil {
			log.Warn("removing the snapshot of a migration that did nothing", "err", err)
		}
	}
	return applied, err
}

func migrate(ctx context.Context, cfg config, log *slog.Logger, stdout io.Writer) error {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return err
	}
	if err := db.MovedAside(cfg.dbPath()); err != nil {
		return err
	}
	d, err := db.Open(ctx, cfg.dbPath())
	if err != nil {
		return err
	}
	defer d.Close()
	applied, err := migrateWithSnapshot(ctx, cfg, d, log)
	for _, m := range applied {
		fmt.Fprintln(stdout, "applied", m.Name)
	}
	if err == nil && len(applied) == 0 {
		fmt.Fprintln(stdout, "up to date")
	}
	return err
}

func snapshot(ctx context.Context, cfg config, stdout io.Writer) error {
	// A snapshot of nothing is a mistake (wrong BUTACA_DATA_DIR), not a
	// backup.
	d, err := openExisting(ctx, cfg.dbPath())
	if err != nil {
		return err
	}
	defer d.Close()
	now := time.Now()
	path, err := db.Snapshot(ctx, d, cfg.BackupDir, now)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, path)
	removed, err := db.Prune(cfg.BackupDir, db.DefaultRetention, now)
	for _, p := range removed {
		fmt.Fprintln(stdout, "pruned", p)
	}
	return err
}

// openExisting opens the database at path, which db.Open would create if
// it were missing.
func openExisting(ctx context.Context, path string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil { // #nosec G703 -- the operator's own flag or config
		return nil, err
	}
	return db.Open(ctx, path)
}

func restore(ctx context.Context, cfg config, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), `usage: butaca restore [-force] SNAPSHOT

Verifies SNAPSHOT (a path, or a file name in the backup folder) and makes it
the live database. The current database and its companion files are moved
into a replaced-<time> folder in the data folder, not deleted. Remote MCP
sign-in codes in SNAPSHOT expire at once, and Epic Games and itch.io need
connecting again. Stop the app first: it refuses while the database is in
use, or too damaged to tell, unless given -force.
`)
	}
	force := fs.Bool("force", false, "restore without checking that the database isn't in use")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return flag.ErrHelp
	}
	snap := fs.Arg(0)
	if !strings.ContainsRune(snap, filepath.Separator) {
		snap = filepath.Join(cfg.BackupDir, snap)
	}
	aside, err := db.Restore(ctx, snap, cfg.dbPath(), *force, time.Now())
	if aside != "" {
		fmt.Fprintln(stdout, "previous database moved to", aside)
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, "restored", snap, "to", cfg.dbPath())
	// Covers aren't in the snapshot; bring back the backed-up ones.
	copied, err := jobs.RestoreCovers(ctx, snap, filepath.Join(cfg.BackupDir, "covers"), cfg.coversDir())
	if copied > 0 {
		fmt.Fprintln(stdout, "restored", copied, "covers")
	}
	if err != nil {
		return fmt.Errorf("restoring covers: %w", err)
	}
	return nil
}

func healthcheck(ctx context.Context, cfg config) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	client := &http.Client{Transport: &http.Transport{}} // which takes no proxy from the environment
	var host string
	if path, ok := strings.CutPrefix(cfg.Addr, "unix:"); ok {
		client = &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return new(net.Dialer).DialContext(ctx, "unix", path)
			},
		}}
		host = "butaca"
	} else {
		var port string
		host, port, _ = net.SplitHostPort(cfg.Addr)
		// Every address is IPv4 too, and [::] works where there is no ::1.
		if host == "" || net.ParseIP(host).IsUnspecified() {
			host = "127.0.0.1"
		}
		host = net.JoinHostPort(host, port)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+host+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// The body names the failing checks; Docker keeps it in the
		// container's health log. Why they fail is in the app's log.
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("healthz: %s: %s (the app's log says why)", resp.Status, strings.TrimSpace(string(body)))
	}
	return nil
}
