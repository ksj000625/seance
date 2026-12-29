# Contributing

Most implementation in this repo is done by coding agents, reviewed and merged by the owner. These rules apply to both. Agents: read [AGENTS.md](AGENTS.md) first.

## Workflow

```
issue → branch → pull request → CI green → squash merge
```

- Every change starts from an issue. One issue, one branch, one PR.
- One task from the [implementation plan](docs/superpowers/plans/2026-11-17-session-backup.md) per PR. Don't bundle tasks.
- Never push to `main` directly. (Branch protection isn't available on this private repo's plan, so this is a rule, not a setting.)

## Branches

`<type>/<issue-number>-<short-slug>`, lowercase kebab-case.

```
feat/3-incremental-backup
fix/17-truncated-last-line
docs/1-conventions
```

`<type>` is one of the commit types below.

## Commits

[Conventional Commits](https://www.conventionalcommits.org/), in English.

```
<type>(<optional scope>): <imperative summary>   # whole line ≤72 chars, no trailing period

<optional body: why, not what>
```

| Type | Use for |
|---|---|
| `feat` | new user-visible behavior |
| `fix` | bug fix |
| `test` | tests only |
| `refactor` | code change with no behavior change |
| `docs` | documentation only |
| `chore` | tooling, repo setup, dependencies |
| `ci` | CI workflows |

- Scope, when used, is the package name: `feat(backup): preserve generation on shrink`.
- No AI attribution trailers or footers (`Co-Authored-By: Claude …`, `Generated with …`).
- Commits inside a PR can be messy; only the PR title reaches `main`.

## Pull requests

- **Title is a Conventional Commit**, at most 72 characters, no trailing period. It becomes the single squash commit on `main` (repo setting: squash title = PR title). CI checks it; titles from GitHub's Revert button are allowed.
- Body follows the template: what, why, `Closes #N`, how it was verified.
- Before opening, run `./scripts/check.sh` (the same script CI runs).
- If the PR starts using an identifier marked `//lint:ignore U1000 skeleton`, delete that directive. staticcheck does not flag stale U1000 directives.
- `README.md` and its Korean translation `README.ko.md` change together: a PR that edits one updates the other.
- Merge is **squash only**; the branch is deleted on merge.
- A PR that touches backup or restore code must include tests for the failure cases it affects (see [data safety](docs/coding-conventions.md#data-safety)).

## Issues

- Templates: **Task** (one plan task) and **Bug**.
- Labels: `type:task`, `type:bug`, `needs-human` (must be done by a person, e.g. measurements on a real machine).
- Milestones follow the plan: M1 backup runs, M2 sessions are findable, M3 sessions are restorable, M4 shippable.

## Privacy

Nothing from a real machine goes into the repo: no real home paths, project names, session counts, or session transcripts. Use `/Users/me/` in examples and synthetic fixtures in tests. CI rejects real user paths.
