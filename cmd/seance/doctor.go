package main

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ksj000625/seance/internal/index"
	"github.com/ksj000625/seance/internal/parse"
	"github.com/ksj000625/seance/internal/source"
)

// maxSyncAge is how stale last_sync.json may be; launchd syncs every 5 minutes.
const maxSyncAge = 15 * time.Minute

// launchctlPrint returns `launchctl print` output for the sync job; tests replace it (setLaunchd in doctor_test.go).
var launchctlPrint = func() (string, error) {
	out, err := exec.Command("launchctl", "print", domain()+"/"+launchdLabel).Output()
	return string(out), err
}

type check struct {
	Name   string
	OK     bool
	Detail string
}

// hasBackups reports whether backups/<h> holds at least one regular file.
func hasBackups(c source.Config, h source.Harness) bool {
	found := false
	_ = source.WalkBackups(c, h, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || found {
			return nil // unreadable entries are skipped; this is only a hint for the check
		}
		found = d.Type().IsRegular()
		return nil
	})
	return found
}

// rootCheck compares the configured root with the current environment's default and with the disk.
func rootCheck(c source.Config, h source.Harness, name, root, def string) check {
	if def != "" && filepath.Clean(root) != filepath.Clean(def) {
		return check{name, false, fmt.Sprintf("differs from current environment (%s); re-run seance install", def)}
	}
	fi, err := os.Stat(root)
	if err != nil {
		if !os.IsNotExist(err) {
			return check{name, false, err.Error()}
		}
		if hasBackups(c, h) {
			return check{name, false, "root missing but backups exist; re-run seance install"}
		}
		return check{name, true, "not found (tool not used)"}
	}
	if !fi.IsDir() {
		return check{name, false, root + " is not a directory"}
	}
	return check{name, true, root}
}

func writableCheck(dir string) check {
	f, err := os.CreateTemp(dir, ".doctor-")
	if err != nil {
		return check{"data dir writable", false, err.Error()}
	}
	f.Close()           // empty probe file; a close error cannot change the result
	os.Remove(f.Name()) // best effort; a leftover empty probe is harmless
	return check{"data dir writable", true, dir}
}

// backupSize sums regular file sizes under each backups/<harness>. Unreadable entries are skipped
// and the first such error is returned as partial, so the total stays informational instead of failing.
func backupSize(c source.Config) (n int64, partial error) {
	note := func(err error) {
		if err != nil && !os.IsNotExist(err) && partial == nil {
			partial = err
		}
	}
	for _, h := range []source.Harness{source.Claude, source.Codex} {
		note(source.WalkBackups(c, h, func(_ string, d fs.DirEntry, err error) error {
			if err != nil {
				note(err)
				return nil
			}
			if d.Type().IsRegular() {
				info, err := d.Info()
				if err != nil {
					note(err)
					return nil
				}
				n += info.Size()
			}
			return nil
		}))
	}
	return n, partial
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

var (
	programRe  = regexp.MustCompile(`(?m)^\s*program = (.+)$`)
	exitCodeRe = regexp.MustCompile(`(?m)^\s*last exit code = (\d+)\s*$`)
)

// launchdCheck needs the job registered, its program on disk, and the last run (if any) to have exited 0.
func launchdCheck(c source.Config) check {
	const name = "launchd registered"
	out, err := launchctlPrint()
	if err != nil {
		return check{name, false, "not registered; run seance install"}
	}
	if m := programRe.FindStringSubmatch(out); m != nil {
		if _, err := os.Stat(m[1]); err != nil {
			return check{name, false, fmt.Sprintf("program %s not found; re-run seance install", m[1])}
		}
	}
	if m := exitCodeRe.FindStringSubmatch(out); m != nil && m[1] != "0" {
		return check{name, false, fmt.Sprintf("last run exited %s; see %s", m[1], filepath.Join(c.DataDir, "logs", "sync.log"))}
	}
	return check{name, true, launchdLabel}
}

// codexStateCheck reads Codex's threads DB the way the index does: session titles and the choice of
// primary backup depend on it, so an unreadable DB must not pass silently (#40).
func codexStateCheck(c source.Config) check {
	const name = "codex state"
	if _, err := parse.CodexThreads(c.CodexRoot); err != nil {
		return check{name, false, "unreadable: " + err.Error()}
	}
	return check{name, true, "readable"}
}

func driftCheck(c source.Config) check {
	const name = "codex drift"
	path := filepath.Join(c.DataDir, "state.db")
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return check{name, false, "no index yet; run seance sync"}
		}
		return check{name, false, err.Error()}
	}
	db, err := index.OpenReadOnly(path)
	if err != nil {
		return check{name, false, err.Error()}
	}
	defer db.Close()
	w, err := db.Warnings(c)
	if err != nil {
		return check{name, false, err.Error()}
	}
	if len(w) > 0 {
		return check{name, false, plural(len(w), "warning") + "; first: " + w[0]}
	}
	return check{name, true, "none"}
}

func doctorChecks(c source.Config, now time.Time) []check {
	def, _ := source.DefaultConfig() // on error def is empty and the environment comparison is skipped
	cfg := check{"config.json", true, filepath.Join(c.DataDir, "config.json")}
	if _, err := os.Stat(cfg.Detail); err != nil {
		cfg.OK, cfg.Detail = false, "missing; run seance install"
	}
	ld := launchdCheck(c)

	logHint := "see " + filepath.Join(c.DataDir, "logs", "sync.log")
	age := check{"last sync within 15m", false, ""}
	errs := check{"last sync errors", false, "no sync report"}
	warn := check{"backup warnings", false, "no sync report"}
	idx := check{"index", false, "no sync report"}
	var r syncReport
	b, err := os.ReadFile(filepath.Join(c.DataDir, "last_sync.json"))
	if err == nil {
		err = json.Unmarshal(b, &r)
	}
	switch {
	case err != nil && os.IsNotExist(err):
		age.Detail = "no sync yet; run seance sync"
	case err != nil:
		age.Detail = "last_sync.json: " + err.Error()
	case r.FinishedAt.IsZero():
		age.Detail = "no sync yet; run seance sync"
	default:
		d := now.Sub(r.FinishedAt)
		age.OK = d <= maxSyncAge && d >= -time.Minute
		age.Detail = fmt.Sprintf("finished %s ago", d.Round(time.Second))
		if d < -time.Minute {
			age.Detail = "last sync is in the future; check the clock"
		}
		stale := ""
		if !age.OK {
			age.Detail += "; " + logHint
			stale = fmt.Sprintf(" (from a report %s old)", d.Round(time.Second))
		}
		errs.OK, errs.Detail = r.Errors == 0, plural(r.Errors, "error")
		if !errs.OK {
			errs.Detail += "; " + logHint
		}
		errs.Detail += stale
		warn.OK, warn.Detail = len(r.Warnings) == 0, plural(len(r.Warnings), "warning")
		if len(r.Warnings) > 0 {
			warn.Detail += "; first: " + r.Warnings[0]
		}
		warn.Detail += stale
		switch {
		case r.IndexError != "":
			idx.Detail = r.IndexError + "; run seance reindex"
		case r.IndexUnreadable > 0:
			idx.Detail = plural(r.IndexUnreadable, "backup") + " unreadable; " + logHint
		default:
			idx.OK, idx.Detail = true, "ok"
		}
		idx.Detail += stale
	}

	size := check{"backup size", true, ""}
	n, partial := backupSize(c)
	size.Detail = fmt.Sprintf("%s (%d bytes)", humanSize(n), n)
	if partial != nil {
		size.Detail += "; partial: " + partial.Error()
	}

	return append([]check{
		cfg,
		rootCheck(c, source.Claude, "claude root", c.ClaudeRoot, def.ClaudeRoot),
		rootCheck(c, source.Codex, "codex root", c.CodexRoot, def.CodexRoot),
		writableCheck(c.DataDir),
		ld, age, errs, warn, idx, size,
		codexStateCheck(c),
		driftCheck(c),
	}, mcpChecks()...)
}

// mcpChecks reports, per client CLI, whether seance is registered as an MCP server.
// Never failing: a missing or unregistered client is a choice, not a fault.
func mcpChecks() []check {
	exe, exeErr := resolvedExe()
	var cs []check
	for _, c := range mcpClients {
		ch := check{"mcp: " + c.Bin, true, ""}
		if _, err := lookPath(c.Bin); err != nil {
			ch.Detail = "not installed"
		} else if out, err := runCLI(c.Bin, c.Get(exe)...); err != nil || strings.Contains(out, "No MCP server named") {
			ch.Detail = "not registered; run seance install"
		} else if exeErr != nil {
			ch.Detail = "registered (current binary unknown)"
		} else if slices.Contains(strings.Fields(out), exe) {
			ch.Detail = "registered"
		} else {
			ch.Detail = "registered with another command; run seance install"
		}
		cs = append(cs, ch)
	}
	return cs
}

// printChecks writes one line per check and returns 1 if any failed, else 0.
func printChecks(w io.Writer, cs []check) int {
	code := 0
	for _, ch := range cs {
		mark := "✓"
		if !ch.OK {
			mark, code = "✗", 1
		}
		fmt.Fprintf(w, "%s %s — %s\n", mark, ch.Name, ch.Detail)
	}
	return code
}

func runDoctor(args []string) int {
	c, err := loadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "doctor:", err)
		return 1
	}
	return printChecks(os.Stdout, doctorChecks(c, time.Now()))
}
