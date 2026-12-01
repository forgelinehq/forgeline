package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/forgelinehq/forgeline/internal/update"
	"github.com/forgelinehq/forgeline/internal/version"
)

const updateHelp = `usage: forgeline update [--channel stable|edge] [--check]

Updates this program from the project's GitHub releases (design note 058). stable is the newest tagged release; edge is
the newest commit of main whose CI passed. The download is checked against the release's SHA256SUMS, the old program is
kept as forgeline.previous, and a running server must be restarted to use the new one (a server that updates itself
does that for you: Settings > Updates).

  --channel   stable (default) or edge
  --check     only say whether a newer version exists
`

func runUpdate(ctx context.Context, args []string, stdout, stderr io.Writer, client *update.Client, exe string) int {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, updateHelp) }
	channel := fs.String("channel", update.Stable, "stable or edge")
	check := fs.Bool("check", false, "only check")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *channel != update.Stable && *channel != update.Edge {
		fmt.Fprintf(stderr, "forgeline: channel: stable or edge\n")
		return 2
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	rel, err := client.Latest(ctx, *channel)
	if err != nil {
		fmt.Fprintf(stderr, "forgeline: %v\n", err)
		return 1
	}
	newer, err := update.Newer(version.Version, rel.Version)
	if err != nil {
		fmt.Fprintf(stderr, "forgeline: %v\n", err)
		return 1
	}
	if !newer {
		fmt.Fprintf(stdout, "%s is the newest on the %s channel\n", version.Version, *channel)
		return 0
	}
	fmt.Fprintf(stdout, "%s is available (this is %s)\n", rel.Version, version.Version)
	if *check {
		return 0
	}
	if exe == "" {
		if exe, err = os.Executable(); err != nil {
			fmt.Fprintf(stderr, "forgeline: %v\n", err)
			return 1
		}
		if exe, err = filepath.EvalSymlinks(exe); err != nil {
			fmt.Fprintf(stderr, "forgeline: %v\n", err)
			return 1
		}
	}
	if err := update.Writable(exe); err != nil {
		fmt.Fprintf(stderr, "forgeline: %v\n", err)
		return 1
	}
	file, err := client.Fetch(ctx, rel, runtime.GOOS, runtime.GOARCH, filepath.Dir(exe))
	if err != nil {
		fmt.Fprintf(stderr, "forgeline: %v\n", err)
		return 1
	}
	prev, err := update.Swap(exe, file)
	if err != nil {
		os.Remove(file)
		fmt.Fprintf(stderr, "forgeline: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "updated %s to %s; the old program is %s. Restart a running server to use it.\n", exe, rel.Version, prev)
	return 0
}
