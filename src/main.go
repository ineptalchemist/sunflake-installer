// Command sunflake-install installs sunflake from the installer ISO.
//
//	sunflake-install                                the terminal UI
//	sunflake-install run --answers FILE [--dry-run]  the engine, no prompts
//	sunflake-install hosts                          the embedded host table
//	sunflake-install version
//
// Exit status: 0 done, 1 an install step failed, 2 the pre-flight refused.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"sunflake/installer/internal/engine"
	"sunflake/installer/internal/hosts"
	"sunflake/installer/internal/tui"
)

// hostsPath is the host table's store path. _package.nix sets it with
// -X main.hostsPath; there is no default because the table is generated.
var hostsPath string

const usage = `sunflake-install — install sunflake from the installer medium

Usage:
  sunflake-install                                 the terminal UI
  sunflake-install run --answers FILE [--dry-run]   install without prompts
  sunflake-install hosts                           print the host table as JSON
  sunflake-install version

Exit status: 0 done, 1 an install step failed, 2 the pre-flight refused.
With --dry-run, run checks the machine and prints the steps; it changes nothing.`

func main() {
	// Ctrl-C ends the program (and the child it is running); the engine
	// reports the interrupted step as a failure.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(main1(ctx, os.Args[1:], hostsPath, os.Stdout, os.Stderr))
}

// main1 is main without the exit, so a test can drive it.
func main1(ctx context.Context, args []string, hostsPath string, stdout, stderr io.Writer) int {
	table, err := hosts.Load(hostsPath)
	if err != nil {
		fmt.Fprintln(stderr, "sunflake-install:", err)
		return 1
	}

	if len(args) == 0 {
		return tui.Run(ctx, tui.Options{Table: table, Stdout: stdout, Stderr: stderr})
	}
	switch args[0] {
	case "run":
		return runEngine(ctx, args[1:], table, stdout, stderr)
	case "hosts":
		data, err := os.ReadFile(hostsPath)
		if err != nil {
			fmt.Fprintln(stderr, "sunflake-install: reading the host table:", err)
			return 1
		}
		stdout.Write(data)
		return 0
	case "version":
		fmt.Fprintf(stdout, "sunflake-install %s\n", engine.Version)
		return 0
	case "help", "-h", "--help":
		fmt.Fprintln(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "sunflake-install: unknown command %q\n\n%s\n", args[0], usage)
		return 2
	}
}

// runEngine is `sunflake-install run`. Its flags are validated here, before
// anything runs: the install's own commands are built by the engine.
func runEngine(ctx context.Context, args []string, table *hosts.Table, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: sunflake-install run --answers FILE [--dry-run]")
		fs.PrintDefaults()
	}
	answersPath := fs.String("answers", "", "the answers file (mode 0600)")
	dryRun := fs.Bool("dry-run", false, "check the machine and print the steps; change nothing")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *answersPath == "" || fs.NArg() > 0 {
		fs.Usage()
		return 2
	}
	err := engine.Run(ctx, engine.Options{
		AnswersPath: *answersPath,
		DryRun:      *dryRun,
		Table:       table,
		Stdout:      stdout,
	})
	if err != nil {
		fmt.Fprintln(stderr, "sunflake-install:", err)
	}
	return engine.ExitCode(err)
}
