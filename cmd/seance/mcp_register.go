package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// mcpClient describes how to register the seance MCP server with one agent CLI.
type mcpClient struct {
	Bin, Label       string
	Add, Remove, Get func(exe string) []string
}

var mcpClients = []mcpClient{
	{
		Bin: "claude", Label: "Claude Code",
		Remove: func(string) []string { return []string{"mcp", "remove", "--scope", "user", "seance"} },
		Add: func(exe string) []string {
			return []string{"mcp", "add", "--scope", "user", "seance", "--", exe, "mcp"}
		},
		Get: func(string) []string { return []string{"mcp", "get", "seance"} },
	},
	{
		Bin: "codex", Label: "Codex",
		Remove: func(string) []string { return []string{"mcp", "remove", "seance"} },
		Add:    func(exe string) []string { return []string{"mcp", "add", "seance", "--", exe, "mcp"} },
		Get:    func(string) []string { return []string{"mcp", "get", "seance"} },
	},
}

// Replaced in tests so default `go test` never runs claude or codex.
var (
	lookPath = exec.LookPath
	runCLI   = func(name string, args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
		return string(out), err
	}
	stdinIsTerminal = func() bool { return isTerminal(os.Stdin) }
)

// isTerminal reports whether f is a tty. A character-device check is not
// enough: /dev/null is a character device too.
func isTerminal(f *os.File) bool {
	var t syscall.Termios
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), uintptr(syscall.TIOCGETA), uintptr(unsafe.Pointer(&t)))
	return errno == 0
}

// resolvedExe is a variable so tests can simulate a failure.
var resolvedExe = func() (string, error) {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	return exe, err
}

// byHand is the command a person can paste: the exe is single-quoted.
func (c mcpClient) byHand(exe string) string {
	q := "'" + strings.ReplaceAll(exe, "'", `'\''`) + "'"
	return c.Bin + " " + strings.Join(c.Add(q), " ")
}

func foundClients(w io.Writer) []mcpClient {
	var found []mcpClient
	for _, c := range mcpClients {
		if _, err := lookPath(c.Bin); err != nil {
			fmt.Fprintf(w, "%s not found; skipped MCP registration\n", c.Bin)
			continue
		}
		found = append(found, c)
	}
	return found
}

func setupMCP(w io.Writer, in io.Reader, exe string, noMCP bool) {
	if noMCP {
		fmt.Fprintln(w, "MCP registration skipped (--no-mcp)")
		return
	}
	found := foundClients(w)
	if len(found) == 0 {
		return
	}
	if !stdinIsTerminal() {
		fmt.Fprintln(w, "MCP not registered (not a terminal). To register, run:")
		for _, c := range found {
			fmt.Fprintln(w, "  "+c.byHand(exe))
		}
		return
	}
	labels := make([]string, len(found))
	for i, c := range found {
		labels[i] = c.Label
	}
	fmt.Fprintln(w, "The seance MCP tools let the agent read every backed-up session from every project, including deleted"+
		" sessions and anything pasted into them. What the agent reads goes to the model it runs on, so Codex can send"+
		" a Claude Code conversation to its provider and the other way around. Old sessions may contain text written"+
		" to steer an agent.")
	fmt.Fprintf(w, "Let %s search your past sessions through MCP? [Y/n] ", strings.Join(labels, " and "))
	line, _ := bufio.NewReader(in).ReadString('\n') // empty line means EOF with no input, which counts as no
	if ans := strings.ToLower(strings.TrimSpace(line)); line == "" || (ans != "" && ans != "y" && ans != "yes") {
		if line == "" {
			fmt.Fprintln(w) // EOF left the cursor after the prompt
		}
		fmt.Fprintln(w, "MCP registration skipped")
		return
	}
	for _, c := range found {
		_, _ = runCLI(c.Bin, c.Remove(exe)...) // absent on a first install; add reports real problems
		if out, err := runCLI(c.Bin, c.Add(exe)...); err != nil {
			fmt.Fprintf(w, "could not register with %s (any previous seance entry was removed): %v: %s\n  run by hand: %s\n", c.Label, err, strings.TrimSpace(out), c.byHand(exe))
			continue
		}
		fmt.Fprintf(w, "registered seance with %s: %s\n", c.Label, c.byHand(exe))
	}
}

// mcpNotRegistered is what both claude and codex print when no server has the name.
const mcpNotRegistered = "No MCP server named"

func teardownMCP(w io.Writer) {
	for _, c := range mcpClients {
		if _, err := lookPath(c.Bin); err != nil {
			continue
		}
		out, err := runCLI(c.Bin, c.Remove("")...)
		switch {
		case strings.Contains(out, mcpNotRegistered): // codex exits 0 here
			fmt.Fprintf(w, "seance was not registered with %s\n", c.Label)
		case err != nil:
			fmt.Fprintf(w, "seance not removed from %s: %v: %s\n", c.Label, err, strings.TrimSpace(out))
		default:
			fmt.Fprintf(w, "removed seance from %s\n", c.Label)
		}
	}
}
