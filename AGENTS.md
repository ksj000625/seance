# AGENTS.md

seance is a macOS Go CLI that backs up Claude Code and Codex CLI sessions byte for byte, indexes them for search, and restores deleted sessions so they can be resumed.

## Read before working

1. Your issue, and the matching task in [the implementation plan](docs/superpowers/plans/2026-11-17-session-backup.md). Implement that task only.
2. The design sections the task cites: [design doc](docs/2026-11-17-session-backup-design.md).
3. [CONTRIBUTING.md](CONTRIBUTING.md) — branches, commits, PRs.
4. [Coding conventions](docs/coding-conventions.md) — especially **Data safety**.

## Non-negotiables

- Never overwrite, truncate, or delete existing backup bytes. Never modify files under `~/.claude` or `~/.codex` (restore into an empty slot is the only exception). `seance install` may register, and `seance uninstall` may unregister, the seance MCP server by running `claude mcp add|remove` and `codex mcp add|remove`. Install asks first. seance never opens or writes those tools' config files itself.
- `backup` never imports `parse` or `index` (`arch_test.go` enforces this).
- No new third-party dependencies beyond `modernc.org/sqlite`.
- Never commit real session data. Default tests use `t.TempDir()` and synthetic fixtures; reading real data is allowed only in the plan's flag-gated corpus tests and manual verification steps.
- No real home paths, project names, or session counts in the repo. Examples use `/Users/me/`.
- English for code, comments, docs, commits, and user-facing text. The one exception is `README.ko.md`, a Korean translation of `README.md`. Any PR that changes one updates the other.
- Keep skeleton signatures. If one must change, update every caller in the same PR and say so in the PR body.
- No AI attribution in commits or PRs.
- CONTRIBUTING.md overrides any commit or merge instruction in the plan or in skills: always issue → branch → PR, never commit or merge to `main` locally.
- When you start using an identifier marked `//lint:ignore U1000 skeleton`, delete the directive (staticcheck won't tell you).

## Commands

```sh
./scripts/check.sh               # all checks, same as CI
go build -o seance ./cmd/seance
```

## Done means

TDD steps from the plan followed, `./scripts/check.sh` passes, PR opened from `<type>/<issue>-<slug>` with a Conventional Commit title and `Closes #N`.
