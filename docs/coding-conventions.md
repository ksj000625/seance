# Coding conventions

Baseline: [Effective Go](https://go.dev/doc/effective_go) and the [Google Go Style Guide](https://google.github.io/styleguide/go/). The rules below are project-specific and take precedence.

## Tooling

- `scripts/check.sh` is the single list of checks (real-path leak, `gofmt`, `go vet`, `staticcheck` with its pinned version, `go test`). CI runs the same script.
- Skeleton stubs carry `//lint:ignore U1000 skeleton: used in Task N`. **staticcheck does not report these when they go stale**, so delete the directive in the PR that starts using the identifier. `check.sh` prints how many remain.

## Packages and dependencies

- Layout and allowed imports are in [the design doc §6](2026-11-17-session-backup-design.md) and enforced by `arch_test.go`. Adding an internal package means adding it to the allow list there.
- `backup` must never import `parse` or `index`: backups keep running when the parser breaks.
- The only third-party module is `modernc.org/sqlite`. Ask the owner before adding another. Prefer the standard library.
- Environment variables are read only in `source.DefaultConfig`. Everything else takes a `source.Config`.

## Data safety

These are the design's "counts as failure" rules. Code that touches them needs a test for each case it affects.

1. **Never overwrite, truncate, or delete existing backup bytes.** Previous content survives as a `.prev-<timestamp>-<n>` hard link (`os.Link`, retry with `n+1` on `EEXIST`). Outside compaction, the only name backup code may remove is a `.gz` backup's, and only after the same file is reachable under a `.gz.prev-*` link and the new raw backup is renamed into place. Compaction may remove a raw backup's name, and only after a full decompression of the fsynced temp `.gz` is byte-identical to `dst`, the `.gz` is renamed into place as `dst.gz`, and its directory is fsynced. A later sync finishes a compaction that stopped before that removal only when `dst.gz`'s header record and full decompression both match `dst`.
2. **Never modify source-tool files** (`~/.claude`, `~/.codex`). Read Codex SQLite files from a temp copy (`parse.withCodexDB`): opening the original, even with `?mode=ro`, writes `-wal`/`-shm` files next to it (#48). The only exception is restore, which may: create missing parent directories, create a temp file in the target directory (always removed afterwards, on success or skip), and link a new file into an empty slot. `seance install` may register, and `seance uninstall` may unregister, the seance MCP server by running `claude mcp add|remove` and `codex mcp add|remove`. Install asks first. seance never opens or writes those tools' config files itself.
3. **Restore never overwrites.** Write a temp file in the target directory, `fsync`, `os.Link` it into place (`EEXIST` means skip), then remove the temp file in every case.
4. **A parser failure never stops a backup.** Errors in one file are logged and the loop moves on.

Whole-file writes go to a temp file in the same directory, are `fsync`ed, then renamed. Never `os.WriteFile` straight onto a backup path.

## Errors

- Wrap with context and `%w`: `fmt.Errorf("append %s: %w", dst, err)`. Lowercase, no trailing punctuation.
- Sentinel errors (`ErrLocked`, `ErrNotFound`, …) are exported `var`s checked with `errors.Is`. Errors carrying data are types checked with `errors.As` (`*index.AmbiguousError`).
- `panic` only for programmer errors. The skeleton's `panic("not implemented (Task N)")` stubs are temporary.
- Ignoring an error needs a one-line comment saying why (e.g. best-effort cleanup of a temp file).

## Output

- Only `cmd/seance` writes to stdout/stderr and decides exit codes. `internal` packages take an `io.Writer` for logs and return values or errors.
- All user-facing text is English.

## Concurrency

- v1 is sequential. Don't add goroutines without a measured reason.
- Cross-process safety is the `flock` on `backups/.lock`.

## Tests

- Standard `testing` only; no assertion libraries.
- Table-driven when a function has more than two cases. Names: `TestFunc_Case`.
- Use `t.TempDir()` and `t.Setenv()`. Default `go test` never touches the real `~/.claude`, `~/.codex`, or `~/Library`.
- Fixtures are synthetic and live in `testdata/`. **Never commit real session data.** Reading it is allowed only in the plan's flag-gated corpus tests (`-corpus`, `-codex`, which `t.Skip` without the flag) and its manual verification steps.
- Package-level `var`s are limited to sentinel errors and test seams (hooks like `var beforeLink = func(path string) {}`, thresholds like `warnFreeBytes`). A test seam's comment names the test that changes it. No other mutable package state.

## Comments

- English. Every package has a package doc comment; exported identifiers have doc comments (not checked by CI; reviewers check).
- Comment the why the code can't show, not the what.
- A deliberate simplification with a known limit gets: `// shortcut: <the limit>, <when to upgrade>`.
