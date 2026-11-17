# AGENTS.md

seance is a macOS Go CLI that backs up Claude Code and Codex CLI sessions byte for byte, indexes them for search, and restores deleted sessions so they can be resumed.

## Read before working

1. Your issue, and the matching task in [the implementation plan](docs/superpowers/plans/2026-11-17-session-backup.md). Implement that task only.
2. The design sections the task cites: [design doc](docs/2026-11-17-session-backup-design.md).
3. [CONTRIBUTING.md](CONTRIBUTING.md) — branches, commits, PRs.
4. [Coding conventions](docs/coding-conventions.md) — especially **Data safety**.

## Non-negotiables

- Never overwrite, truncate, or delete existing backup bytes. Never modify files under `~/.claude` or `~/.codex` (restore into an empty slot is the only exception).
- `backup` never imports `parse` or `index` (`arch_test.go` enforces this).
- No new third-party dependencies beyond `modernc.org/sqlite`.
- Tests use `t.TempDir()` and synthetic fixtures. Never read or commit real session data.
- No real home paths, project names, or session counts in the repo. Examples use `/Users/me/`.
- English for code, comments, docs, commits, and user-facing text.
- Keep skeleton signatures. If one must change, update every caller in the same PR and say so in the PR body.
- No AI attribution in commits or PRs.

## Commands

```sh
gofmt -l .                                              # must print nothing
go vet ./...
go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...
go test ./...
go build -o seance ./cmd/seance
```

## Done means

TDD steps from the plan followed, all four checks above pass, PR opened from `<type>/<issue>-<slug>` with a Conventional Commit title and `Closes #N`.
