package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/mcp"
)

const mcpUsage = `usage: butaca mcp [-db FILE] [-login LOGIN] [-timeout D]

Serves the library to an MCP client (Claude Code, Claude Desktop) over
stdin and stdout, read-only: the same connection as butaca sql, which
cannot write, attach other files or change settings. Run by the client,
e.g. docker exec -i butaca butaca mcp. LOGIN picks the user whose library
the tools read; without it, the database must have exactly one user.
`

func mcpCmd(ctx context.Context, cfg config, log *slog.Logger, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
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
