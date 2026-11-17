# Coding conventions

Baseline: [Effective Go](https://go.dev/doc/effective_go) and the [Google Go Style Guide](https://google.github.io/styleguide/go/). The rules below are project-specific and take precedence.

## Tooling

- `gofmt` clean, `go vet` clean, `staticcheck` (v0.8.2, default checks) clean. CI enforces all three.
- Skeleton stubs carry `//lint:ignore U1000 skeleton: used in Task N`. Delete the directive when the task uses the identifier; staticcheck flags directives that no longer match.

## Packages and dependencies

- Layout and allowed imports are in [the design doc §6](2026-11-17-session-backup-design.md) and enforced by `arch_test.go`. Adding an internal package means adding it to the allow list there.
- `backup` must never import `parse` or `index`: backups keep running when the parser breaks.
- The only third-party module is `modernc.org/sqlite`. Ask the owner before adding another. Prefer the standard library.
- Environment variables are read only in `source.DefaultConfig`. Everything else takes a `source.Config`.

## Data safety

These are the design's "counts as failure" rules. Code that touches them needs a test for each case it affects.

1. **Never overwrite, truncate, or delete existing backup bytes.** Previous content survives as a `.prev-<timestamp>-<n>` hard link (`os.Link`, retry with `n+1` on `EEXIST`).
2. **Never modify source-tool files** (`~/.claude`, `~/.codex`). Open Codex SQLite files with `?mode=ro`. The one exception: restore creates a new file in an empty slot.
3. **Restore never overwrites.** Write a temp file in the target directory, `fsync`, then `os.Link` it into place; `EEXIST` means skip.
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
- Use `t.TempDir()` and `t.Setenv()`; never touch the real `~/.claude`, `~/.codex`, or `~/Library`.
- Fixtures are synthetic and live in `testdata/`. Never commit real session transcripts.
- Tests that read a real local corpus take a flag (`-corpus`, `-codex`) and `t.Skip` without it.
- Test hooks are package-level `var`s (e.g. `var beforeLink = func(path string) {}`) with a comment saying which test uses them. No other mutable package state.

## Comments

- English. Every package has a package doc comment; exported identifiers have doc comments.
- Comment the why the code can't show, not the what.
- A deliberate simplification with a known limit gets: `// shortcut: <the limit>, <when to upgrade>`.
