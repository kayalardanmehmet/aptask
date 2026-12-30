package main

import (
	"fmt"
	"os"

	"aptask/internal/cli"
	"aptask/internal/protocol"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(0)
	}

	cmd := os.Args[1]
	args := os.Args[2:]

	var err error
	switch cmd {
	case "version", "-v", "--version":
		fmt.Printf("aptask %s\n", protocol.BuildInfo())
	case "help", "-h", "--help":
		printUsage()
	case "login":
		err = cli.RunLogin(args, os.Stdin, os.Stdout)
	case "init":
		err = cli.RunInit(args, os.Stdin, os.Stdout)
	case "daemon":
		err = cli.RunDaemon(args, os.Stdout)
	case "status":
		err = cli.RunStatus(args, os.Stdout)
	case "cleanup":
		err = cli.RunCleanup(args, os.Stdout)
	case "attach":
		err = cli.RunAttach(args, os.Stdin, os.Stdout, os.Stderr)
	case "service":
		err = cli.RunService(args, os.Stdout, os.Stderr)
	case "update", "upgrade":
		err = cli.RunUpdate(args, os.Stdout, os.Stderr)
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", cmd)
		printUsage()
		os.Exit(1)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Printf(`aptask v%s — Autonomous Local AI Worker CLI (agy & claude)

Usage:
  aptask <command> [options]

Commands:
  login      Authenticate this machine with your aptask server
  init       Bind the current git repository to a project component & AI runner
  daemon     Run the worker loop in the foreground
  status     Show bound repositories, active task, and local git worktrees
  cleanup    Remove local worktrees for completed or cancelled tasks
  attach     Resume a task's AI session interactively in its git worktree
  service    Manage background OS service — launchd / systemd
  update     Update the aptask CLI binary from GitHub Releases (alias: upgrade)
  version    Print CLI version
`, protocol.Version)
}
