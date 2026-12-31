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

// bare are the commands that take nothing, and what their -h says.
var bare = map[string]string{
	"serve": `Runs the app until it is stopped, applying pending migrations first (after a
snapshot). The environment configures it: see butaca help.
`,
	"migrate": `Applies pending migrations, after a snapshot, and exits.
`,
	"snapshot": `Writes a verified snapshot to the backup folder, prints its path, and prunes
old ones.
`,
	"healthcheck": `Exits 0 if the running app reports healthy; otherwise prints what fails.
`,
}

// noArgs explains a command that takes nothing, when asked with -h or
// given anything.
func noArgs(cmd, about string, args []string, stderr io.Writer) error {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprintf(fs.Output(), "usage: butaca %s\n\n%s", cmd, about) }
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		fs.Usage()
		return flag.ErrHelp
	}
	return nil
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "version":
		if _, err := fmt.Fprintln(stdout, version); err != nil {
			fmt.Fprintln(stderr, "butaca:", err)
			return 1
		}
		return 0
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	}
	if about, ok := bare[cmd]; ok {
		if err := noArgs(cmd, about, rest, stderr); err != nil {
			return 2
		}
	}
	// SQLite takes a relative path from the working folder as PWD names it,
	// which can be through a link, and the system from the folder itself. Go
	// asks the system without PWD, so both read the file that was named.
	_ = os.Unsetenv("PWD")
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
		if err = useUploadDir(cfg.uploadDir()); err == nil {
			err = serve(ctx, cfg, log)
		}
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
