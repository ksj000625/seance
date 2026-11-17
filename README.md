# seance

A macOS CLI that continuously backs up Claude Code and Codex CLI sessions byte for byte, lets you search them in one place, and **restores even deleted sessions to their original path so you can pick up where you left off**.

> Work in progress. Nothing works yet.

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
