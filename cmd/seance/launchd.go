package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/ksj000625/seance/internal/source"
)

const launchdLabel = "local.seance.sync"

// bootout finishes asynchronously, so an immediate bootstrap can fail with EIO; retry briefly.
const (
	bootstrapAttempts = 10
	bootstrapDelay    = 300 * time.Millisecond
)

func xmlEsc(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s)) // bytes.Buffer never fails
	return b.String()
}

func plist(exe, dataDir string) string {
	log := xmlEsc(filepath.Join(dataDir, "logs", "sync.log"))
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + launchdLabel + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + xmlEsc(exe) + `</string>
		<string>sync</string>
	</array>
	<key>StartInterval</key>
	<integer>300</integer>
	<key>RunAtLoad</key>
	<true/>
	<key>ProcessType</key>
	<string>Background</string>
	<key>StandardOutPath</key>
	<string>` + log + `</string>
	<key>StandardErrorPath</key>
	<string>` + log + `</string>
</dict>
</plist>
`
}

func plistPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist"), nil
}

func domain() string { return "gui/" + strconv.Itoa(os.Getuid()) }

// writeFileAtomic writes via a temp file in the same directory, then renames.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func runInstall(args []string) int {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	noMCP := fs.Bool("no-mcp", false, "do not register the MCP server with Claude Code and Codex")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	c, err := source.DefaultConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "install:", err)
		return 1
	}
	prev, prevErr := source.LoadConfig(c.DataDir)
	if err := c.Save(); err != nil {
		fmt.Fprintln(os.Stderr, "install:", err)
		return 1
	}
	if prevErr != nil && !errors.Is(prevErr, os.ErrNotExist) {
		fmt.Println("note: could not read the previous config, replaced it:", prevErr)
	}
	reportRoots(os.Stdout, prev, prevErr == nil, c)
	exe, err := resolvedExe()
	if err != nil {
		fmt.Fprintln(os.Stderr, "install: resolve executable:", err)
		return 1
	}
	path, err := plistPath()
	if err != nil {
		fmt.Fprintln(os.Stderr, "install:", err)
		return 1
	}
	// launchd opens the log file itself, so its directory must exist first.
	for d, mode := range map[string]os.FileMode{filepath.Dir(path): 0o755, filepath.Join(c.DataDir, "logs"): 0o700} {
		if err := os.MkdirAll(d, mode); err != nil {
			fmt.Fprintln(os.Stderr, "install:", err)
			return 1
		}
	}
	if err := writeFileAtomic(path, []byte(plist(exe, c.DataDir))); err != nil {
		fmt.Fprintln(os.Stderr, "install: write plist:", err)
		return 1
	}
	_ = exec.Command("launchctl", "bootout", domain()+"/"+launchdLabel).Run() // not loaded yet is fine
	var out []byte
	for i := 1; i <= bootstrapAttempts; i++ {
		if out, err = exec.Command("launchctl", "bootstrap", domain(), path).CombinedOutput(); err == nil {
			if i > 1 {
				fmt.Printf("bootstrap succeeded on attempt %d\n", i)
			}
			break
		}
		if i < bootstrapAttempts {
			time.Sleep(bootstrapDelay)
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "install: launchctl bootstrap failed after %d attempts: %v: %s\n"+
			"The plist is at %s but the job is not registered. Run `seance install` again, or `seance uninstall`.\n",
			bootstrapAttempts, err, out, path)
		return 1
	}
	fmt.Println("installed:", path)
	code := runSync(nil)
	setupMCP(os.Stdout, os.Stdin, exe, *noMCP)
	return code
}

func runUninstall(args []string) int {
	path, err := plistPath()
	if err != nil {
		fmt.Fprintln(os.Stderr, "uninstall:", err)
		return 1
	}
	if out, err := exec.Command("launchctl", "bootout", domain()+"/"+launchdLabel).CombinedOutput(); err != nil {
		// Not loaded is fine; any other failure keeps the plist so the job stays removable.
		if exec.Command("launchctl", "print", domain()+"/"+launchdLabel).Run() == nil {
			fmt.Fprintf(os.Stderr, "uninstall: launchctl bootout: %v: %s\n", err, out)
			return 1
		}
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		fmt.Fprintln(os.Stderr, "uninstall:", err)
		return 1
	}
	teardownMCP(os.Stdout)
	c, err := source.DefaultConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "uninstall:", err)
		return 1
	}
	fmt.Println("uninstalled; backups kept in", c.DataDir)
	return 0
}

// reportRoots prints the folders seance backs up, and warns when a reinstall changed them
// (a shell without the CLAUDE_CONFIG_DIR or CODEX_HOME set at the first install).
func reportRoots(w io.Writer, prev source.Config, hadPrev bool, c source.Config) {
	fmt.Fprintf(w, "backing up Claude Code sessions from %s\nbacking up Codex sessions from %s\n", c.ClaudeRoot, c.CodexRoot)
	if hadPrev && (prev.ClaudeRoot != c.ClaudeRoot || prev.CodexRoot != c.CodexRoot) {
		fmt.Fprintf(w, "note: these changed from %s and %s; to go back, run seance install again from a shell"+
			" with CLAUDE_CONFIG_DIR and CODEX_HOME set (or unset) as they were then\n", prev.ClaudeRoot, prev.CodexRoot)
	}
}
