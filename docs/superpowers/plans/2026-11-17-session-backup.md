# seance (agent session backup) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build `seance`, a single Go binary for macOS that incrementally backs up Claude Code and Codex session files every 5 minutes, byte-for-byte as in the source, and provides per-project listing, full-text search, resume, and restore of deleted sessions through a CLI and a local web UI.

**Architecture:** launchd runs `seance sync` every 5 minutes (no resident process). sync does ① enumerate the source folders → ② stateless incremental copy (backup file size = position copied so far) → ③ reparse only the backup files that changed and update the SQLite FTS5 index (`state.db`, can be regenerated at any time). The `backup` package does not know about `index`/`parse` — backups keep running even if the parser breaks.

**Tech Stack:** Go 1.27, `modernc.org/sqlite` (pure Go, FTS5 trigram), standard library (`flag`, `html/template`, `embed`, `syscall`), launchd.

**Spec:** `docs/2026-11-17-session-backup-design.md` (background research: `docs/2026-11-17-session-backup-draft-v2.md`). Each task implementer reads the relevant section of the spec along with the plan.

## Global Constraints

- Go module `github.com/ksj000625/seance`, binary `seance`
- The only external dependency is `modernc.org/sqlite`. No other additions
- macOS only. Do not write Windows/Linux branch code
- Data folder: `~/Library/Application Support/seance/` (`backups/`, `state.db`, `config.json`, `logs/sync.log`, `last_sync.json`)
- No licensing or payment code. v1 is entirely free
- **There is no code path that overwrites, truncates, or deletes existing bytes of a backup.** Previous generations are preserved with `os.Link`
- **Source tool files (`~/.claude`, `~/.codex`) are read-only.** Exception: restore creating a new file in an empty slot. Codex `state_N.sqlite` and `thread_history_1.sqlite` are opened only with `?mode=ro` (superseded by #48: they are read from a temp copy, since `?mode=ro` still writes `-wal`/`-shm` files next to them)
- Fixed values: comparison window `edgeSize = 4096`, launchd `StartInterval = 300`, first-copy compression for sources idle more than 7 days (`coldAfter = 7 * 24 * time.Hour`, gzip header comment `seance1 size=<n> head=<sha256 hex of first 4KB> tail=<sha256 hex of last 4KB>`), whole-file write floor of 1GB free (`minFreeBytes = 1 << 30`), warning thresholds of less than 10GB free on the volume holding `DataDir` (`10 << 30`) or more than 10 previous generations per file, title 60 characters (in runes), fallback title format `"Session 2006-01-02 15:04"` (local time), session key prefix minimum 8 characters
- launchd label (provisional): `local.seance.sync`, plist path `~/Library/LaunchAgents/local.seance.sync.plist`
- UI binds only to `127.0.0.1`, random token required
- Do not add a `Co-Authored-By` trailer to commit messages (user's global rule)
- Test fixtures use synthetic data only. Do not put real session transcripts in the repository

## Review Focus

1. **Source keeps being written during sync** (copied while the last line is half-written, the rest appended on the next run) → after the second sync the backup must be byte-identical to the source. Task 2 `TestSyncFile_PartialLineThenRest`
2. **FTS syntax characters in the query** (`"`, `*`, `-`, `:`, `AND`, `(`) or **two-rune Korean** → sessions containing that string come back with no SQL error. Task 8 `TestSearch_SpecialChars`, `TestSearch_TwoRuneKorean`
3. **Paths whose cwd contains spaces, single quotes, or Korean** → the resume command is quoted so it runs as-is in a shell, and restore creates the parent folders. Task 9 `TestShellLine_Quoting`, `TestRestore_CreatesParentDirs`
4. **A single 5MB line, broken JSON lines, non-UTF-8 bytes** → the parser does not crash, skips just those lines, and counts `BadLines`. Task 5 `TestClaude_HugeAndBrokenLines`
5. **Users with only one of the tools installed** (no `~/.codex`, etc.) → sync backs up the other one without errors. Task 3 `TestRun_MissingRoot`

---

### Done: repo + architecture skeleton (2026-11-17)

- Repo `github.com/ksj000625/seance` (private), module/package structure, CLI subcommand dispatch, `arch_test.go` (enforces dependency direction), GitHub Actions (`go vet`, `go test`, macos-latest)
- The types and signatures in the Interfaces sections of the tasks below already exist in the skeleton, with bodies that return a `"not implemented (Task N)"` error or panic. **For each task's "Create" files that already exist in the skeleton, keep the signatures and fill in the bodies.** If a signature must change, change its callers within that same task and note it in the commit message
- When you create a new internal package, add it to `allowed` in `arch_test.go`

### Task 0: Measurement (run by a human, no code)

Spec section 16, phase 1. The results decide the branches in Tasks 3 and 9.

**Files:**
- Create: `docs/measurements.md`

- [ ] **Step 1: Record the Claude append-only baseline**

```bash
mkdir -p /tmp/seance-measure && cd ~/.claude/projects && find . -name '*.jsonl' | while read f; do s=$(stat -f %z "$f"); echo "$s $(head -c $s "$f" | shasum | cut -c1-40) $f"; done > /tmp/seance-measure/baseline.txt; wc -l /tmp/seance-measure/baseline.txt
```
Expected: line count equal to the number of files

- [ ] **Step 2: After a day of normal use, recompute the hash of the same prefix**

```bash
cd ~/.claude/projects && while read s h f; do [ -f "$f" ] || continue; n=$(head -c $s "$f" | shasum | cut -c1-40); [ "$n" != "$h" ] && echo "CHANGED $f"; done < /tmp/seance-measure/baseline.txt | tee /tmp/seance-measure/changed.txt | wc -l
```
Expected: `0` confirms append-only. If 1 or more, record the file list in `docs/measurements.md` and ask the user whether to add the hardening of the spec section 7 `shortcut` (full-range hash comparison) to Task 2

- [ ] **Step 3: Verify Claude restore (with a throwaway session)**

```bash
d=$(mktemp -d) && cd $d && claude -p "say hi" --output-format json | python3 -c 'import json,sys;print(json.load(sys.stdin)["session_id"])'
# Use the printed id as ID. Find the file:
f=$(find ~/.claude/projects -name "$ID.jsonl") && cp "$f" /tmp/seance-measure/ && rm "$f"
cp /tmp/seance-measure/$ID.jsonl "$f" && claude -p "what did I ask before?" --resume $ID
```
Expected: a response that mentions the previous question ("say hi") → `CLAUDE_RESTORE=yes`

- [ ] **Step 4: Verify Codex restore (with a throwaway session)**

```bash
d=$(mktemp -d) && cd $d && codex exec --skip-git-repo-check "say hi" </dev/null   # find the session id in the output → ID
p=$(sqlite3 ~/.codex/state_5.sqlite "select rollout_path from threads where id='$ID'") && cp "$p" /tmp/seance-measure/
codex delete $ID
sqlite3 ~/.codex/state_5.sqlite "select count(*) from threads where id='$ID'"   # whether the row was deleted
cp /tmp/seance-measure/$(basename "$p") "$p" && codex resume $ID   # check visually that the TUI shows the previous conversation, then exit
```
Expected: `CODEX_RESTORE=yes` if the previous conversation shows up, `CODEX_RESTORE=no` if it says "not found"

- [ ] **Step 5: Record results and commit**

In `docs/measurements.md`, write `APPEND_ONLY=yes|no`, `CLAUDE_RESTORE=yes|no`, `CODEX_RESTORE=yes|no`, each with a one-line justification. If `CLAUDE_RESTORE=no`, tell the user before starting Task 9 (the differentiator disappears).

Open a PR with `docs/measurements.md` from `docs/<issue>-measurements` (see CONTRIBUTING.md).

---

### Task 1: Project skeleton + source config and enumeration

**Files:**
- Create: `go.mod`, `.gitignore`, `cmd/seance/main.go`, `internal/source/source.go`, `internal/source/config.go`
- Test: `internal/source/source_test.go`

**Interfaces:**
- Produces:
  - `type Harness string`; `const Claude Harness = "claude"`, `Codex Harness = "codex"`
  - `type Config struct { ClaudeRoot, CodexRoot, DataDir string }` (JSON tags `claude_root`, `codex_root`, `data_dir`). `ClaudeRoot` is the `projects` folder itself
  - `func DefaultConfig() (Config, error)` — `<it>/projects` if `CLAUDE_CONFIG_DIR` is set, otherwise `~/.claude/projects`; `CODEX_HOME` if set, otherwise `~/.codex`; `DataDir = ~/Library/Application Support/seance`
  - `func LoadConfig(dataDir string) (Config, error)` — wraps `os.ErrNotExist` if `config.json` is missing
  - `func (c Config) Save() error`
  - `func (c Config) Root(h Harness) string`
  - `type File struct { Harness Harness; Rel, Abs string }` (`Rel` is relative to the harness root, `/`-separated)
  - `func Enumerate(c Config) ([]File, error)`
  - `func (c Config) BackupPath(h Harness, rel string) string` → `DataDir/backups/<h>/<rel>`
  - `func IsBackupArtifact(name string) bool` — true if the name contains `.prev-` or `.tmp-`
- `cmd/seance/main.go`: dispatch subcommands on `os.Args[1]`; unknown commands print usage and exit 2. Only the dispatch skeleton in this task

- [ ] **Step 1: Write the failing tests**

```go
func TestEnumerate(t *testing.T) {
	c := tempConfig(t) // claude/, codex/, data/ under t.TempDir()
	touch(t, c.ClaudeRoot, "-Users-me-app/aaa.jsonl")
	touch(t, c.ClaudeRoot, "-Users-me-app/aaa/subagents/agent-1.jsonl")
	touch(t, c.ClaudeRoot, "-Users-me-app/notes.txt")
	touch(t, c.CodexRoot, "sessions/2026/11/12/rollout-2026-11-12T17-02-36-x.jsonl")
	touch(t, c.CodexRoot, "sessions/2026/05/04/rollout-2026-05-04T01-00-00-y.jsonl.zst")
	touch(t, c.CodexRoot, "archived_sessions/rollout-2026-10-01T00-00-00-z.jsonl")
	touch(t, c.CodexRoot, "history.jsonl")
	symlink(t, c.ClaudeRoot, "-Users-me-app/link.jsonl")
	got := rels(Enumerate(c)) // "claude:<rel>", sorted
	want := []string{
		"claude:-Users-me-app/aaa.jsonl",
		"claude:-Users-me-app/aaa/subagents/agent-1.jsonl",
		"codex:archived_sessions/rollout-2026-10-01T00-00-00-z.jsonl",
		"codex:sessions/2026/05/04/rollout-2026-05-04T01-00-00-y.jsonl.zst",
		"codex:sessions/2026/11/12/rollout-2026-11-12T17-02-36-x.jsonl",
	}
	// assert got == want
}
func TestEnumerate_SkipsArtifacts(t *testing.T) // excluded even if the source has aaa.jsonl.prev-20261117T000000-1
func TestDefaultConfig_Env(t *testing.T)        // t.Setenv("CODEX_HOME","/x") → CodexRoot=="/x"; CLAUDE_CONFIG_DIR="/y" → ClaudeRoot=="/y/projects"
func TestConfig_SaveLoad(t *testing.T)          // after Save, LoadConfig(DataDir) == original
```

- [ ] **Step 2: Verify failure** — Run: `go test ./internal/source/` / Expected: FAIL (compile error)

- [ ] **Step 3: Implement** — `Enumerate` uses `filepath.WalkDir`, skips entries where `d.Type()&fs.ModeSymlink != 0`, and returns an empty result for a harness whose root is missing (not an error). Codex pattern: under `sessions/`, names starting with `rollout-` and ending in `.jsonl` or `.jsonl.zst`; the same rule directly under `archived_sessions/`. Add `/seance`, `/dist/` to `.gitignore`

- [ ] **Step 4: Verify pass** — Run: `go test ./internal/source/` / Expected: PASS

- [ ] **Step 5: Commit** — `git add -A && git commit -m "feat: source config and session file enumeration"`

---

### Task 2: Backup — sync a single file

Exactly the spec section 7 "single file handling rules".

**Files:**
- Create: `internal/backup/syncfile.go`
- Test: `internal/backup/syncfile_test.go`

**Interfaces:**
- Produces:
  - `type Action string`; `const None Action = "none"`, `Copy = "copy"`, `Compress = "compress"`, `Append = "append"`, `Generation = "generation"`
  - `func SyncFile(src, dst string) (Action, error)` — `dst` is always the raw path; SyncFile itself decides whether `dst` or `dst + ".gz"` is the current backup
  - `var ErrLowDisk = errors.New("not enough free disk space")` — returned (backup untouched) when a whole-file write would leave less than `minFreeBytes` free
  - `var minFreeBytes int64 = 1 << 30` — the write floor; separate from the 10GB `warnFreeBytes` warning
  - `const coldAfter = 7 * 24 * time.Hour`
  - `const edgeSize = 4096`
  - `func prevName(dst string, now time.Time, n int) string` → `dst + ".prev-" + now.Format("20060102T150405") + "-" + strconv.Itoa(n)`

- [ ] **Step 1: Write the failing tests** (end each test with `assertPreserved(t, dir, oldBytes)`: one of `dst`, `dst.gz`, `dst.prev-*`, `dst.gz.prev-*` — read through `gzip` where compressed — is exactly equal to the previous backup bytes)

```go
func TestSyncFile_NewFile(t *testing.T)            // no dst → Copy, dst==src
func TestSyncFile_Append(t *testing.T)             // append lines to src → Append, dst==src, no prev file
func TestSyncFile_NoChange(t *testing.T)           // second call → None
func TestSyncFile_PartialLineThenRest(t *testing.T) {
	// src="a\n{\"x\":" → SyncFile → append "1}\n" to src → SyncFile
	// result: second Action==Append, dst bytes == src bytes
}
func TestSyncFile_Shrunk(t *testing.T)             // replace src with shorter content → Generation, dst==new src, 1 prev == old backup
func TestSyncFile_HeadChanged(t *testing.T)        // after backing up a 10KB src, change only the first byte and append 1 line → Generation
func TestSyncFile_TailChanged(t *testing.T)        // after backing up a 10KB src, change the last 100 bytes keeping the size + append 1 line → Generation
func TestSyncFile_ZstChanged(t *testing.T)         // x.jsonl.zst content changed (same size) → Generation; None if unchanged
func TestSyncFile_GenerationNameCollision(t *testing.T) {
	// two Generations in the same second (two shrinks) → 2 prev files (-1, -2), each preserving its own old content
}
func TestSyncFile_SrcVanished(t *testing.T)        // no src → returns an error, dst unchanged
func TestSyncFile_ColdCompressed(t *testing.T)     // src mtime set 8 days back (os.Chtimes) → Compress, dst absent, gunzip(dst.gz)==src, header comment matches the format
func TestSyncFile_ColdNoChange(t *testing.T)       // second call on the same cold src → None
func TestSyncFile_ColdResumed(t *testing.T)        // after Compress, append to src → Generation, dst==src, dst.gz gone, exactly one dst.gz.prev-* whose bytes == the old dst.gz
func TestSyncFile_ColdResumedInterrupted(t *testing.T) // hook `afterRename` fails the run after dst is renamed into place → dst==src and dst.gz both exist; next call → None, dst.gz name gone, one dst.gz.prev-*
func TestSyncFile_BadGzHeader(t *testing.T)        // dst.gz whose header comment is missing → Generation (treated as mismatch), old .gz kept as .gz.prev-*
func TestSyncFile_ColdZstNotGzipped(t *testing.T)  // cold x.jsonl.zst → Copy, raw dst, no .gz
func TestSyncFile_LowDisk(t *testing.T)            // minFreeBytes = 1 << 62 → new file in a new subfolder returns ErrLowDisk, no dst/dst.gz/tmp left; a resumed cold file (dst.gz + grown src) and a shrunk raw file both return ErrLowDisk with the backup unchanged and no .prev; an Append still succeeds
```
(`TestMain` sets `minFreeBytes = 0` and `warnFreeBytes = 0` so the host's free disk never changes results; tests that need the guard raise it and restore it with `t.Cleanup`. Test seam: `var afterRename = func() error { return nil }`)

- [ ] **Step 2: Verify failure** — Run: `go test ./internal/backup/ -run SyncFile` / Expected: FAIL

- [ ] **Step 3: Implement** — Decision order follows the spec section 7 diagram. Compare dst's `[0, min(edgeSize,dstSize))` and `[max(0,dstSize-edgeSize), dstSize)` with the same offsets in src using `bytes.Equal`. For `.zst` (name ends in `.zst`), a size difference or a difference in the head or tail window means Generation. Generation preservation: starting at n=1, if `os.Link(dst, prevName(...))` returns `os.IsExist`, retry with n++ → then do a full copy. Full copy: write to `dst + ".tmp-" + pid`, `Sync()`, then `os.Rename`. Append: open with `O_APPEND|O_WRONLY`, `io.CopyN(f, srcAt(dstSize), srcSize-dstSize)`, then `Sync()`. Measure the src size only once at the start. Parent folders via `os.MkdirAll(…, 0o700)`. Compression: if neither `dst` nor `dst.gz` exists, the name does not end in `.zst`, and `time.Since(mtime) > coldAfter`, gzip into `dst.gz.tmp-<pid>` with the header comment set, fsync, rename. If only `dst.gz` exists, read just its header (`gzip.NewReader(f).Header.Comment`) and compare against src; a read error or malformed comment is a mismatch. On mismatch: link it to `prevName(dst+".gz", …)`, full-copy raw to `dst` (tmp, fsync, rename), call `afterRename()`, then `os.Remove(dst + ".gz")`. If both `dst` and `dst.gz` exist, `dst` is current: ensure some `dst.gz.prev-*` is `os.SameFile` with `dst.gz` (link one if not), remove the `dst.gz` name, then continue with the raw rules. Free-space guard before every whole-file write, after `MkdirAll` of the parent: `syscall.Statfs(filepath.Dir(dst))`, `Bavail*uint64(Bsize) < uint64(srcSize) + uint64(minFreeBytes)` → `ErrLowDisk` (written as an addition so it cannot underflow), checked before any link, remove, or tmp write so a skipped file leaves the existing backup untouched

- [ ] **Step 4: Verify pass** — Run: `go test ./internal/backup/ -run SyncFile -v` / Expected: 17 PASS

- [ ] **Step 5: Commit** — `git commit -am "feat: per-file incremental backup with generation preservation"` (`git add` new files first)

---

### Task 3: Backup — full run + `seance sync` (backup only)

**Files:**
- Create: `internal/backup/run.go`, `cmd/seance/sync.go`
- Modify: `cmd/seance/main.go` (add `sync` to dispatch)
- Test: `internal/backup/run_test.go`

**Interfaces:**
- Consumes: `source.Enumerate`, `source.Config.BackupPath`, `SyncFile`
- Produces:
  - `type Report struct { Files, Copied, Compressed, Appended, Generations, Skipped, Errors int; Warnings []string; StartedAt, FinishedAt time.Time }` — `Skipped` counts `ErrLowDisk` files, not errors; they produce a single warning line with the count
  - `var ErrLocked = errors.New("another sync is running")`
  - `func Run(c source.Config, log io.Writer) (Report, error)`
  - `cmd/seance`: `func runSync(args []string) int` — load config (`DefaultConfig` if missing) → `backup.Run` → (index update added in Task 7) → save the Report to `DataDir/last_sync.json`. On `ErrLocked`, print a one-line message and exit 0
  - Log: if `logs/sync.log` exceeds 10MB, rename it to `sync.log.1` at startup (an existing `.1` is replaced — logs are not backup data)

- [ ] **Step 1: Write the failing tests**

```go
func TestRun_BacksUpBoth(t *testing.T)   // 1 claude + 1 codex → Report.Copied==2, identical bytes at the backup paths
func TestRun_MissingRoot(t *testing.T)   // CodexRoot is a nonexistent path → err==nil, only claude backed up
func TestRun_FileErrorContinues(t *testing.T) // chmod 000 one source file → Errors==1, the rest backed up, err==nil
func TestRun_Locked(t *testing.T)        // Run while the test holds the flock on backups/.lock → ErrLocked
func TestRun_GenerationWarning(t *testing.T) // Run while shrinking the same file 11 times → Warnings contains that file path
func TestRun_FreeSpaceWarning(t *testing.T) // warnFreeBytes = 1 << 62 → exactly one low-free-space warning, files still backed up
func TestRun_LowDiskSkips(t *testing.T)     // minFreeBytes = 1 << 62 → Skipped==2, Errors==0, err==nil, exactly one warning line containing "2"
```
(`warnFreeBytes` is 0 for every other test via Task 2's `TestMain`; `TestRun_BacksUpBoth` also asserts `len(Warnings)==0`)

- [ ] **Step 2: Verify failure** — Run: `go test ./internal/backup/ -run Run` / Expected: FAIL

- [ ] **Step 3: Implement** — For the lock, open `backups/.lock` and call `syscall.Flock(fd, LOCK_EX|LOCK_NB)`; on `EWOULDBLOCK`, return `ErrLocked`. Per-file errors write one line to `log` and do `Errors++`; `ErrLowDisk` does `Skipped++` instead, and one warning line with the count is added at the end if `Skipped > 0`. Warning aggregation after finishing: (1) read free space with `syscall.Statfs(c.DataDir)` as `s.Bavail * uint64(s.Bsize)` and warn if it is below `uint64(warnFreeBytes)` (a `Statfs` error is one line in `log`, and the run continues); (2) WalkDir `backups/` and count `.prev-` files per backup file (`x.jsonl.prev-*` and `x.jsonl.gz.prev-*` both count for `x.jsonl`)

- [ ] **Step 4: Pass + measure on a real Mac**

Run: `go test ./internal/backup/ -v` / Expected: PASS
Run: `go build -o seance ./cmd/seance && ./seance sync && time ./seance sync` / Expected: second run `Copied=0 Appended≈0`; record the elapsed time in `docs/measurements.md` (spec expects tens of ms)
Run: `diff <(cd ~/.claude/projects && find . -name '*.jsonl' | sort) <(cd ~/Library/Application\ Support/seance/backups/claude && find . \( -name '*.jsonl' -o -name '*.jsonl.gz' \) | sed 's/\.gz$//' | sort)` / Expected: no differences. Record only the ratio `du` of `backups/claude` ÷ `du` of the source in `docs/measurements.md` (no absolute sizes: privacy rule)

- [ ] **Step 5: Commit** — `git add -A && git commit -m "feat: seance sync backup run"`

---

### Task 4: `seance install` / `seance uninstall` (launchd)

**Files:**
- Create: `cmd/seance/launchd.go`
- Modify: `cmd/seance/main.go`
- Test: `cmd/seance/launchd_test.go`

**Interfaces:**
- Consumes: `source.DefaultConfig`, `Config.Save`, `runSync`
- Produces:
  - `const launchdLabel = "local.seance.sync"`
  - `func plist(exe, dataDir string) string` — `Label`, `ProgramArguments=[exe, "sync"]`, `StartInterval=300`, `RunAtLoad=true`, `StandardOutPath`/`StandardErrorPath = dataDir/logs/sync.log`
  - `func runInstall(args []string) int` — `DefaultConfig()` (fix paths from the current shell environment) → `Save()` → `os.Executable()`+`filepath.EvalSymlinks` → write plist → `launchctl bootout gui/<uid>/local.seance.sync` (ignore failure) → `launchctl bootstrap gui/<uid> <plist>` → first `runSync`
  - `func runUninstall(args []string) int` — `bootout` + delete plist. Does not delete backups; only prints the data folder path

- [ ] **Step 1: Failing test**

```go
func TestPlist(t *testing.T) {
	p := plist("/usr/local/bin/seance", "/Users/me/Library/Application Support/seance")
	// contains: "<string>local.seance.sync</string>", "<string>/usr/local/bin/seance</string>", "<string>sync</string>",
	// "<key>StartInterval</key>\n\t<integer>300</integer>", "<key>RunAtLoad</key>\n\t<true/>",
	// "/Users/me/Library/Application Support/seance/logs/sync.log"
	// & < > in paths are XML-escaped (exe="/a&b/seance" → "/a&amp;b/seance")
}
```

- [ ] **Step 2: Verify failure** — Run: `go test ./cmd/seance/ -run Plist` / Expected: FAIL

- [ ] **Step 3: Implement** — Escape strings with `xml.EscapeText` from `encoding/xml`

- [ ] **Step 4: Pass + verify a real install**

Run: `go test ./cmd/seance/` / Expected: PASS
Run: `go build -o seance ./cmd/seance && ./seance install && launchctl print gui/$(id -u)/local.seance.sync | grep -E "state|run interval"` / Expected: `run interval = 300 seconds`
Run (after 5 minutes): `tail -3 ~/Library/Application\ Support/seance/logs/sync.log` / Expected: a new run entry

- [ ] **Step 5: Commit** — `git add -A && git commit -m "feat: launchd install and uninstall"`

---

### Task 5: Claude parser

**Files:**
- Create: `internal/parse/parse.go` (shared), `internal/parse/claude.go`
- Test: `internal/parse/claude_test.go`, `internal/parse/testdata/claude_basic.jsonl` (synthetic)

**Interfaces:**
- Produces:
  - `type Message struct { Role, Text, Time string }` (Role is `"user"` | `"assistant"`)
  - `type Session struct { NativeID, ParentID, CWD, Title, StartedAt, LastActivity, HistoryMode string; Messages []Message; BadLines, ResponseItems int }`
  - `func Claude(r io.Reader) (Session, error)` — `NativeID` = first `sessionId`. If `Title` is empty, `FallbackTitle(StartedAt)`
  - `func Title(text string) string` — trim leading/trailing whitespace, first line, truncate past 60 runes and append `…`
  - `func FallbackTitle(startedAt string) string` — parse RFC3339 → local time `"Session 2006-01-02 15:04"`; `"Session"` if parsing fails
  - `func eachLine(r io.Reader, fn func(line []byte) bool) (bad int, err error)` — `bufio.Reader.ReadBytes('\n')`; bad++ when `fn` returns false (JSON failure)

- [ ] **Step 1: Failing tests** — `testdata/claude_basic.jsonl` is 6 lines modeled on the field structure in spec section 1: line 1 `type:"user"` + `isMeta:true`, line 2 a `<command-name>` wrapper user, line 3 a real user (content string `"백업 엔진 오프셋 처리 설계해줘"`, `cwd:"/Users/me/work/tool/call"`, `timestamp:"2026-01-02T01:02:03Z"`), line 4 assistant (content array: `thinking` + `text:"좋습니다"` + `tool_use`), line 5 user (only a `tool_result` block), line 6 a truncated line `{"type":"assist`

```go
func TestClaude_Basic(t *testing.T) {
	s := mustParse(t, "claude_basic.jsonl")
	// s.CWD == "/Users/me/work/tool/call"; s.Title == "백업 엔진 오프셋 처리 설계해줘"
	// s.StartedAt == first line timestamp; len(s.Messages) == 2 (user 1, assistant "좋습니다")
	// s.BadLines == 1
}
func TestClaude_HugeAndBrokenLines(t *testing.T) {
	// a user line whose text is a 5MB base64 string + "\xff\xfe garbage\n" + "not json\n" + a valid assistant line
	// err==nil, BadLines==2, the valid line's text is in Messages
}
func TestTitle(t *testing.T)         // 61 chars → 60 chars+"…"; "  첫줄\n둘째" → "첫줄"
func TestFallbackTitle(t *testing.T) // fixed TZ (t.Setenv("TZ","Asia/Seoul")) "2026-11-16T05:03:00Z" → "Session 2026-11-16 14:03"
```

- [ ] **Step 2: Verify failure** — Run: `go test ./internal/parse/ -run 'Claude|Title'` / Expected: FAIL

- [ ] **Step 3: Implement** — The line struct has only `type, isMeta, sessionId, cwd, timestamp, message{role, content json.RawMessage}`. If content is a string, use it as-is; if it is an array, concatenate only the `text` of `type=="text"` blocks. Excluded from title candidates: `isMeta` is true, or the text starts with `<command-`, `<local-command-`, `<system-reminder>`, `Caveat:`. Extend this list using the Task 0 corpus (spec section 17)

- [ ] **Step 4: Pass + real corpus regression**

Run: `go test ./internal/parse/ -v` / Expected: PASS
Run: `go test ./internal/parse/ -run Corpus -corpus ~/.claude/projects` (a test that takes it via `flag`; Skip without the flag) / Expected: 0 parse errors across all files; prints the total `BadLines` and the fallback title ratio. If the fallback ratio exceeds 10%, extend the exclusion list

- [ ] **Step 5: Commit** — `git add -A && git commit -m "feat: Claude session parser"`

---

### Task 6: Codex parser + reading the Codex state DB

**Files:**
- Create: `internal/parse/codex.go`, `internal/parse/codexstate.go`
- Test: `internal/parse/codex_test.go`, `internal/parse/testdata/codex_basic.jsonl`

**Interfaces:**
- Consumes: `eachLine`, `Title`, `FallbackTitle`, `Session`
- Produces:
  - `func Codex(r io.Reader) (Session, error)` — `NativeID`=`session_meta.payload.id`, `ParentID`=`parent_thread_id`, `CWD`, `StartedAt`=`payload.timestamp`, `HistoryMode`, `ResponseItems` = number of `response_item` lines
  - `type Thread struct { ID, Title, FirstUserMessage, CWD, RolloutPath string }`
  - `func CodexThreads(codexRoot string) (map[string]Thread, error)` — opens the `state_*.sqlite` with the largest N as `file:<path>?mode=ro` (now a temp copy, #48) and reads `threads`. If the file or column is missing, empty map + nil (fallback)
  - `func CodexHistoryItems(codexRoot string) (map[string]int, error)` — counts `thread_items` per `thread_id` in `thread_history_1.sqlite` (largest N, same approach). Empty map if missing

- [ ] **Step 1: Failing tests** — `codex_basic.jsonl`: `session_meta` (id `T1`, session_id `T1`, cwd `/Users/me/app`, history_mode `paginated`), `turn_context`, user `response_item` (content with an `<environment_context>…</environment_context>` block + `input_text:"로그인 버그 고쳐줘"`), assistant `response_item` (`output_text:"수정했습니다"`), `event_msg`, unknown type `{"type":"future_thing"}`

```go
func TestCodex_Basic(t *testing.T) {
	// NativeID=="T1", ParentID=="", CWD=="/Users/me/app", HistoryMode=="paginated"
	// Title=="로그인 버그 고쳐줘" (environment_context removed), 2 Messages, ResponseItems==2, BadLines==0
}
func TestCodex_Subagent(t *testing.T)     // session_meta with parent_thread_id:"T1", id:"T2" → NativeID=="T2", ParentID=="T1"
func TestCodex_OnlyMachineBlocks(t *testing.T) // user message is only machine blocks → excluded from Messages, Title falls back
func TestCodexThreads(t *testing.T) {
	// create state_4.sqlite (A in threads) and state_5.sqlite (B in threads) in t.TempDir() → only B in the result
	// folder without state files → empty map, err==nil
}
func TestCodexHistoryItems(t *testing.T)  // 3 rows for T1 in thread_items → map["T1"]==3
```

- [ ] **Step 2: Verify failure** — Run: `go test ./internal/parse/ -run Codex` / Expected: FAIL

- [ ] **Step 3: Implement** — `go get modernc.org/sqlite`. Machine block removal: remove `<tag>…</tag>` pairs such as `<environment_context>`, `<user_instructions>`, `<permissions instructions>` with a regex, and drop the message if only whitespace remains (extend the list using the corpus). `.zst` never reaches this parser (Task 7 filters it out)

- [ ] **Step 4: Pass + corpus** — Run: `go test ./internal/parse/ -v` / Expected: PASS. Run: `go test ./internal/parse/ -run Corpus -codex ~/.codex` / Expected: 0 parse errors overall

- [ ] **Step 5: Commit** — `git add -A && git commit -m "feat: Codex parser and state DB reading"`

---

### Task 7: Index update + `seance reindex` + wiring into sync

Based on the spec section 8 schema. Changes: add a `backup_path UNINDEXED` column to `fts` (for per-file deletion), add `history_mode TEXT` and `response_items INTEGER` to `sessions` (for detecting source-of-truth drift).

**Files:**
- Create: `internal/index/db.go` (Open, schema), `internal/index/update.go`
- Modify: `cmd/seance/sync.go`, `cmd/seance/main.go` (`reindex`), `internal/source/backupfile.go` (fill the stubs)
- Test: `internal/index/update_test.go`, `internal/source/backupfile_test.go`

**Interfaces:**
- Produces (in `internal/source`, skeleton stubs): `func OpenBackup(path string) (io.ReadCloser, error)` — opens a backup, decompressing when the first two bytes are the gzip magic `1f 8b` (covers `.gz` and `.gz.prev-*`); `func SourceRel(backupRel string) string` — strips a trailing `.gz`. Tests in `internal/source`: `TestOpenBackup_RawAndGz`, `TestSourceRel`
- Consumes: `source.Config`, `source.IsBackupArtifact`, `parse.Claude`, `parse.Codex`, `parse.CodexThreads`, `parse.CodexHistoryItems`
- Produces:
  - `type DB struct{ *sql.DB }`; `func Open(path string) (*DB, error)` — creates the schema, `PRAGMA journal_mode=WAL`
  - `type UpdateReport struct { Parsed, Failed int; Warnings []string }`
  - `func (db *DB) Update(c source.Config, log io.Writer) (UpdateReport, error)`
  - `func (db *DB) Reset() error` — empties `files`, `sessions`, `fts`
  - `type SessionRow struct { Key, Harness, NativeID, ParentKey, Title, CWD, StartedAt, LastActivity, PrimaryBackup, MissingSince string; SourcePresent bool }`
  - `type FileRow struct { BackupPath, SourcePath string }`

Update algorithm:
1. WalkDir `backups/`, excluding `IsBackupArtifact` and `.lock`, and skipping `x.gz` when `x` also exists. Reparse each file whose current size ≠ `files.parsed_size` (or that has no row), reading through `source.OpenBackup`. **Every name-derived rule below (source path, session key, subagent pattern, `.zst`↔`.jsonl` match) uses `source.SourceRel` of the backup path.** Delete `files` and `fts` rows whose backup path was not seen in this walk, and sessions left with no files — but if WalkDir reported any error, delete nothing this run
2. Do not parse `.zst`; set `parse_error='zst'`, and set `session_key` to the key of the `.jsonl` backup with the same name if one exists, otherwise NULL
3. Session key: if the Claude path is `<proj>/<uuid>/subagents/<f>.jsonl`, `claude-sub:<rel>` (parent `claude:<uuid>`), otherwise `claude:<file name stem>`. Codex is `codex:<NativeID>`, with parent `codex:<ParentID>` if `ParentID` is set
4. Reparsed files: `DELETE FROM fts WHERE backup_path=?`, then insert Messages and upsert `files`
5. Recompute session rows (only keys changed this run): for Codex, title and cwd come from `CodexThreads` `Title` → `Title(FirstUserMessage)` → parser value, in that order; `primary_backup` is the file whose `files.source_path` equals `threads.rollout_path` → otherwise the file with the most parsed messages
6. Recompute `source_present` for all sessions: true if `os.Stat` succeeds on any of the `source_path`s of its files. For Codex, also check the alternate paths `.jsonl`↔`.jsonl.zst` and `sessions/…`↔`archived_sessions/<basename>`. At the moment it goes 1→0, `source_missing_since=now`; on 0→1, NULL
7. Warnings: for each session with `history_mode='paginated'` AND `response_items=0` AND `CodexHistoryItems[native_id]>0`, `"codex source-of-truth drift suspected: <id>"`

- [ ] **Step 1: Failing tests** (helper `setup(t)` places fixtures directly in a temporary Config + backup folder)

```go
func TestUpdate_ClaudeSessionAndSubagent(t *testing.T) // main session + 1 subagent → 2 sessions rows, sub ParentKey=="claude:<uuid>"
func TestUpdate_OnlyChangedReparsed(t *testing.T)      // second Update → Parsed==0; after appending a line to the backup → Parsed==1
func TestUpdate_ParseFailureKeepsGoing(t *testing.T)   // 1 fully broken file + 1 valid → err==nil, Failed==1, 1 valid session row, broken file has session_key NULL in files + parse_error="no session id"
func TestUpdate_SourceMissing(t *testing.T)            // delete source → SourcePresent=false, MissingSince!=""; restore source → true, MissingSince==""
func TestUpdate_CodexArchiveMoveNotDeleted(t *testing.T) // backups have both sessions/… and archived_sessions/…, source has only archived → 1 session, SourcePresent=true
func TestUpdate_CodexThreadsTitle(t *testing.T)        // state_5.sqlite threads.title="스레드 제목" → Title=="스레드 제목"
func TestUpdate_ZstNotParsed(t *testing.T)             // .zst backup → files.parse_error=="zst", err==nil
func TestUpdate_GzBackup(t *testing.T)                 // <uuid>.jsonl.gz backup → Key=="claude:<uuid>", searchable, source_path ends in .jsonl; replace with raw <uuid>.jsonl + .gz.prev-* → same Key, PrimaryBackup is the raw path, 1 files row
func TestUpdate_GzSubagent(t *testing.T)               // <proj>/<uuid>/subagents/agent-1.jsonl.gz → ParentKey=="claude:<uuid>"
func TestUpdate_RawAndGzBoth(t *testing.T)             // x.jsonl and x.jsonl.gz both present → only x.jsonl indexed
func TestUpdate_PaginatedDriftWarning(t *testing.T)    // paginated rollout with 0 response_items + 3 thread_items rows → 1 Warning
func TestReset_ThenUpdateRebuilds(t *testing.T)        // Update after Reset → same session count
```

- [ ] **Step 2: Verify failure** — Run: `go test ./internal/index/` / Expected: FAIL

- [ ] **Step 3: Implement** — In `runSync`, after `backup.Run`, `index.Open(DataDir/state.db)` → `Update`. **Index errors are only logged and do not affect the sync exit code** (0 if the backup succeeded). `seance reindex` = `Reset` + `Update`

- [ ] **Step 4: Pass + real data** — Run: `go test ./internal/index/ -v` / Expected: PASS. Run: `go build -o seance ./cmd/seance && ./seance reindex && sqlite3 ~/Library/Application\ Support/seance/state.db "select harness,count(*),sum(parent_key is not null) from sessions group by 1"` / Expected: claude and codex rows; subagent count matches the Task 0 observation (about 80%)

- [ ] **Step 5: Commit** — `git add -A && git commit -m "feat: session index and reindex"`

---

### Task 8: Queries — `seance list` / `seance search` / `seance show`

**Files:**
- Create: `internal/index/query.go`, `cmd/seance/query.go`
- Modify: `cmd/seance/main.go`
- Test: `internal/index/query_test.go`

**Interfaces:**
- Consumes: `DB`, `SessionRow`, `FileRow`, `parse.Claude`/`parse.Codex` (reparse for show)
- Produces:
  - `type ListFilter struct { Project, Harness string; DeletedOnly, IncludeSub bool }`
  - `func (db *DB) List(f ListFilter) ([]SessionRow, error)` — excludes subagents by default, `last_activity DESC`
  - `type Hit struct { Session SessionRow; Snippet string }`
  - `func (db *DB) Search(q string, limit int) ([]Hit, error)` — subagent matches are lifted to the parent session, one hit per session
  - `var ErrNotFound`, `type AmbiguousError struct{ Candidates []SessionRow }`
  - `func (db *DB) Resolve(prefix string) (SessionRow, error)` — `native_id` prefix; error if shorter than 8 characters
  - `func (db *DB) Session(key string) (SessionRow, error)`, `func (db *DB) Children(key string) ([]SessionRow, error)`, `func (db *DB) Files(key string) ([]FileRow, error)`
  - CLI one-line output format: `<first 8 chars of native_id>  <harness>  <last_activity date>  <⚠deleted|blank>  <title>  <cwd>`. `show` reparses `primary_backup` (opened with `source.OpenBackup`) and prints `[role] time\ntext\n` in order

- [ ] **Step 1: Failing tests** (DB with 3 fixture sessions loaded via Update)

```go
func TestList_DefaultsExcludeSubagents(t *testing.T)
func TestList_DeletedOnly(t *testing.T)
func TestList_Project(t *testing.T)                 // Project=="/Users/me/app" → only that cwd
func TestSearch_Korean(t *testing.T)               // "오프셋 처리" → 1 hit for that session, Snippet contains "오프셋"
func TestSearch_TwoRuneKorean(t *testing.T)        // "백업" → match (LIKE fallback)
func TestSearch_SpecialChars(t *testing.T)         // `"`, `a*`, `-x`, `foo:bar`, `AND`, `(` each → err==nil
func TestSearch_SubagentHitShowsParent(t *testing.T) // word only in a subagent → Hit.Session.Key == parent key
func TestShow_GzBackup(t *testing.T)                  // primary backup is .gz → show prints its messages
func TestResolve(t *testing.T)                      // 8-char prefix → session; 7 chars → error; prefix shared by two sessions → *AmbiguousError
```

- [ ] **Step 2: Verify failure** — Run: `go test ./internal/index/ -run 'List|Search|Resolve'` / Expected: FAIL

- [ ] **Step 3: Implement** — 3 runes or more: escape `"` in the query by doubling it and run `fts MATCH` as a `"<q>"` phrase query, `snippet(fts, 0, '[', ']', '…', 12)`, `ORDER BY bm25(fts)`. Fewer than 3 runes: `text LIKE '%'||?||'%' ESCAPE '\'` (escape `%`, `_`, `\`), and build the snippet in Go by cutting 30 runes on each side

- [ ] **Step 4: Pass + real check** — Run: `go test ./internal/index/ -v` / Expected: PASS. Run: `./seance list --deleted | head; ./seance search 백업 | head -3` / Expected: results printed, no errors

- [ ] **Step 5: Commit** — `git add -A && git commit -m "feat: list/search/show"`

---

### Task 9: resume + restore

Spec section 10. Pin the Task 0 `CODEX_RESTORE` value as `const codexRestoreSupported = <true|false>` in `internal/restore/restore.go`, with a comment citing `docs/measurements.md` as the basis.

**Files:**
- Create: `internal/restore/resume.go`, `internal/restore/restore.go`, `cmd/seance/restore.go`
- Modify: `cmd/seance/main.go`
- Test: `internal/restore/restore_test.go`

**Interfaces:**
- Consumes: `index.DB.Resolve`, `Session`, `Children`, `Files`, `source.Config`
- Produces:
  - `func Command(s index.SessionRow) []string` — claude `["claude","--resume",id]`, codex `["codex","resume",id]`
  - `func ShellLine(s index.SessionRow) string` — `cd '<cwd>' && <command>`, single quotes escaped as `'\''`
  - `var ErrSourcePresent`, `var ErrUnsupported`
  - `type Result struct { Restored, Skipped []string; ResumeLine string }`
  - `func CanRestore(s index.SessionRow) bool` — `!SourcePresent && (harness=="claude" || codexRestoreSupported)`
  - `func Restore(db *index.DB, c source.Config, key string) (Result, error)`
  - CLI: `seance resume <key>` — source present + cwd exists → `os.Chdir`+`syscall.Exec` (found via `exec.LookPath`); cwd missing → print `ShellLine` + the reason. Source missing → point to `seance restore <key>`. `seance restore <key>` → print the Result

Restore target files: the session's own `Files` + for Claude, the `Files` of its `Children`. For each file: source path exists → `Skipped`. If the main session file exists → `ErrSourcePresent`. Writes follow spec section 10 rule 3 (tmp in the same folder, reading the backup through `source.OpenBackup` → fsync → `os.Link(tmp, target)` → delete tmp; if Link returns `IsExist`, Skipped). For Codex, only `primary_backup`, to its `source_path`.

- [ ] **Step 1: Failing tests**

```go
func TestShellLine_Quoting(t *testing.T) // cwd "/Users/me/my app/it's 한글" → "cd '/Users/me/my app/it'\\''s 한글' && claude --resume <id>"
func TestRestore_Claude(t *testing.T)    // Restore after deleting source + subagent → both files restored, bytes==backup, mtime near now, includes ResumeLine
func TestRestore_RefusesWhenPresent(t *testing.T) // source exists → ErrSourcePresent, source bytes unchanged
func TestRestore_SkipsExistingChild(t *testing.T) // main session missing + only one subagent exists → that one Skipped, content unchanged
func TestRestore_CreatesParentDirs(t *testing.T)  // whole project folder deleted → folder recreated, then restored
func TestRestore_RaceNoOverwrite(t *testing.T)    // test hook creates the target file right before Link → that file's content kept, Skipped
func TestRestore_GzBackup(t *testing.T)           // primary backup is x.jsonl.gz → restored file at the source path equals the decompressed bytes, no .gz suffix
func TestRestore_CodexUnsupported(t *testing.T)   // when codexRestoreSupported==false → ErrUnsupported (if true, this test verifies a successful restore instead)
```
(For `RaceNoOverwrite`, add a package variable `var beforeLink = func(path string) {}` and swap it in the test)

- [ ] **Step 2: Verify failure** — Run: `go test ./internal/restore/` / Expected: FAIL

- [ ] **Step 3: Implement** — Per the Interfaces above and spec section 10

- [ ] **Step 4: Pass + real check** — Run: `go test ./internal/restore/ -v` / Expected: PASS. Run (with the same throwaway Claude session as Task 0): `rm <session file> && ./seance sync && ./seance restore <first 8 chars of id> && claude -p "what did I ask?" --resume <id>` / Expected: a response that remembers the previous question

- [ ] **Step 5: Commit** — `git add -A && git commit -m "feat: resume and restore of deleted sessions"`

---

### Task 10: `seance doctor`

**Files:**
- Create: `cmd/seance/doctor.go`
- Modify: `cmd/seance/main.go`
- Test: `cmd/seance/doctor_test.go`

**Interfaces:**
- Consumes: `source.LoadConfig`, `backup.Report` (`last_sync.json`), `index.Open`, the warning computation logic in `DB.Update` — extract the warning computation from `internal/index/update.go` into `func (db *DB) Warnings(c source.Config) ([]string, error)` so Update and doctor share it
- Produces: `type check struct{ Name string; OK bool; Detail string }`; `func doctorChecks(c source.Config, now time.Time) []check`; `runDoctor` prints `✓/✗ name — detail`, exit 1 if any is ✗

Checks: config.json exists, ClaudeRoot and CodexRoot exist (if missing, not ✗ but ✓ with "not found (tool not used)"), DataDir is writable, launchd registration (`launchctl print gui/<uid>/local.seance.sync` exit 0), last sync within 15 minutes (`last_sync.json`), last sync `Errors==0`, 0 backup warnings, total size of `backups/` (doctor WalkDirs it and sums file sizes; always ✓, Detail is the size, information only), 0 Codex source-of-truth drift warnings.

- [ ] **Step 1: Failing tests**

```go
func TestDoctor_StaleSync(t *testing.T)   // last_sync.json FinishedAt = now-20m → that check OK==false
func TestDoctor_MissingCodexIsOK(t *testing.T) // CodexRoot missing → OK==true, Detail contains "not used"
func TestDoctor_Warnings(t *testing.T)    // last_sync.json with 1 Warning → that check OK==false
func TestDoctor_BackupSize(t *testing.T)  // 2 synthetic files under backups/ → that check OK==true, Detail contains their summed size
```
(For the launchd check, use `var launchctlPrint = func() error` and swap it in the test)

- [ ] **Step 2~4:** Run: `go test ./cmd/seance/ -run Doctor` FAIL → implement → PASS. Run: `./seance doctor` / Expected: all ✓ on a real Mac

- [ ] **Step 5: Commit** — `git add -A && git commit -m "feat: seance doctor"`

---

### Task 11: Web UI — `seance ui`

Spec section 12. Three screens, server-rendered, minimal JS.

**Files:**
- Create: `internal/web/server.go`, `internal/web/templates/{layout,list,search,session}.html`, `internal/web/static/app.js`, `cmd/seance/ui.go`
- Modify: `cmd/seance/main.go`
- Test: `internal/web/server_test.go`

**Interfaces:**
- Consumes: `index.DB.List/Search/Session/Children/Resolve`, `restore.ShellLine`, `restore.CanRestore`, `restore.Restore`, `parse.*` and `source.OpenBackup` (full transcript and raw view for detail)
- Produces:
  - `func Handler(db *index.DB, c source.Config, token string, host string) http.Handler`
  - Routes: `GET /` list (query `project`, `deleted=1`), `GET /search?q=`, `GET /s/{key}` detail, `POST /s/{key}/restore`
  - `cmd/seance`: `runUI` — `net.Listen("tcp","127.0.0.1:0")`, token = 16 bytes from `crypto/rand` as hex, `exec.Command("open", url)`, exit with Ctrl-C

Security rules: if `?t=<token>` on the first request matches, set an `HttpOnly; SameSite=Strict` cookie and redirect to the URL without the query. No token (query or cookie) → 403. On every request, `r.Host != host` (e.g. `127.0.0.1:53211`) → 403. `POST /restore` additionally requires the form's `token` field to match. Leave escaping to `html/template` auto-escaping and never convert to `template.HTML` (session transcripts are untrusted data).

Screens: the list has a cwd tree on the left (with session counts) and the selected session on the right. The detail view shows title, harness, cwd, time span, "⚠ source deleted (date)", [Copy resume command] (clipboard, `ShellLine`), [Restore] only when `CanRestore`, the user/assistant transcript (chronological, line breaks kept in `<pre>`), a collapsed subagent list, and links only if previous generations (`.prev-*`, including `.gz.prev-*`) exist; transcripts, raw views, and previous generations are all read through `source.OpenBackup`.

- [ ] **Step 1: Failing tests** (`httptest`, fixture DB)

```go
func TestUI_NoTokenForbidden(t *testing.T)     // GET / without token → 403
func TestUI_TokenSetsCookie(t *testing.T)      // GET /?t=<tok> → 302 + Set-Cookie; GET / with cookie → 200, contains session title
func TestUI_WrongHostForbidden(t *testing.T)   // Host: evil.com + cookie → 403
func TestUI_RestoreNeedsFormToken(t *testing.T) // POST restore with cookie only → 403; with form token → 303, file restored
func TestUI_EscapesTranscript(t *testing.T)    // "<script>alert(1)</script>" in transcript → response contains "&lt;script&gt;"
func TestUI_GzTranscriptAndPrevLink(t *testing.T) // .gz primary backup shows its transcript; a .gz.prev-* generation is linked and its raw view is decompressed text
func TestUI_RestoreButtonOnlyWhenDeleted(t *testing.T) // detail of a session whose source exists has no "Restore"
```

- [ ] **Step 2~4:** Run: `go test ./internal/web/` FAIL → implement (embed templates and static with `embed.FS`) → PASS. Run: `./seance ui` / Expected: browser opens and list, search, detail, and copy button work (check visually)

- [ ] **Step 5: Commit** — `git add -A && git commit -m "feat: local web UI"`

---

### Task 12: Distribution scripts

**Files:**
- Create: `scripts/build.sh`, `scripts/install.sh`, `README.md`

- [ ] **Step 1: `scripts/build.sh`** — for each of `GOOS=darwin GOARCH=arm64` and `amd64`, `go build -trimpath -ldflags "-s -w" -o dist/seance-darwin-<arch> ./cmd/seance`

- [ ] **Step 2: `scripts/install.sh`** — pick the architecture with `uname -m` → copy `seance-darwin-<arch>` from the same folder to `~/.local/bin/seance` (create the folder if missing) → `xattr -d com.apple.quarantine` (ignore failure) → `chmod +x` → `~/.local/bin/seance install` → if `~/.local/bin` is not on PATH, print a one-line hint on how to add it. Download location to be decided once the distribution channel is chosen (this task works from local files)

- [ ] **Step 3: README** — 3-line install, `seance` command list (spec section 11, excluding `activate`), data folder location, uninstall steps (`seance uninstall`, then delete the data folder manually), handling the Gatekeeper warning

- [ ] **Step 4: Verify** — Run: `./scripts/build.sh && file dist/*` / Expected: `Mach-O 64-bit executable arm64`, `… x86_64`. Run: `seance uninstall && ./scripts/install.sh && seance doctor` / Expected: all ✓

- [ ] **Step 5: Commit** — `git add -A && git commit -m "chore: build and install scripts"`
