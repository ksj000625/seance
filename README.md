# seance

A macOS CLI that continuously backs up Claude Code and Codex CLI sessions byte for byte, lets you search them in one place, and **restores even deleted sessions to their original path so you can pick up where you left off**.

## Install

```sh
./scripts/build.sh      # builds dist/seance-darwin-arm64, dist/seance-darwin-amd64, and copies install.sh
./dist/install.sh       # copies the binary for this Mac to ~/.local/bin/seance and runs `seance install`
seance doctor           # every line should show ✓
```

`seance install` writes `config.json`, registers the launchd job `local.seance.sync` (every 5 minutes and at login), and runs the first sync. If `~/.local/bin` is not on your `PATH`, the installer prints the line to add.

**Gatekeeper.** A binary downloaded through a browser carries a quarantine flag. `install.sh` removes it from the copy it installs. If macOS still says "cannot be opened because the developer cannot be verified", open System Settings → Privacy & Security, click **Open Anyway**, or run `xattr -d com.apple.quarantine ~/.local/bin/seance`.

## Commands

```
seance install            fix source paths → config.json, install and load the LaunchAgent, first sync
seance uninstall          remove the LaunchAgent (backups are kept)
seance sync               scan → back up → index (what launchd runs)
seance list [--project <path>] [--deleted] [--harness claude|codex] [--subagents]
seance search <query>
seance show <key>         print the transcript (user/assistant text, chronological)
seance resume <key>       print the command that continues the session
seance restore <key>      restore a deleted session to its original path (never overwrites)
seance ui                 local web UI on 127.0.0.1 with a random port and token; Ctrl-C to quit
seance reindex            rebuild the search index from backups
seance doctor             paths, permissions, launchd status, last sync, backup size, Codex drift
```

`<key>` accepts a prefix of 8 or more characters of the session id. An ambiguous prefix lists the candidates.

## Data

Everything seance keeps is in `~/Library/Application Support/seance/`:

```
backups/claude/, backups/codex/   byte-for-byte copies; previous versions kept as *.prev-<time>
state.db                          search index (rebuildable with `seance reindex`)
config.json                       source paths
last_sync.json, logs/sync.log     last sync report and log
```

seance only reads `~/.claude` and `~/.codex`. The one exception is `seance restore`, which writes a deleted session back into its empty original slot.

## Uninstall

```sh
seance uninstall                                     # stops the launchd job; backups stay
rm ~/.local/bin/seance
rm -rf ~/Library/Application\ Support/seance          # only if you also want to delete every backup
```

## Development

- Design: [docs/2026-11-17-session-backup-design.md](docs/2026-11-17-session-backup-design.md)
- Research and measurements: [docs/2026-11-17-session-backup-draft-v2.md](docs/2026-11-17-session-backup-draft-v2.md)
- Contributing: [CONTRIBUTING.md](CONTRIBUTING.md) · Coding conventions: [docs/coding-conventions.md](docs/coding-conventions.md)
- Implementation plan: [docs/superpowers/plans/2026-11-17-session-backup.md](docs/superpowers/plans/2026-11-17-session-backup.md)

## Layout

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
