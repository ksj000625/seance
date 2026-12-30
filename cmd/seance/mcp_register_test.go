package main

import (
	"bytes"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

// fakeCLIs replaces lookPath, runCLI, and stdinIsTerminal for one test and
// records every runCLI call as "<bin> <args>". fail keys are "<bin> add" or
// "<bin> remove".
func fakeCLIs(t *testing.T, found, fail map[string]bool, terminal bool) *[]string {
	t.Helper()
	oldLook, oldRun, oldTTY := lookPath, runCLI, stdinIsTerminal
	t.Cleanup(func() { lookPath, runCLI, stdinIsTerminal = oldLook, oldRun, oldTTY })
	calls := &[]string{}
	lookPath = func(name string) (string, error) {
		if found[name] {
			return "/bin/" + name, nil
		}
		return "", errors.New("not found")
	}
	runCLI = func(name string, args ...string) (string, error) {
		*calls = append(*calls, name+" "+strings.Join(args, " "))
		if fail[name+" "+args[1]] {
			return "boom\n", errors.New("exit status 1")
		}
		return "", nil
	}
	stdinIsTerminal = func() bool { return terminal }
	return calls
}

var both = map[string]bool{"claude": true, "codex": true}

func TestSetupMCP_RegistersBoth(t *testing.T) {
	calls := fakeCLIs(t, both, nil, true)
	var out bytes.Buffer
	setupMCP(&out, strings.NewReader("\n"), "/opt/s", false)
	want := []string{
		"claude mcp remove --scope user seance",
		"claude mcp add --scope user seance -- /opt/s mcp",
		"codex mcp remove seance",
		"codex mcp add seance -- /opt/s mcp",
	}
	if !slices.Equal(*calls, want) {
		t.Fatalf("calls = %q, want %q", *calls, want)
	}
	for _, s := range []string{"Claude Code and Codex", "registered seance with Claude Code: claude mcp add --scope user seance -- '/opt/s' mcp", "registered seance with Codex: codex mcp add seance -- '/opt/s' mcp"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("output missing %q:\n%s", s, out.String())
		}
	}
}

func TestSetupMCP_ReinstallRemovesThenAdds(t *testing.T) {
	calls := fakeCLIs(t, both, map[string]bool{"claude remove": true}, true)
	setupMCP(&bytes.Buffer{}, strings.NewReader("y\n"), "/new/path/seance", false)
	for _, bin := range []string{"claude", "codex"} {
		rm, add := -1, -1
		for i, c := range *calls {
			if strings.HasPrefix(c, bin+" mcp remove") {
				rm = i
			}
			if strings.HasPrefix(c, bin+" mcp add") && strings.Contains(c, "/new/path/seance mcp") {
				add = i
			}
		}
		if rm < 0 || add < 0 || rm > add {
			t.Errorf("%s: remove at %d, add at %d; calls %q", bin, rm, add, *calls)
		}
	}
}

func TestSetupMCP_Declined(t *testing.T) {
	for _, in := range []string{"n\n", ""} {
		calls := fakeCLIs(t, both, nil, true)
		var out bytes.Buffer
		setupMCP(&out, strings.NewReader(in), "/opt/s", false)
		if len(*calls) != 0 || !strings.Contains(out.String(), "skipped") ||
			(in == "" && !strings.Contains(out.String(), "[Y/n] \nMCP registration skipped")) {
			t.Errorf("input %q: calls %q, output %q", in, *calls, out.String())
		}
	}
}

func TestSetupMCP_OnlyCodex(t *testing.T) {
	calls := fakeCLIs(t, map[string]bool{"codex": true}, nil, true)
	var out bytes.Buffer
	setupMCP(&out, strings.NewReader("\n"), "/opt/s", false)
	if !strings.Contains(out.String(), "Let Codex search") || !strings.Contains(out.String(), "claude not found") ||
		!strings.Contains(out.String(), "including deleted sessions") || !strings.Contains(out.String(), "the model it runs on") {
		t.Errorf("output:\n%s", out.String())
	}
	for _, c := range *calls {
		if !strings.HasPrefix(c, "codex ") {
			t.Errorf("unexpected call %q", c)
		}
	}
	if len(*calls) != 2 {
		t.Errorf("calls = %q", *calls)
	}
}

func TestSetupMCP_NotTerminal(t *testing.T) {
	calls := fakeCLIs(t, both, nil, false)
	var out bytes.Buffer
	setupMCP(&out, strings.NewReader("\n"), "/a b/seance", false)
	if len(*calls) != 0 {
		t.Errorf("calls = %q", *calls)
	}
	for _, s := range []string{"not a terminal", "  claude mcp add --scope user seance -- '/a b/seance' mcp", "  codex mcp add seance -- '/a b/seance' mcp"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("output missing %q:\n%s", s, out.String())
		}
	}
}

func TestSetupMCP_NoMCP(t *testing.T) {
	calls := fakeCLIs(t, both, nil, true)
	var out bytes.Buffer
	setupMCP(&out, strings.NewReader("\n"), "/opt/s", true)
	if len(*calls) != 0 || !strings.Contains(out.String(), "--no-mcp") || strings.Contains(out.String(), "[Y/n]") {
		t.Errorf("calls %q, output %q", *calls, out.String())
	}
}

func TestSetupMCP_NoneFound(t *testing.T) {
	calls := fakeCLIs(t, nil, nil, true)
	var out bytes.Buffer
	setupMCP(&out, strings.NewReader("\n"), "/opt/s", false)
	if len(*calls) != 0 || strings.Contains(out.String(), "[Y/n]") || !strings.Contains(out.String(), "claude not found") {
		t.Errorf("calls %q, output %q", *calls, out.String())
	}
}

func TestSetupMCP_AddFails(t *testing.T) {
	fakeCLIs(t, both, map[string]bool{"claude add": true}, true)
	var out bytes.Buffer
	setupMCP(&out, strings.NewReader("\n"), "/opt/s", false)
	for _, s := range []string{"could not register with Claude Code (any previous seance entry was removed)", "run by hand", "boom", "registered seance with Codex"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("output missing %q:\n%s", s, out.String())
		}
	}
}

func TestTeardownMCP(t *testing.T) {
	calls := fakeCLIs(t, both, nil, true)
	var out bytes.Buffer
	teardownMCP(&out)
	want := []string{"claude mcp remove --scope user seance", "codex mcp remove seance"}
	if !slices.Equal(*calls, want) {
		t.Fatalf("calls = %q", *calls)
	}
	if !strings.Contains(out.String(), "removed seance from Claude Code") || !strings.Contains(out.String(), "removed seance from Codex") {
		t.Errorf("output:\n%s", out.String())
	}

	fakeCLIs(t, both, map[string]bool{"claude remove": true}, true)
	out.Reset()
	teardownMCP(&out)
	if strings.Contains(out.String(), "removed seance from Claude Code") ||
		!strings.Contains(out.String(), "seance not removed from Claude Code: exit status 1: boom") ||
		!strings.Contains(out.String(), "removed seance from Codex") {
		t.Errorf("output:\n%s", out.String())
	}

	// Real outputs when nothing is registered: claude exits 1, codex exits 0.
	runCLI = func(name string, args ...string) (string, error) {
		if name == "claude" {
			return `No MCP server named "seance" in user scope` + "\n", errors.New("exit status 1")
		}
		return "No MCP server named 'seance' found.\n", nil
	}
	out.Reset()
	teardownMCP(&out)
	if got := out.String(); got != "seance was not registered with Claude Code\nseance was not registered with Codex\n" {
		t.Errorf("output:\n%s", got)
	}
}

// This relies on flag parsing running before any side effect (config save,
// launchctl). If parsing moves later, default `go test` would run the real launchctl.
func TestRunInstall_BadFlag(t *testing.T) {
	if got, _, _ := capture(t, func() int { return runInstall([]string{"--bogus"}) }); got != 2 {
		t.Errorf("runInstall(--bogus) = %d, want 2", got)
	}
}

func TestIsTerminal_DevNull(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if isTerminal(f) {
		t.Fatal("/dev/null reported as a terminal")
	}
}
