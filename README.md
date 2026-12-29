# seance

English · [한국어](README.ko.md)

**A safety net for your AI coding sessions on macOS.** seance quietly backs up your [Claude Code](https://docs.anthropic.com/en/docs/claude-code) and [Codex CLI](https://github.com/openai/codex) sessions, lets you search all of them in one place, and **brings back a deleted session so you can resume it exactly where you left off.**

## Why

Your conversations with coding agents hold decisions, dead ends, and context you will want later. Both tools store them as local files, and both delete them:

- **Claude Code** removes session files automatically 30 days after their last change (the `cleanupPeriodDays` setting, default 30).
- **Codex CLI** removes a session permanently with `codex delete`.

Once the file is gone, `claude --resume` and `codex resume` can no longer find it. seance keeps a copy before that happens.

## What it does

| | |
|---|---|
| 🗄️ **Backs up** | Every 5 minutes, copies new and changed session files byte for byte. Nothing to remember to run; a backup is at most 5 minutes behind. |
| 🔍 **Finds** | One list and one full-text search across both tools, grouped by project, in the terminal or a local web UI. |
| ↩️ **Resumes** | Runs (or prints) the exact `cd … && claude --resume …` / `codex resume …` command for any session. |
| 🪄 **Restores** | Puts a deleted session back at its original path, so the tool can resume it again. |

## How it works

```mermaid
flowchart LR
  subgraph tools["Your agent tools (seance only reads; restore writes to empty paths)"]
    C["~/.claude/projects"]
    X["~/.codex/sessions<br/>~/.codex/archived_sessions"]
  end

  L(["launchd<br/>every 5 min"]) --> S["seance sync"]
  C --> S
  X --> S

  subgraph data["~/Library/Application Support/seance"]
    B[("backups/<br/>byte-for-byte copies")]
    I[("state.db<br/>search index")]
  end

  S -->|"copy new bytes"| B
  B -->|"index changes"| I

  I --> Q["seance list / search / show<br/>seance ui"]
  B -->|"transcripts"| Q
  B -->|"seance restore"| C
  B -->|"seance restore"| X
```

1. **Sync.** A launchd job runs `seance sync` every 5 minutes and at login. It scans the session folders, appends only the new bytes of growing files, and keeps a full copy of anything that changed in another way. A run with nothing new takes a fraction of a second.
2. **Index.** Changed backups are parsed into a SQLite full-text index. The index is disposable: `seance reindex` rebuilds it from the backups.
3. **Use.** `list` and `search` read the index; `show` and the web UI also read transcripts straight from the backups. `restore` copies a backup back into the original location.

There is no background daemon. Each sync starts, does its work, and exits.

### The life of a deleted session

```mermaid
sequenceDiagram
  participant T as Claude Code / Codex
  participant F as Session file
  participant S as seance
  participant U as You

  T->>F: writes the conversation
  S->>F: sync (every 5 min) copies it to backups/
  T--xF: 30-day cleanup or codex delete removes it
  S->>S: next sync marks the session ⚠deleted, keeps the backup
  U->>S: seance restore
  S->>F: writes the file back into its empty original path
  U->>T: claude --resume / codex resume
  T->>F: continues the same session
```

## Safety guarantees

seance is built so that a bug costs you a missed backup, never lost data.

- **Your agent folders are read-only to seance.** It never edits or deletes anything under `~/.claude` or `~/.codex`. The one write is `seance restore`, and only into a path where no file exists.
- **Restore never overwrites.** If a file is already at the target path, that file is skipped.
- **Backups are never truncated or overwritten.** If a session file shrinks or is rewritten, the old backup is kept as `*.prev-<time>` next to the new copy. Old versions are never pruned automatically.
- **A broken session file does not stop the backup.** Copying works on raw bytes. Parsing is a separate step whose failures only affect search.
- **Idle backups are compressed, not dropped.** Backups untouched for 7 days are stored as `.gz`, and seance checks that the `.gz` decompresses to exactly the original before removing the raw copy.
- **The web UI is local only.** It listens on `127.0.0.1` with a random port and a random token made for each run.

## Quick start

Requires macOS and Go (to build from source).

```sh
./scripts/build.sh      # builds dist/seance-darwin-arm64, dist/seance-darwin-amd64, and copies install.sh
./dist/install.sh       # copies the binary for this Mac to ~/.local/bin/seance and runs `seance install`
seance doctor           # every line should show ✓
```

`seance install` writes `config.json`, registers the launchd job `local.seance.sync`, and runs the first sync. If `~/.local/bin` is not on your `PATH`, the installer prints the line to add.

That's it: backups now run on their own. A typical session looks like this (ids and paths are examples):

```console
$ seance list --deleted
3f9a1c2e  claude  2026-10-03  ⚠deleted  Payment integration  /Users/me/app

$ seance search backoff
3f9a1c2e  claude  2026-10-03  ⚠deleted  Payment integration  /Users/me/app
    …al [backoff] so …

$ seance restore 3f9a1c2e
restored /Users/me/.claude/projects/-Users-me-app/3f9a1c2e-5b7d-4e21-9c0a-8d6f1e2b4a90.jsonl
resume with:
cd '/Users/me/app' && claude --resume 3f9a1c2e-5b7d-4e21-9c0a-8d6f1e2b4a90
```

`search` matches the query as one exact phrase and shows a short excerpt with the match in brackets.

Prefer a browser? `seance ui` opens a local page with the project tree, search, transcripts, a copy-resume-command button, and a Restore button on deleted sessions.

**Gatekeeper.** If you got a prebuilt binary through a browser, it carries a quarantine flag. `install.sh` removes it from the copy it installs. If macOS still refuses to open it because the developer cannot be verified, open System Settings → Privacy & Security, click **Open Anyway**, or run `xattr -d com.apple.quarantine ~/.local/bin/seance`.

## Commands

```
seance install            fix source paths → config.json, install and load the LaunchAgent, first sync
seance uninstall          remove the LaunchAgent (backups are kept)
seance sync               scan → back up → index (what launchd runs)
seance list [--project <path>] [--deleted] [--harness claude|codex] [--subagents]
seance search <query>
seance show <key>         print the transcript (user/assistant text, chronological)
seance resume <key>       continue the session (runs the tool, or prints the command if it cannot)
seance restore <key>      restore a deleted session to its original path (never overwrites)
seance ui                 local web UI on 127.0.0.1 with a random port and token; Ctrl-C to quit
seance reindex            rebuild the search index from backups
seance doctor             paths, permissions, launchd status, last sync, backup size, codex drift (Codex keeping a conversation outside its session files)
```

`<key>` accepts a prefix of 8 or more characters of the session id, like a git commit hash. An ambiguous prefix lists the candidates.

Claude subagent sessions cannot be resumed on their own, so `resume` and `restore` on a subagent act on its parent session.

## Data

Everything seance keeps is in `~/Library/Application Support/seance/`:

```
backups/claude/, backups/codex/   byte-for-byte copies (.gz once idle); previous versions kept as *.prev-<time>
state.db                          search index (rebuildable with `seance reindex`)
config.json                       source paths
last_sync.json, logs/sync.log     last sync report and log
```

## Uninstall

```sh
seance uninstall                                     # stops the launchd job; backups stay
rm ~/.local/bin/seance
rm -rf ~/Library/Application\ Support/seance          # only if you also want to delete every backup
```

## Development

The only third-party dependency is `modernc.org/sqlite` (pure Go, no cgo).

```sh
./scripts/check.sh               # all checks, same as CI
go build -o seance ./cmd/seance
```

```
cmd/seance/        CLI entry point, subcommands
internal/source/   backup targets (source files are read-only)
internal/backup/   incremental copy + generation preservation (must not depend on parse or index)
internal/parse/    tolerant parsers for Claude and Codex session files
internal/index/    state.db search index (rebuildable from backups)
internal/restore/  resume commands, restoring deleted sessions (writes to empty slots only)
internal/web/      local web UI (127.0.0.1 + token)
```

`arch_test.go` enforces the dependency direction.

- Design: [docs/2026-11-17-session-backup-design.md](docs/2026-11-17-session-backup-design.md)
- Research: [docs/2026-11-17-session-backup-draft-v2.md](docs/2026-11-17-session-backup-draft-v2.md) · Measurements: [docs/measurements.md](docs/measurements.md)
- Contributing: [CONTRIBUTING.md](CONTRIBUTING.md) · Coding conventions: [docs/coding-conventions.md](docs/coding-conventions.md)
- Implementation plan: [docs/superpowers/plans/2026-11-17-session-backup.md](docs/superpowers/plans/2026-11-17-session-backup.md)
