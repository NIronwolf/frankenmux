// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/buildinfo"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	// After the first Ctrl-C the program is told to wind down; restoring the
	// default handler lets a second one end it at once if winding down stalls.
	go func() { <-ctx.Done(); stop() }()
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// run is main without the process: it returns the exit code.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "probe":
			return probeCommand(ctx, args[1:], stdout, stderr)
		case "export":
			return exportCommand(ctx, args[1:], stdout, stderr)
		case "db":
			return dbCommand(ctx, args[1:], stdout, stderr)
		case "pair":
			return pairCommand(ctx, args[1:], stdout, stderr)
		case "queue":
			return queueCommand(ctx, args[1:], stdout, stderr)
		case "decide":
			return decideCommand(ctx, args[1:], stdout, stderr)
		case "decision":
			return decisionCommand(ctx, args[1:], stdout, stderr)
		}
	}
	if len(args) > 0 && args[0] == "recommend" {
		return recommendCommand(ctx, args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "settings" {
		return settingsCommand(ctx, args[1:], stdout, stderr)
	}
	fs := flag.NewFlagSet("frankenmux", flag.ContinueOnError)
	fs.SetOutput(stderr)
	version := fs.Bool("version", false, "print version")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: frankenmux [--version]\n       frankenmux probe [options] FILE...\n       frankenmux probe --compare [options] A B\n       frankenmux export [--data-dir DIR] [--out FILE]\n       frankenmux db path|check [--data-dir DIR]\n       frankenmux pair add|ls|show|open|archive|unarchive ...\n       frankenmux queue [next|probe] ...\n       frankenmux decide [options] ID [OUTCOME]\n       frankenmux decision show|history [--json] ID\n       frankenmux recommend [--original-language L] [--json] A B\n       frankenmux settings path|show|get|set|reset|validate (see 'frankenmux settings help')")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if *version {
		fmt.Fprintln(stdout, buildinfo.Version)
	}
	return 0
}
