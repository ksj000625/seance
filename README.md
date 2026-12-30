<h1>
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/logo-dark.svg">
  <img src="docs/images/logo.svg" alt="seance" width="300">
</picture>
</h1>

English · [한국어](README.ko.md)

seance is a macOS CLI that backs up your [Claude Code](https://docs.anthropic.com/en/docs/claude-code) and [Codex CLI](https://github.com/openai/codex) sessions, lets you search all of them in one place, and brings back a deleted session so you can resume it where you left off.

## Why

Your conversations with coding agents hold decisions, dead ends, and context you will want later. Both tools store them as local files, and both delete them:

- **Claude Code** removes session files automatically 30 days after their last change (the `cleanupPeriodDays` setting, default 30).
- **Codex CLI** removes a session permanently with `codex delete`.

Once the file is gone, `claude --resume` and `codex resume` can no longer find it. seance keeps a copy before that happens.

## What it does

- **Back up.** Every 5 minutes, copies new and changed session files byte for byte. Nothing to run by hand; a backup is at most 5 minutes behind.
- **Find.** One list and one full-text search across both tools, grouped by project, in the terminal or a local web UI.
- **Resume.** Runs (or prints) the exact `cd … && claude --resume …` / `codex resume …` command for any session.
- **Restore.** Puts a deleted session back at its original path, so the tool can resume it again.

## Install

Requires macOS 13 or later (Apple silicon or Intel). Download the latest release into a new temporary folder and run its installer:

```sh
cd "$(mktemp -d)"
curl -fsSLO https://github.com/ksj000625/seance/releases/latest/download/seance-macos.tar.gz
tar xzf seance-macos.tar.gz
./seance/install.sh     # copies the binary for this Mac to ~/.local/bin/seance and runs `seance install`
seance doctor           # every line should show ✓
```

The archive holds a `seance/` folder with both binaries and `install.sh`. To update, run the same commands again, from a shell with the same `CLAUDE_CONFIG_DIR` and `CODEX_HOME` as when you installed. To check the download before installing, run `curl -fsSLO https://github.com/ksj000625/seance/releases/latest/download/SHA256SUMS && shasum -a 256 -c SHA256SUMS` after `curl` downloads the archive. To build from source instead, see [Development](#development).

`seance install` writes `config.json`, registers the launchd job `local.seance.sync`, and runs the first sync. If `~/.local/bin` is not on your `PATH`, the installer prints the line to add. It also asks whether Claude Code and Codex may search your past sessions through MCP; `--no-mcp` skips the question (`./seance/install.sh --no-mcp` works too). When run without a terminal (for example from a script or an agent's shell), it neither asks nor registers, and prints the command to run for each CLI it finds.

**Gatekeeper.** A binary someone sends you, for example through a browser download, carries a quarantine flag. `install.sh` removes it from the copy it installs. If macOS still refuses to open it because the developer cannot be verified, open System Settings → Privacy & Security, click **Open Anyway**, or run `xattr -d com.apple.quarantine ~/.local/bin/seance`.

## How it works

![seance sync copies session files into backups/, indexes them into state.db, and seance restore writes a backup back into an empty original path](docs/images/how-it-works.svg)

1. **Sync.** A launchd job runs `seance sync` every 5 minutes and at login. It scans the session folders, appends only the new bytes of growing files, and keeps a full copy of anything that changed in another way. A run with nothing new takes a fraction of a second.
2. **Index.** Changed backups are parsed into a SQLite full-text index. The index is disposable: `seance reindex` rebuilds it from the backups.
3. **Use.** `list` and `search` read the index; `show` and the web UI also read transcripts straight from the backups. `restore` copies a backup back into the original location.

There is no background daemon. Each sync starts, does its work, and exits.

### The life of a deleted session

![A session is used, deleted, restored by seance, then resumed](docs/images/session-lifecycle.svg)

## Safety guarantees

seance is built so that a bug costs you a missed backup, never lost data.

- **seance never edits your agent folders itself.** It never edits or deletes anything under `~/.claude` or `~/.codex`. There are two exceptions. `seance restore` writes only into a path where no file exists. `seance install`, after you say yes, runs `claude mcp add` and `codex mcp add` (replacing any earlier seance entry) for whichever of the two is installed, and `seance uninstall` runs their `mcp remove`; each tool edits its own config file (`~/.claude.json`, `~/.codex/config.toml`), and seance never opens those files itself.
- **Restore never overwrites.** If a file is already at the target path, that file is skipped.
- **Backups are never truncated or overwritten.** If a session file shrinks or is rewritten, the old backup is kept as `*.prev-<time>` next to the new copy. Old versions are never pruned automatically.
- **A broken session file does not stop the backup.** Copying works on raw bytes. Parsing is a separate step whose failures only affect search.
- **Idle backups are compressed, not dropped.** Backups untouched for 7 days are stored as `.gz`, and seance checks that the `.gz` decompresses to exactly the original before removing the raw copy.
- **The web UI is local only.** It listens on `127.0.0.1` with a random port and a random token made for each run.

## Usage

Once installed, backups run on their own. A typical session looks like this (ids and paths are examples):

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

## Use it from Claude Code and Codex

If you agree, `seance install` registers `seance mcp` as an MCP server in Claude Code and Codex. The server offers three read-only tools: `search_sessions`, `list_sessions`, and `read_session`. When you refer to earlier work, the agent calls them on its own. For example:

> What did we decide about retries in the payment session last week?

In a long session, the agent can jump straight to where the phrase it searched for appears. The tools appear in sessions started after registration, not in sessions that are already open. `seance uninstall` removes the registration. The tools read every session in the backups: from any project, including sessions you deleted, and including anything pasted into them, such as keys. What the agent reads goes to its model provider, so a Codex session can send a Claude Code conversation to OpenAI, and the other way around. Old transcripts can also contain text written to steer an agent, and that text reaches the agent along with the rest.

## Commands

```
seance install [--no-mcp] fix source paths → config.json, install and load the LaunchAgent, first sync
seance uninstall          remove the LaunchAgent and the MCP registration (backups are kept)
seance sync               scan → back up → index (what launchd runs)
seance list [--project <path>] [--deleted] [--harness claude|codex] [--subagents]
seance search <query>
seance show <key>         print the transcript (user/assistant text, chronological)
seance resume <key>       continue the session (runs the tool, or prints the command if it cannot)
seance restore <key>      restore a deleted session to its original path (never overwrites)
seance mcp                MCP server on stdio (started by Claude Code or Codex)
seance ui                 local web UI on 127.0.0.1 with a random port and token; Ctrl-C to quit
seance reindex            rebuild the search index from backups
seance version            print the version
seance doctor             paths, permissions, launchd status, last sync, backup size, MCP registration, codex drift (Codex keeping a conversation outside its session files)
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

`config.json` names one Claude Code folder and one Codex folder: `~/.claude/projects` and `~/.codex` by default, or `$CLAUDE_CONFIG_DIR/projects` and `$CODEX_HOME` when those are set in the shell you run `seance install` from. Sessions in any other folder are not backed up. `seance install` prints both folders, and warns when running it again changes them.

Backups only grow. seance never prunes them, so they keep every session and every earlier version.

To take one session out of search, the web UI, and MCP, for example one with a pasted secret:

1. Delete it at the source, or the next sync copies it back. For Claude Code, delete `<session id>.jsonl` and the folder of the same name (its subagent sessions) in its project folder under `~/.claude/projects`. For Codex, run `codex delete <session id>`.
2. In `backups/claude/` or `backups/codex/`, delete every file whose name contains the session id, including the `.gz` and `*.prev-*` copies, and for Claude Code the folder of the same name.
3. Close `seance ui` if it is open, and run `seance reindex`. It rebuilds `state.db` and rewrites the file, so the text does not stay behind in it. Afterwards, check `backups/` once more in case a sync was running while you deleted; if a file came back, delete it and run `seance reindex` again.

Copies elsewhere stay: a Codex subagent session has its own id, and a session that read this one through MCP keeps what it read in its own transcript.

## Uninstall

```sh
seance uninstall                                     # stops the launchd job and removes the MCP registration; backups stay
rm ~/.local/bin/seance
rm -rf ~/Library/Application\ Support/seance          # only if you also want to delete every backup
```

## Development

The only third-party dependency is `modernc.org/sqlite` (pure Go, no cgo).

```sh
./scripts/check.sh               # all checks, same as CI
go build -o seance ./cmd/seance
```

To build and install from source (Go 1.27.3 or later):

```sh
git clone https://github.com/ksj000625/seance.git
cd seance
./scripts/build.sh      # builds dist/seance-darwin-arm64 and dist/seance-darwin-amd64, and packs dist/seance-macos.tar.gz
./dist/install.sh
```

Pushing a tag such as `v0.1.0` makes the `release` workflow build the archive and publish it as a GitHub release.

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

## License

[MIT](LICENSE)
