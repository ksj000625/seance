# Agent Session Backup App — Architecture Design

- Written: 2026-11-17
- Source document: `2026-11-17-session-backup-draft-v2.md` (the storage-layout research and on-machine measurements live there; this document covers only "how to build it")
- App name: **seance** (decided 2026-11-17 — it summons deleted sessions so you can talk to them again). Binary `seance`, data folder `~/Library/Application Support/seance/`, repo `github.com/ksj000625/seance` (private)

## 1. Intent

Claude Code and Codex CLI sessions get deleted. Claude Code removes them automatically after 30 days by default; Codex removes them permanently with `codex delete`. This app continuously backs up sessions byte-for-byte, lets you find sessions from both tools in one place, and **lets you restore even deleted sessions and keep working in them**.

It was originally planned as a two-week sales experiment (success criterion: one paid purchase), but v1 ships for free (decided 2026-11-17). When to go paid, and the success criterion at that point, will be decided later. Design priorities: ① the backup never loses data ② one person finishes it in two weeks ③ "pick up a deleted session and keep working" actually works.

### Goals

- G1. After installation, with no further action, every session file from both tools is backed up
- G2. Backups survive deletion of the source, and the fact that it was deleted is visible
- G3. Session list grouped by project, plus full-text search
- G4. Resume a session in its original location (one command)
- G5. Restore a session whose source was deleted back to its original location, then resume it

### Non-goals

Exactly as in section 5 of draft v2 (cloud, multi-machine, teams, token analytics, overwriting restores, manual tags, LLM summaries, pretty rendering, auto-update, code signing, Windows/Linux, Codex SQLite backup).

### What counts as failure (even if it runs)

- A backup gets overwritten or truncated and past content is lost
- A restore overwrites an existing source file
- A parser bug stops the backup
- The app modifies files belonging to the source tools (Claude Code, Codex) — the only exception is creating a new file in an empty slot (the original path where no file exists) during a restore

## 2. Decisions

| Decision | Detail | Decided by |
|---|---|---|
| Differentiator | Restoring deleted sessions is in v1 | Owner's decision |
| Stack | Single Go binary, SQLite FTS5 via `modernc.org/sqlite` (pure Go), web UI bundled with `embed` | Owner's decision |
| Execution model | No resident daemon. launchd runs `seance sync` every 5 minutes; the UI runs only on demand via `seance ui` | Owner's decision |
| Change detection | Periodic scans only, no file watching (FSEvents/fsnotify) | Designer's call, approved by owner |
| Free/paid | v1 is entirely free, no license code. Monetization later (candidate: charge only for restore) | Owner's decision |

## 3. Approaches considered

| Approach | Detail | Trade-offs | Outcome |
|---|---|---|---|
| A. Periodic CLI | launchd `StartInterval=300` → run `seance sync` and exit. UI on demand | Nothing resident; every run re-checks from scratch, so recovery from interruption is automatic. Backup latency up to 5 minutes (neither the 30-day sweep nor manual deletion is realistically going to slip through that window) | **Chosen** |
| B. Resident daemon | Starts at login, scans every few seconds, always serves the UI | Instant backup. In exchange we take on lifecycle management, restarts, leaks, and port conflicts | Rejected — too much operational cost for a two-week experiment |
| C. Menu bar app | Native macOS UI | Needs cgo/macOS UI code, duplicates the local web UI | Rejected |

## 4. Overall structure

```mermaid
flowchart TD
  L["launchd<br/>(every 5 min)"] --> SYNC["seance sync"]
  U["User"] --> CLI["seance list / search / show<br/>resume / restore"]
  U --> UI["seance ui<br/>(127.0.0.1, on demand)"]

  subgraph SYNC_STEPS["One seance sync run"]
    direction TB
    SC["1. Scan<br/>walk source folders"] --> BK["2. Back up<br/>incremental copy / generation preservation"]
    BK --> IX["3. Index<br/>re-parse only changed backups"]
  end
  SYNC --> SC

  SRC1["~/.claude/projects/**"] --> SC
  SRC2["~/.codex/sessions/**<br/>~/.codex/archived_sessions/*"] --> SC
  BK --> BF[("backups/<br/>source bytes")]
  IX --> DB[("state.db<br/>sessions + FTS5")]
  ST["~/.codex/state_N.sqlite<br/>(read-only)"] --> IX
  BF --> IX
  CLI --> DB
  UI --> DB
  CLI -->|restore| R["Copy into the empty slot<br/>at the original path (refuse if a file exists)"]
  UI -->|restore| R
  BF --> R
```

Two core properties:

1. **The backup engine stores no state.** "How far have we copied" is simply the size of the backup file. Even if `state.db` is lost, the backup resumes exactly where it left off on the next run.
2. **The index can be thrown away and rebuilt at any time.** Everything in `state.db` can be regenerated from the backup files plus Codex's `state_N.sqlite` (`seance reindex`). The one exception is "when we first noticed the source was gone" (`source_missing_since`); losing it only changes the display to "deletion time unknown".

## 5. Directories and files

```
~/Library/Application Support/seance/
├── backups/
│   ├── claude/<path relative to ~/.claude/projects>        # e.g. -Users-me-app/<uuid>.jsonl
│   │                                                       #      -Users-me-app/<uuid>/subagents/agent-x.jsonl
│   └── codex/<path relative to ~/.codex>                   # e.g. sessions/2026/11/12/rollout-....jsonl
│                                                           #      archived_sessions/rollout-....jsonl
├── state.db              # index (regenerable)
├── config.json           # source paths (fixed at install time)
└── logs/sync.log         # launchd stdout/stderr, rotated with a size cap
```

- Backups mirror the source's relative path. A file whose source had been idle for 7 days when it was first backed up is stored as `<path>.gz` instead (see section 7, "Compression at first copy"); the current backup is `<path>` if it exists, otherwise `<path>.gz`. The path itself is the metadata, so there is no separate metadata JSON (this replaces the draft's "metadata JSON"). The tool version is inside the file (`version`, `cli_version`)
- Previous generations: stored in the same folder as `<backup-filename>.prev-<YYYYMMDDTHHMMSS>-<n>` (so a compressed one is `<source-filename>.gz.prev-…`). Scanning and indexing ignore `.prev-*`; they appear only in the raw viewer, as a "previous generations" link

## 6. Components (Go packages)

```
cmd/seance/            main, subcommand dispatch (standard flag)
internal/source/   source definitions — which files in which folders to watch, per-harness relative paths
internal/backup/   scan + incremental copy + generation preservation (no DB dependency)
internal/parse/    claude.go, codex.go — backup file → session metadata + text
internal/index/    state.db schema, updates, search queries
internal/restore/  restore
internal/web/      http server + html/template + embedded static files
```

Dependency direction: `backup` → `source`; `index` → `parse`, `source`; `restore` → `index`, `source`; `web`·`cmd` → everything. `backup` knows nothing about `index` (strategy 1: parsing never blocks backup).

## 7. Backup engine

### Sources

| harness | Root | Include patterns |
|---|---|---|
| claude | `~/.claude/projects` | `**/*.jsonl` (including subagents) |
| codex | `${CODEX_HOME:-~/.codex}` | `sessions/**/rollout-*.jsonl`, `sessions/**/rollout-*.jsonl.zst`, `archived_sessions/rollout-*.jsonl`, `archived_sessions/rollout-*.jsonl.zst` |

- launchd doesn't see the user's shell environment variables. Root paths are fixed at `seance install` time from the current environment (`CODEX_HOME`, `CLAUDE_CONFIG_DIR`) and saved to `config.json`; `sync` reads only `config.json`
- Symbolic links are not followed

### Per-file rules

```mermaid
flowchart TD
  S["source src, backup dst"] --> E{"dst exists?"}
  E -- no --> G{"dst.gz exists?"}
  G -- no --> SP{"free space after write<br/>&lt; minFreeBytes (1GB)?"}
  SP -- yes --> SKIP["skip + warning<br/>(retry next sync)"]
  SP -- no --> COLD{"src idle 7+ days<br/>and not .zst?"}
  COLD -- yes --> GZ["write dst.gz<br/>(tmp, fsync, rename)"]
  COLD -- no --> FULL["full copy<br/>(write to tmp, then rename)"]
  G -- yes --> FG{"src ctime &lt; dst.gz mtime<br/>&lt;= this run's t0?"}
  FG -- yes --> DONE
  FG -- no --> GM{"src size and first/last 4KB<br/>== gzip header record?"}
  GM -- yes --> DONE
  GM -- no --> GZGEN["link dst.gz to dst.gz.prev-time-n,<br/>full copy to dst,<br/>then remove the dst.gz name"]
  E -- yes --> BOTH{"dst.gz also exists?"}
  BOTH -- yes --> FIN{"dst.gz header and full content == dst?"}
  FIN -- yes --> RMRAW["remove dst (finish compaction)"] --> G
  FIN -- no --> CLEAN["link dst.gz to dst.gz.prev-time-n<br/>(unless already linked),<br/>then remove the dst.gz name"]
  CLEAN --> Z
  BOTH -- no --> FR{"src size == dst size and<br/>src ctime &lt; dst mtime<br/>&lt;= this run's t0?"}
  FR -- yes --> DONE
  FR -- no --> Z{".zst?"}
  Z -- yes --> ZM{"size or first/last 4KB<br/>hash differs?"}
  ZM -- yes --> GEN
  ZM -- no --> DONE["nothing to do"]
  Z -- no --> SZ{"src size < dst size?"}
  SZ -- yes --> GEN["generation preservation:<br/>link dst to dst.prev-time-n<br/>then full copy"]
  SZ -- no --> TL{"dst first 4KB & last 4KB ==<br/>same ranges in src?"}
  TL -- no --> GEN
  TL -- yes --> GR{"src size > dst size?"}
  GR -- yes --> APP["append src[dst size:] to dst<br/>+ fsync"]
  GR -- no --> DONE
```

- The free-space guard (below) also runs before the GEN and GZGEN full copies; the diagram shows it only on the first-copy branch
- An append reads src only up to the size measured when it started. If a partially written last line gets copied, the next append continues from there, so the backup ends up byte-identical to the source
- If an append fails midway (disk full, etc.), dst is not rolled back to its original size — instead, the next run's tail-hash check catches the mismatch and handles it with generation preservation. In other words, no failure ever deletes existing bytes
- Limitation of the first/last 4KB comparison: if only the middle of the source changes and both ends stay the same, it goes undetected. `shortcut: misses mid-file changes, if phase-1 measurements on the author's machine show append-only being violated, switch to a full-range hash comparison against the backup for files whose size changed`
- Unchanged files are skipped with `stat` alone, before the source or the backup is opened. Every write (copy, `.gz`, append, generation) sets the backup's atime and mtime to `t0`, a time taken before the source was stat-ed for that write (whole-file writes stamp the temp file before the rename; an append stamps `dst` after its fsync). So if the source's ctime (status-change time) is strictly before the backup's mtime, the source has not been written since `t0` and the backup already holds its current content. The fast path applies when only `dst` exists with the source's size (raw and `.zst`), or when only `dst.gz` exists (no header read); when both exist, the cleanup below runs first and the full check follows. Anything else falls through to the edge and header comparisons. Stamping `t0` rather than the write's end matters: bytes appended to the source while a copy runs move its ctime past `t0`, so the next run still finds them. The source's ctime is used rather than its mtime because file tools cannot set it back (`touch`, `cp -p`, rsync): a same-size rewrite with a restored mtime is still caught. A metadata-only change (chmod, xattr) also moves ctime and costs one full check. A backup mtime after the current run's `t0` is not trusted and gets the full check: it means the wall clock was set back (before NTP sync at boot, or by hand), and source writes until the clock catches up would otherwise look older than the stamp. The check catches this only on a run made while the clock is behind the stamp; if the clock was set back by less than the sync interval and no run falls in that span, a write in it can still be skipped. This relies on file times coming from a clock at least as fine as `time.Now()`, on both the source volume and the backup volume: a filesystem that stores the `Chtimes` value rounded up would open the same gap. APFS, the default for the data folder, stores nanoseconds. Backups written before this rule (#28) carry their write's end as mtime, so for them the race stays open until their next write.
- Generation preservation never overwrites: it creates the previous-generation name with `os.Link(dst, dst.prev-<YYYYMMDDTHHMMSS>-<n>)` (if the target exists, link fails → bump n and retry), then writes the new full copy to tmp and renames it to dst. The old content stays alive under the `.prev` name
- Full copies always go to `dst.tmp-<pid>`, then fsync, then rename. The free-space guard applies to every whole-file write (raw copy, `.gz`, and the full copy after generation preservation): if free space would fall below a 1GB floor (`minFreeBytes`) after writing the source's size, the file is skipped and retried on the next sync. The floor is deliberately much lower than the 10GB warning: it exists only to keep seance from filling the disk under the source tools, not to stop backing up new sessions on a merely tight disk. The size check uses the source size even for `.gz` (an upper bound). The guard runs after creating the parent folder and before any link, rename, or temp write, so a skipped file leaves the existing backup exactly as it was. Appends are not guarded: they are small, and refusing one would leave the backup behind for no real saving

- An error on one file, or a source directory that cannot be read, is only logged and counted, and we move on. The whole sync fails only when the backup root is not writable
- Concurrency guard: `flock` on `backups/.lock`. If a launchd run and a manual `seance sync` by the user overlap, the later one exits immediately
- Previous generations are **never deleted automatically** (designer's call — the "losing past content is failure" principle). Instead, if free space on the volume holding the data folder drops below 10GB (as `df` reports it: APFS purgeable space is not counted, so Finder may show more) or a single file has more than 10 generations (= a sign that append-only is repeatedly being violated), a warning goes to `sync.log` and `seance doctor`. The total size of `backups/` is not a warning (a heavy user's sessions alone can exceed any fixed number); `seance doctor` shows it as information. If the disk fills up and writes fail, existing backups are left untouched and only that file is skipped

**Compaction pass.** After the per-file loop, under the same lock, `seance sync` replaces idle raw backups with `.gz` copies (#20). A candidate is a regular raw backup named `*.jsonl` (so never `.gz`, `.zst`, or a `.prev-*` generation) whose mtime is more than 7 days before the run's `t0` and not after it, whose source is unchanged since that write or gone, and that has no `dst.gz` yet. The raw name is removed only after `dst.gz` is fsynced, renamed into place, its directory fsynced, and it decompresses to exactly `dst`. If a compaction stopped before removing `dst` and the source is gone (so the per-file loop never sees it), the pass finishes it with the same check as `FIN` above. Each run reads at most 256 MiB of raw input (the first candidate is always allowed), so a large backlog spreads over many runs; the count goes to `Report.Compacted` and low-disk skips to `Skipped`. Details: [compaction design](superpowers/specs/2026-12-23-compact-idle-backups-design.md).

### Compression at first copy

Almost all of a heavy user's session bytes belong to sessions that ended long ago, and the first sync copies all of them at once. So when a backup does not exist yet and the source's mtime is more than 7 days old, the backup is written gzip-compressed (`compress/gzip`, standard library) as `dst.gz`. Active files stay raw because append-by-offset needs the backup size to equal the copied source size. `.zst` sources are already compressed and are never gzipped.

- The gzip header's comment records the source size and the SHA-256 of its first and last 4KB (`seance1 size=<n> head=<hex> tail=<hex>`). A later sync compares the source against this record without decompressing; a match means nothing to do. A missing or malformed comment, or a header that fails to read, counts as a mismatch
- If the source changed (an old session was resumed), the `.gz` becomes a previous generation in this order: `os.Link(dst.gz, dst.gz.prev-<YYYYMMDDTHHMMSS>-<n>)`, then a raw full copy to `dst` (tmp, fsync, rename), and only then the `dst.gz` name is removed. Every step leaves a current backup under a name: if the run stops after the rename, `dst` and `dst.gz` both exist, and `dst` wins. A later sync that finds both removes the `dst.gz` name, after first making sure a `.gz.prev-*` link to the same file exists. Besides the compaction pass, this is the only place backup code removes a name, and only once the bytes are reachable under another name. From then on the file follows the raw rules
- A raw backup that goes idle later is converted by the compaction pass (above), not here.
- Readers (indexer, `show`, the UI's transcript and raw viewer, restore) open every backup through one helper, `source.OpenBackup`, which detects gzip by its magic bytes, so `.gz` and `.gz.prev-*` both read correctly. Every rule that derives something from a backup's name (source path, session key, subagent pattern, matching `.zst` with `.jsonl`) applies to the name without `.gz` (`source.SourceRel`)

### When the source disappears

The backup engine does nothing (the backup is kept). The "source deleted" determination is made per session by the indexer (section 8). Why not per file: Codex `archive` moves files from `sessions/` to `archived_sessions/`, and compression renames `.jsonl` → `.jsonl.zst`. By file path, both look like "delete + new", yet the session is still alive.

### Cost

With a few thousand files, one sync is a few `stat` calls per file plus reading only changed files. A no-change sync on the author's machine takes about 80 ms in the foreground and about 0.3 to 0.5 s under background I/O priority (`docs/measurements.md`).

## 8. Indexer

Step 3 of `seance sync`. It walks the backup folder and re-parses only files where **backup file size ≠ size at last indexing**. Backups are read through `source.OpenBackup`. If both `x` and `x.gz` exist, `x.gz` is skipped (`x` is current). Rows (and their search entries) for backup paths not seen in this walk are deleted — this happens when a `.gz` becomes a previous generation — unless the walk reported an error, in which case nothing is deleted that run. A session left with no files is deleted too.

### state.db schema

```sql
CREATE TABLE files (               -- one row per backup file
  backup_path   TEXT PRIMARY KEY,  -- path relative to backups/
  harness       TEXT NOT NULL,     -- 'claude' | 'codex'
  source_path   TEXT NOT NULL,     -- absolute source path
  session_key   TEXT,              -- NULL if parsing failed
  parsed_size   INTEGER NOT NULL,  -- backup file size at last parse
  parse_error   TEXT               -- NULL means success
);

CREATE TABLE sessions (
  session_key   TEXT PRIMARY KEY,  -- 'claude:<sessionId>' | 'codex:<thread id>' | 'claude-sub:<relative file path>'
  harness       TEXT NOT NULL,
  native_id     TEXT NOT NULL,     -- id used for resume
  parent_key    TEXT,              -- parent session_key if this is a subagent
  title         TEXT NOT NULL,
  cwd           TEXT,              -- project key
  started_at    TEXT,
  last_activity TEXT,
  primary_backup TEXT NOT NULL,    -- representative backup file used by restore and the viewer
  source_present INTEGER NOT NULL, -- 1 if any source file of this session exists
  source_missing_since TEXT        -- when it first became 0 (not regenerable, safe to lose)
);

CREATE VIRTUAL TABLE fts USING fts5(
  text, session_key UNINDEXED, role UNINDEXED,
  tokenize = 'trigram'             -- for Korean (and other CJK) search (section 9)
);
```

- Re-parsing is whole-file. Delete that file's fts rows and insert them again. `shortcut: full re-parse every time a file grows, if image-heavy sessions get slow, parse only from parsed_size onward`
- Session key rules:
  - Claude main session: filename UUID = `sessionId`
  - Claude subagent: files under `<session-UUID>/subagents/`. Parent = `claude:<session-UUID>`
  - Codex: `session_meta.id` (thread id). `session_id` is not used. Measured on the author's machine: for normal sessions `session_id == id`; for subagents `session_id` is the parent's id and they have their own `id`. Older files have no `session_id` at all. If multiple rollouts share the same `id` (archive moves, possible resume copies), they are grouped into one session, and `primary_backup` is the backup corresponding to `threads.rollout_path` in `state_N.sqlite` → otherwise the backup with the most parsed messages, then the larger file (a `.gz` compares by its compressed size). Resume creating a new `id` has not been observed. If it ever happens, the session just shows up twice in the list; no data is lost
  - Codex subagent: if `session_meta.parent_thread_id` is present, it is a child of that thread
- Schema changes: there is no migration yet, and every current `state.db` has `user_version = 0`. `Reset` only deletes rows, so the first schema change must drop and recreate the tables and start setting `user_version`. A rebuild restores everything except `source_missing_since` (section 4), so that change should carry the column over rather than lose it
- `source_present`: 1 if any `source_path` among the session's backup files currently exists. For Codex, also check the `.zst`/archived paths for the same rollout filename

### Parsers (internal/parse)

Common: read line by line with `bufio.Reader.ReadBytes('\n')` (not Scanner — lines can be several MB). `json.Unmarshal` each line into a small struct with only the needed fields. Failed lines are skipped and only counted. Unknown `type`s are ignored.

**Claude**
- `cwd`: the `cwd` of the first line that has one
- `sessionId`, first/last `timestamp`
- Text: `message.content` of lines whose `type` is `user`/`assistant`. If it's a string, take it as is; if it's an array, only `type=text` blocks. `tool_use`, `tool_result`, `thinking`, and images are excluded
- Title: first 60 characters of the first real user text. Command wrappers and system-injected text (lines starting with `<command-`, `<local-command-`, etc., or with `isMeta` true) are skipped. The exact exclusion list is determined from the corpus (left to the builder)

**Codex**
- First line `session_meta.payload`: `id`, `session_id`, `parent_thread_id`, `cwd`, `timestamp`, `history_mode`
- Text: text content (`input_text`/`output_text`) of `response_item`s with `payload.type=message` and `role` `user`/`assistant`. On the user side, only what remains after stripping known machine-injected blocks (by tag, e.g. `<environment_context>`, `<user_instructions>`)
- Title and cwd: `threads.title` from `state_N.sqlite` → first 60 characters of `first_user_message` → first parsed user text
- `state_N.sqlite`: read the `~/.codex/state_*.sqlite` with the largest N from a temp copy (the DB plus its `-wal` or `-journal`, copied again if Codex writes during the copy), because opening the original, even with `?mode=ro`, writes `-wal`/`-shm` files under `~/.codex` (#48). If it can't be read (schema change, still changing after three copies), silently fall back to parsing
- `.zst`: v1 does not parse them. Set `files.parse_error='zst'` and show it as "not indexed" in the list. `shortcut: .zst not parsed, deferred because 0 were measured on the author's machine; once compressed files show up, decompress with klauspost/compress/zstd and feed the same parser`

**Common fallback title**: `Session 2026-11-16 14:03` (based on started_at, local time)

### Detecting Codex source-of-truth drift (`seance doctor` and end of sync)

For sessions with `history_mode=paginated`, if the rollout has 0 `response_item`s but the thread has 1 or more `thread_items` in `thread_history_1.sqlite`, write a one-line warning to `sync.log` and show it in `seance doctor`. If this ever fires, start the follow-up work of adding SQLite backup.

## 9. Search

- FTS5 `trigram` tokenizer. The default `unicode61` splits Korean (and other CJK) text only on whitespace, so a search for "백업" ("backup") can't find "백업엔진" ("backup engine"). trigram supports substring matching for 3 or more characters. Queries of 2 characters or fewer fall back to `LIKE` (slower; a plain substring match that, like SQLite's `LIKE`, folds case for ASCII letters only)
- Results: grouped per session into one card (title, project cwd, last activity, one `snippet()`, whether the source was deleted; if the match is in a subagent, it is lifted to and shown under the parent session)
- Ordering: `bm25`, then last_activity

## 10. Resume and restore

### resume

| harness | Command |
|---|---|
| claude | `cd '<cwd>' && claude --resume <sessionId>` |
| codex | `cd '<cwd>' && codex resume <thread id>` |

- `seance resume <key>`: if the source exists, change to cwd and `syscall.Exec` the command. If the cwd folder doesn't exist, just print the command and explain why
- UI: copy-command button only (auto-launching a terminal is out of scope)
- If the source is missing, show "restore, then resume" guidance instead of resume

### Restore (`seance restore <key>`)

Rules:
1. Target = the session's `primary_backup` → its `source_path`. For Claude, subagent files come along too (each to its own source path)
2. If a file **already exists at the target path, that file is skipped** (there is no overwrite path). If the main session file already exists, only missing Claude subagent files are restored, so a rerun after a failed subagent file finishes the job (#42); if nothing is missing, exit with "the source is still alive, resume it instead"
3. Writing: copy to a `.seance-restore-<pid>` temp file in the same folder (decompressing if the backup is `.gz`) and fsync → `os.Link(tmp, target)` → delete tmp. `link` fails if the target exists, so even a race between the check and the write cannot overwrite anything
4. Create parent folders if missing (when an entire Claude project folder was deleted)
5. The restored file's mtime becomes the current time → the Claude 30-day sweep won't immediately delete it again. Evidence measured on the author's machine: sessions whose first `timestamp` is older than 30 days but whose last modification is within 30 days were not deleted → the sweep is based on last modification time, not first-record time
6. When done, show the resume command
7. On the next sync the restored file is picked up again as a source, it matches the existing backup (edge hashes for a raw backup, the header record for a `.gz`), and backup simply continues

Current limit (#53): restoring a Claude subagent by its own key restores only that subagent's file, and the resume line it prints names the subagent, which `claude --resume` cannot open. Restore the parent session instead; it brings back the main file and every missing subagent file.

**Codex constraint**: if `codex delete` also removes the `threads` row in `state_N.sqlite`, putting the rollout back alone may not let `codex resume` find it. This will be measured on the author's machine in build phase 1. If it doesn't work, v1 hides the Codex restore button and offers only the raw viewer (we never write to the Codex `state` DB — the principle of never modifying source tool files).

## 11. CLI

```
seance install            fix source paths → config.json, install and load LaunchAgent plist, first sync
seance uninstall          remove LaunchAgent (backups are kept; only explains how to delete them)
seance sync               scan → back up → index (what launchd calls)
seance list [--project <path>] [--deleted] [--harness claude|codex]
seance search <query>
seance show <key>         print raw text (user/assistant text, chronological)
seance resume <key>
seance restore <key>
seance ui                 start UI on a random port on 127.0.0.1 and open the browser; Ctrl-C to quit
seance reindex            clear state.db index tables and rebuild from backups
seance doctor             paths, permissions, launchd status, last sync time, total backup size, Codex source-of-truth drift detection
```

- `<key>` accepts a prefix of 8 or more characters of the session id (like git commit hashes). If ambiguous, list the candidates
- LaunchAgent: `~/Library/LaunchAgents/<reverse-domain>.seance.plist`, `StartInterval=300`, `RunAtLoad=true`, stdout and stderr go to `logs/sync.log`

## 12. UI

`html/template` server-side rendering + minimal JS (copy button, search input). No SPA framework.

```
┌─────────────────────────────────┬────────────────────────────────────────────────────┐
│ 🔍 [search                    ] │ Session title (claude · /Users/me/app)             │
│                                 │ 2026-10-02 ~ 10-03 · ⚠ source deleted (11-01)      │
│ ▾ /Users/me/app             (12)│ [Restore]  [Copy resume command]                   │
│   · Backup engine design        │ ────────────────────────────────────────────────── │
│   · Payment integration ⚠deleted│ user  10:02  Handling backup engine offsets...     │
│ ▸ /Users/me/infra            (4)│ asst  10:03  ...                                   │
│ ☐ Deleted only                  │ ▸ 3 subagents                                      │
└─────────────────────────────────┴────────────────────────────────────────────────────┘
```

- Three screens: list (project tree + sessions), search results, session detail (raw text + buttons)
- Security: bind only to `127.0.0.1`. On launch, generate a random token, open the browser at `http://127.0.0.1:<port>/?t=<token>`, and store it in a cookie. Requests without the token get 403. Restore requires POST + token check + a `Host` header equal to `127.0.0.1:<port>` (so other web pages or DNS rebinding can't trigger a restore)

## 13. Distribution (no license)

- v1 is entirely free. No license or payment code is built (owner's decision, 2026-11-17)
- Candidate for future monetization (only reviewed so far): charge only for restore. The check would live in one place, the entry function of `internal/restore`; backup always works regardless of license
- Distribution: unsigned arm64 and amd64 binaries + an install script (download → `xattr -d com.apple.quarantine` → place in `~/.local/bin` or `/usr/local/bin` → `seance install`)
- Permissions: `~/.claude`, `~/.codex`, and `~/Library/Application Support` are not macOS protected folders (TCC), so Full Disk Access is not required

## 14. Open questions

None.

## 15. Tests

- `backup`: in a temp folder — new file / append / append after a truncated line / size shrink / head mismatch / tail mismatch / two generation preservations in the same second (name collision) / `.zst` change / archive move / concurrent-run lock / next run after a failed append / idle file compressed at first copy / compressed file resumed (including a stop between rename and removing the `.gz` name) / low free space on each whole-file path — in every case, assert that "the existing backup bytes still survive intact somewhere"
- `parse`: synthetic fixtures (fake data modeled on the real structure; real session transcripts may contain secrets or customer data, so they are never committed to the repo) — truncated last line, 5MB line, unknown type, machine-injected blocks, Codex resume copy files
- `restore`: refuse when the target exists, refuse under a race (target appears midway), create parent folders, restore from a `.gz` backup
- Corpus regression: a test-only command that runs the parsers over all real files on the developer's machine and prints the "failed line ratio" (data outside the repo, run manually)

## 16. Build order

Follows the order in section 6 of draft v2. What this design makes concrete:

1. Corpus + measurements on the author's machine: whether files are append-only, sync scan time, **whether Codex restore is possible**, the paginated relationship. (The Claude sweep criterion has been confirmed as mtime — section 10)
2. `backup` package + `seance sync` (backup only) + `seance install` → from this point, run it for real on the developer's Mac and start dogfooding
3. `parse` + `index` + `list/search/show`
4. `resume/restore`
5. `ui`
6. Distribution script
7–10. Dogfooding, landing page, release, buffer

## 17. Left to the builder

- The exact list of injected text to skip in Claude titles, and the list of Codex machine-injected tags — determined from the corpus
- Log rotation policy, UI styling, minimum key prefix length
- Gumroad API call details, form of the install script
- Reverse domain for the launchd plist label (placeholder `local.seance.sync`)
