# Compact Idle Raw Backups Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `seance sync` replaces raw backups that have been idle for 7 days with byte-identical `.gz` files. Every step keeps at least one intact copy.

**Architecture:** A per-file `compactFile` in `internal/backup/compact.go` writes `dst.gz` through a checked temp file and removes the raw name only after a full byte comparison. `SyncFile` learns to finish a compaction that stopped after the rename. `backup.Run` gains a compaction pass after the backup loop. The pass walks `backups/` (so deleted-source sessions count) under a per-run byte budget.

**Tech Stack:** Go standard library (`compress/gzip`, `io`, `os`, `path/filepath`). No new dependencies.

**Spec:** [docs/superpowers/specs/2026-12-23-compact-idle-backups-design.md](../specs/2026-12-23-compact-idle-backups-design.md). Read the spec's "Data-safety rule change" and "Crash between steps 2 and 4" first. Also read [design doc §7](../../2026-11-17-session-backup-design.md) and [coding conventions → Data safety](../../coding-conventions.md).

## Global Constraints

- Idle threshold is the existing `coldAfter` (7 days); do not add a second constant.
- Per-run budget: 256 MiB of raw input (`var compactBudget int64 = 256 << 20`, a variable so tests can lower it). The first file of a run is always allowed, even when it is larger.
- Never compact: names ending `.gz` or `.zst`, names containing `.prev-` or `.tmp-`, `.lock`, non-regular files.
- `backup` still never imports `parse` or `index` (`arch_test.go`).
- The raw name is removed only after the `.gz` has been fsynced, renamed into place, and its directory fsynced. A full decompression must also be byte-identical to `dst`. A failed check never leaves a `dst.gz` behind.
- Tests use `t.TempDir()` and synthetic bytes only; the existing `TestMain` (`minFreeBytes = 0`) stays.
- No AI attribution in commits or PRs; branch `feat/20-compact-idle-backups`; PR title `feat(backup): compact idle raw backups to gzip`.

**Deviation from the spec (stricter):** the spec verifies `dst.gz` after the rename (step 3). This plan verifies the temp file before the rename instead. A mismatching `.gz` therefore never gets the `dst.gz` name, and no `.gz` removal is needed on failure. The both-exist finish check still re-verifies after a crash.

## Review Focus

1. A session resumed right after its backup was compacted: the next sync must back up the new bytes. Expect `Generation`, raw `dst` equal to the source, and the old bytes kept under `.gz.prev-*`. Pinned by `TestCompactFile_ThenResumed` (Task 1).
2. A `dst.gz` whose header comment matches `dst` but whose body differs, for example a torn or corrupted write. It must not count as "finished": keep `dst` and take today's `.gz.prev` path. Pinned by `TestSyncFile_BothExistHeaderMatchBodyDiffers` (Task 1).
3. The wall clock set back, so `dst`'s mtime is after this run's t0: never a candidate. Pinned by the `compactable` table case "mtime after t0" (Task 1).
4. A compaction pass that fails on one file (unwritable directory) must count one error and keep the raw bytes. The other files must still be compacted. Pinned by `TestRun_CompactErrorContinues` (Task 2).
5. Index after compaction: the session keeps its key, title, and transcript, and `Files` lists only the `.gz`. Pinned by `TestUpdate_CompactedBackupKeepsSession` (Task 2).

---

### Task 1: Per-file compaction and finishing an interrupted one

**Files:**
- Create: `internal/backup/compact.go`
- Modify: `internal/backup/syncfile.go` (package comment lines 4–5; `writeTmp`; the `gzErr == nil` branch after `dstFi != nil`, currently lines ~107–117)
- Modify: `docs/coding-conventions.md` (Data safety rule 1), `docs/2026-11-17-session-backup-design.md` §7 flowchart (`BOTH`/`CLEAN` branch)
- Test: `internal/backup/compact_test.go`

**Interfaces:**
- Consumes (existing, same package): `coldAfter`, `checkSpace(dst string, size int64) error`, `gzComment(src *os.File, size int64) (string, error)`, `gzHeaderComment(path string) string`, `upToDate(src, backup os.FileInfo, t0 time.Time) bool`, `syncGz(...)`, test helpers `paths`, `write`, `appendTo`, `read`, `gunzip`, `exists`, `globN`, `sync`, `assertEqual`, `assertPreserved`, `lines`.
- Produces (used by Task 2):
  - `func compactable(dst, src string, t0 time.Time) (bool, error)`: candidate check (spec "Candidate"). A missing `src` counts as idle.
  - `func compactFile(dst string, t0 time.Time) error`: steps 1–4. Returns `ErrLowDisk` (unwrapped-comparable with `errors.Is`) when space is short.
  - `func writeTmpChecked(target string, t0 time.Time, fill func(io.Writer) error, check func(tmp string) error) error`. This is `writeTmp` with a `check` run after fsync and close, before chtimes and rename; a `check` error removes the temp file and returns. `writeTmp` becomes a call with `check == nil`.
  - `func syncDir(dir string) error`: open the directory, `Sync`, close.
  - `func gzEqual(gz, raw string) (bool, error)`: streams a full decompression of `gz` against `raw` in fixed-size chunks (never `ReadAll`). It reports false on any length or byte difference, and also when the gzip stream is corrupt or truncated.
  - Test hooks: `var beforeRawRemove = func() error { return nil }` (between the dir fsync after rename and removing `dst`); `var afterGzFill = func(tmp string) {}` (after fill, before `check`).

- [ ] **Step 1: Write the failing tests** in `internal/backup/compact_test.go`

```go
func TestCompactFile_Replaces(t *testing.T)
// src, dst := paths(t,"a.jsonl"); write src lines(2000); sync(t,src,dst,Copy)
// compactFile(dst, time.Now()) == nil
// !exists(dst); gunzip(t, dst+".gz") == lines(2000); globN(t, dst+".gz.tmp-*", 0)
// sync(t, src, dst, None); !exists(dst)            // header record matches the idle source

func TestCompactFile_CheckFailsKeepsRaw(t *testing.T)
// afterGzFill = func(tmp string){ append "x" to tmp }  (restore in t.Cleanup)
// compactFile returns non-nil; read(t,dst) unchanged; !exists(dst+".gz"); no "*.tmp-*" left in the dir

func TestCompactFile_InterruptedBeforeRemove(t *testing.T)
// beforeRawRemove = func() error { return errors.New("interrupted") }
// compactFile returns non-nil; exists(dst) && exists(dst+".gz"); gunzip(dst.gz) == read(dst)
// reset hook; sync(t, src, dst, None); !exists(dst); globN(t, dst+".gz.prev-*", 0); gunzip(dst.gz) == source bytes

func TestSyncFile_BothExistHeaderMatchBodyDiffers(t *testing.T)
// dst raw = lines(50); write dst.gz by hand: gzip.Writer with Comment = gzComment(open(dst), size) and body "other\n"
// SyncFile(src(=lines(50)), dst) → no error; exists(dst); read(dst) == lines(50); globN(t, dst+".gz.prev-*", 1); !exists(dst+".gz")

func TestCompactFile_ThenResumed(t *testing.T)
// compact as in Replaces; appendTo(src, "more\n"); sync(t, src, dst, Generation)
// read(dst) == lines(2000)+"more\n"; globN(t, dst+".gz.prev-*", 1); assertPreserved(t, dir, lines(2000))

func TestCompactFile_LowDisk(t *testing.T)
// minFreeBytes = 1<<62 (restore in Cleanup); errors.Is(compactFile(dst, now), ErrLowDisk); read(dst) unchanged; !exists(dst+".gz")

func TestCompactable(t *testing.T)
// table; dst written via sync(…, Copy) unless noted; now := time.Now()
//   "idle, source unchanged"      t0 = now+8d                     → true
//   "not idle yet"                t0 = now+6d                     → false
//   "source grew"                 appendTo(src); t0 = now+8d      → false
//   "source missing"              os.Remove(src); t0 = now+8d     → true
//   "gz already exists"           also write dst+".gz"; t0 = now+8d → false
//   "mtime after t0"              t0 = now-1h                     → false
//   "zst", "gz", "prev", "tmp"    dst named a.jsonl.zst / a.jsonl.gz / a.jsonl.prev-20260101T000000-1 / a.jsonl.tmp-1 → false
```

`TestSyncFile_ColdResumedInterrupted` and the rest of `syncfile_test.go` must stay green unchanged.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/backup/ -run 'Compact|BothExist'`
Expected: FAIL (undefined: `compactFile`, `compactable`, `afterGzFill`, `beforeRawRemove`)

- [ ] **Step 3: Implement** `compactable`, `compactFile`, `writeTmpChecked`, `syncDir`, `gzEqual` in `compact.go`

`compactFile` order: stat `dst` → `checkSpace(dst+".gz", size)` → `writeTmpChecked(dst+".gz", t0, fill, check)`.
- `fill` gzips `dst` with `Comment = gzComment(dstFile, size)`.
- `check` is `gzEqual(tmp, dst)`, turning false into an error.
- Then: `syncDir(dir)` → `beforeRawRemove()` → `os.Remove(dst)` → `syncDir(dir)`.

Wrap errors as `fmt.Errorf("compact %s: %w", dst, err)`.

- [ ] **Step 4: Teach `SyncFile` to finish a compaction**

In the `dstFi != nil && gzErr == nil` branch, before `linkPrev(gz)`, add this check: `gzHeaderComment(gz) == gzComment(dst, dstSize)` and `gzEqual(gz, dst)`. If both hold, remove `dst`, `syncDir`, and `return syncGz(sf, srcSize, dst, t0)`. Otherwise keep today's code.

The comment on the remove should state the rule: the bytes are proven to be in `dst.gz`.

- [ ] **Step 5: Update the rule text**

- `docs/coding-conventions.md` rule 1: append the spec's exception sentence. Phrase it for the verify-before-rename order, and include the "finish after a crash" case.
- `syncfile.go` package comment: replace "No code path … deletes existing backup bytes" with a line naming the two allowed removals.
- Design doc §7 flowchart `BOTH` branch: insert a check before `CLEAN`, `{"dst.gz header and full content == dst?"} -- yes --> "remove dst (finish compaction)" --> G`.

- [ ] **Step 6: Run tests to verify they pass**

Run: `go test ./internal/backup/ && ./scripts/check.sh`
Expected: PASS

- [ ] **Step 7: Commit**

```bash
git add internal/backup docs/coding-conventions.md docs/2026-11-17-session-backup-design.md
git commit -m "feat(backup): compact one idle raw backup to gzip"
```

---

### Task 2: Compaction pass in `Run`, report, and index round trip

**Files:**
- Modify: `internal/backup/run.go` (`Report`, `Run`), `cmd/seance/sync.go:56-58` (print line)
- Modify: `internal/backup/compact.go` (add the pass)
- Modify: design doc §7 (a short "Compaction pass" paragraph under "Per-file rules")
- Test: `internal/backup/run_test.go`, `internal/index/update_test.go`

**Interfaces:**
- Consumes: Task 1's `compactable(dst, src string, t0 time.Time) (bool, error)`, `compactFile(dst string, t0 time.Time) error`, `ErrLowDisk`; `source.Config` fields `ClaudeRoot`, `CodexRoot`, `DataDir`; `source.Claude`, `source.Codex`.
- Produces:
  - `Report.Compacted int`, serialized into `last_sync.json` with the other fields. `seance sync` prints `compacted=%d` right after `compressed=%d`.
  - `var compactBudget int64 = 256 << 20` and `var compactNow = time.Now`. The pass uses `compactNow()` as its t0, and tests move it forward.
  - `func compactPass(c source.Config, t0 time.Time, log io.Writer, r *Report)`. It runs in `Run` after the backup loop and before the warnings, under the same lock.

- [ ] **Step 1: Write the failing tests**

```go
// run_test.go — set compactNow = func() time.Time { return time.Now().Add(8*24*time.Hour) } where noted, restore in Cleanup
func TestRun_CompactsIdleBackups(t *testing.T)
// c := runFixture(t); Run once (Copied 2, Compacted 0)
// with compactNow +8d: Run → Compacted == 2; both backups exist only as .gz; gunzip == source bytes
// Run again → Compacted 0, Copied 0, Errors 0; no raw backup reappeared

func TestRun_CompactsDeletedSource(t *testing.T)
// Run once; os.Remove one source; compactNow +8d; Run → Compacted == 2, Errors == 0

func TestRun_CompactBudget(t *testing.T)
// compactBudget = 1 (restore in Cleanup); Run once; compactNow +8d
// Run → Compacted == 1 (first file always allowed); Run → Compacted == 1; Run → Compacted == 0

func TestRun_CompactLowDiskSkips(t *testing.T)
// Run once; compactNow +8d; minFreeBytes = 1<<62; Run → Compacted 0, Skipped 2, Errors 0; raw backups unchanged

func TestRun_CompactErrorContinues(t *testing.T)
// Run once; chmod the Claude backup's directory 0o500 (restore 0o700 in Cleanup); compactNow +8d
// Run → Errors == 1, Compacted == 1; the Claude raw backup unchanged; the Codex one is .gz

// internal/index/update_test.go
func TestUpdate_CompactedBackupKeepsSession(t *testing.T)
// write a raw Claude backup fixture; Update; s := Session(key)
// gzip it to <name>.gz and remove the raw file (as compaction leaves it); Update again
// Session(key): same Key, Title; PrimaryBackup ends in ".gz"; Transcript messages equal; Files(key) has exactly one row, ending in ".gz"
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/backup/ ./internal/index/ -run 'Compact'`
Expected: FAIL. `Report.Compacted` and `compactNow` are undefined. The index test may already pass; if it does, keep it as a regression test and say so in the report.

- [ ] **Step 3: Implement `compactPass`**

`filepath.WalkDir(backups/<harness>)` for `source.Claude` (root `c.ClaudeRoot`) and `source.Codex` (root `c.CodexRoot`). The source of a backup at `backups/<h>/<rel>` is `<root>/<rel>`.

Walk errors are logged (`error: compact scan <path>: …`) and the walk goes on, as in `generationWarnings`. For each candidate:
- If `used > 0 && used+size > compactBudget`, stop the pass.
- `compactFile`: `ErrLowDisk` → `r.Skipped++`; another error → `r.Errors++`, logged as `error: compact <path>: <err>`; success → `r.Compacted++`, `used += size`.

The existing "skipped N files" warning already covers low-disk skips. Add `compacted=%d` to the `sync.go` print line.

- [ ] **Step 4: Document the pass** in design doc §7 (3–5 lines: when it runs, the budget, the candidate rule, the link to the spec).

- [ ] **Step 5: Run tests to verify they pass**

Run: `go test ./... && ./scripts/check.sh`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add internal/backup internal/index cmd/seance/sync.go docs/2026-11-17-session-backup-design.md
git commit -m "feat(backup): compaction pass in sync with a per-run budget"
```

- [ ] **Step 7: Real-machine check (controller only, after the user approves)**

Install the branch build and watch a few launchd runs. Check:
- `compacted=` rises and `errors=0`.
- `seance doctor` shows all ✓.
- Backup size drops.
- One compacted session passes `seance show` and a web UI transcript check.
- A raw backup and its `.gz` never both stay behind after a run.
