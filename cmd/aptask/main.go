package main

import (
	"fmt"
	"os"

	"aptask/internal/protocol"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(0)
	}

	cmd := os.Args[1]
	switch cmd {
	case "version", "-v", "--version":
		fmt.Printf("aptask v%s\n", protocol.Version)
	case "help", "-h", "--help":
		printUsage()
	case "login", "init", "daemon", "status", "attach", "cleanup", "service":
		fmt.Printf("[aptask %s] command scaffold ready — implementation scheduled in Phase 2 & 3.\n", cmd)
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", cmd)
		printUsage()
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
  service    Manage background macOS LaunchAgent (install|start|stop|status|logs)
  status     Show bound repositories, active task, and local git worktrees
  attach     Resume a task's AI session interactively in its git worktree
  cleanup    Remove local worktrees for completed or cancelled tasks
  version    Print CLI version
`, protocol.Version)
}
