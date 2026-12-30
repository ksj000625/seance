// seance: back up, search, resume, and restore deleted Claude Code and Codex sessions.
package main

import (
	"fmt"
	"os"
	"runtime/debug"
)

// version is set to the release tag by scripts/build.sh (-X main.version=...).
var version string

var commands = map[string]func(args []string) int{
	"install":   runInstall,
	"uninstall": runUninstall,
	"sync":      runSync,
	"reindex":   runReindex,
	"list":      runList,
	"search":    runSearch,
	"show":      runShow,
	"resume":    runResume,
	"restore":   runRestore,
	"ui":        runUI,
	"doctor":    runDoctor,
	"mcp":       runMCP,
	"version":   runVersion,
}

const usage = `usage: seance <command> [args]

  install     resolve source paths, register launchd job, run first sync, register the MCP server [--no-mcp]
  uninstall   unregister launchd job and the MCP server (backups are kept)
  sync        scan → back up → index
  reindex     rebuild the index from backups
  list        list sessions [--project path] [--deleted] [--harness claude|codex] [--subagents]
  search      full-text search <query>
  show        print transcript <key>
  resume      continue a session where it was <key>
  restore     restore a deleted session to its original path <key>
  ui          local web UI (127.0.0.1 only, Ctrl-C to stop)
  doctor      health check
  mcp         MCP server on stdio for Claude Code and Codex
  version     print the version
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	run, ok := commands[os.Args[1]]
	if !ok {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	os.Exit(run(os.Args[2:]))
}

// appVersion is the release tag stamped by scripts/build.sh, else the module version Go recorded
// (the tag for `go install ...@vX`, a git pseudo-version for a plain build in a clone), else "dev".
func appVersion() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "dev"
}

func runVersion(args []string) int {
	fmt.Println("seance " + appVersion())
	return 0
}
