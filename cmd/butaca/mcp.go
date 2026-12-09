package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/mcp"
	"github.com/mechie/butaca/internal/oauth"
)

const mcpUsage = `usage: butaca mcp [-db FILE] [-login LOGIN] [-timeout D]
       butaca mcp grants [-db FILE] [-all]
       butaca mcp revoke [-db FILE] ID

Serves the library to an MCP client on this machine (a CLI agent) over
stdin and stdout, read-only: the same connection as butaca sql, which
cannot write, attach other files or change settings. Run by the client,
e.g. docker exec -i butaca butaca mcp. LOGIN picks the user whose library
the tools read; without it, the database must have exactly one user.

grants lists the remote MCP connections and tokens (grants) of every user,
live ones only unless -all; revoke ends one at once (its tokens stop
working on their next use). Users see and revoke their own in Settings.
`

func mcpCmd(ctx context.Context, cfg config, log *slog.Logger, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) > 0 && (args[0] == "grants" || args[0] == "revoke") {
		return mcpGrantsCmd(ctx, cfg, args[0], args[1:], stdout, stderr)
	}
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(fs.Output(), mcpUsage) }
	path := fs.String("db", cfg.dbPath(), "database file")
	login := fs.String("login", "", "the user's login (users.auth_subject)")
	timeout := fs.Duration("timeout", 10*time.Second, "give up on a tool call after this long")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return flag.ErrHelp
	}

	d, err := db.OpenReadOnly(ctx, *path)
	if err != nil {
		return err
	}
	defer d.Close()
	user, err := mcp.FindUser(ctx, d, *login)
	if err != nil {
		return err
	}
	srv := (&mcp.Library{DB: d, User: user}).NewServer(version)
	srv.Timeout = *timeout
	srv.Log = log
	log.Info("mcp serving", "user_id", user.ID)
	return srv.Serve(ctx, stdin, stdout)
}

// mcpGrantsCmd is the operator's view of remote MCP grants: butaca mcp
// grants and butaca mcp revoke.
func mcpGrantsCmd(ctx context.Context, cfg config, cmd string, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("mcp "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(fs.Output(), mcpUsage) }
	path := fs.String("db", cfg.dbPath(), "database file")
	all := fs.Bool("all", false, "grants: also list ended grants")
	if err := fs.Parse(args); err != nil {
		return err
	}
	wantArgs := 0
	if cmd == "revoke" {
		wantArgs = 1
	}
	if fs.NArg() != wantArgs {
		fs.Usage()
		return flag.ErrHelp
	}
	d, err := openExisting(ctx, *path)
	if err != nil {
		return err
	}
	defer d.Close()
	now := time.Now()
	if cmd == "revoke" {
		id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
		if err != nil {
			return fmt.Errorf("revoke: %q is not a grant ID", fs.Arg(0))
		}
		if err := oauth.RevokeAnyGrant(ctx, d, id, now); errors.Is(err, oauth.ErrNotFound) {
			return fmt.Errorf("revoke: no grant %d, or it was already revoked", id)
		} else if err != nil {
			return err
		}
		fmt.Fprintln(stdout, "revoked grant", id)
		return nil
	}
	grants, err := oauth.AllGrants(ctx, d, now)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tLOGIN\tCLIENT\tSTATE\tMADE\tLAST SEEN\tEXPIRES")
	for _, g := range grants {
		if !*all && g.State != "active" {
			continue
		}
		state := g.State
		if g.RevokedBy != "" {
			state += " (" + g.RevokedBy + ")"
		}
		client, seen, expires := g.Name, "never", "never"
		if g.Token() {
			client = "token " + g.Name + " (…" + g.TokenTail + ")"
		}
		if !g.UsedAt.IsZero() {
			seen = g.UsedAt.Format(time.DateTime)
		}
		if g.Ends() {
			expires = g.ExpiresAt.Format(time.DateTime)
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\n", g.ID, g.Login, client, state,
			g.CreatedAt.Format(time.DateTime), seen, expires)
	}
	return tw.Flush()
}
