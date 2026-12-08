// Command butaca is a self-hosted tracker for what you watch, read, play
// and listen to.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	_ "time/tzdata" // TZ works in images without zoneinfo
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "version":
		fmt.Fprintln(stdout, version)
		return 0
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	}
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		fmt.Fprintln(stderr, "butaca:", err)
		return 2
	}
	// The server logs to stdout (the container log); other commands keep
	// stdout for their output.
	logOut := stderr
	if cmd == "serve" {
		logOut = stdout
	}
	log := slog.New(slog.NewJSONHandler(logOut, &slog.HandlerOptions{Level: cfg.LogLevel}))

	switch cmd {
	case "serve":
		err = serve(ctx, cfg, log)
	case "migrate":
		err = migrate(ctx, cfg, log, stdout)
	case "snapshot":
		err = snapshot(ctx, cfg, stdout)
	case "sql":
		err = sqlCmd(ctx, cfg, rest, stdout, stderr)
	case "mcp":
		err = mcpCmd(ctx, cfg, log, rest, os.Stdin, stdout, stderr)
	case "restore":
		err = restore(ctx, cfg, rest, stdout, stderr)
	case "import":
		err = importCmd(ctx, cfg, rest, stdout, stderr)
	case "export":
		err = exportCmd(ctx, cfg, rest, stdout, stderr)
	case "healthcheck":
		err = healthcheck(ctx, cfg)
	default:
		fmt.Fprintf(stderr, "butaca: unknown command %q\n\n%s", cmd, usage)
		return 2
	}
	if errors.Is(err, flag.ErrHelp) {
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, "butaca:", err)
		return 1
	}
	return 0
}
