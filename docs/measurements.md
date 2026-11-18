# Measurements (Task 0)

Results from running plan Task 0 on the author's machine. Only throwaway sessions were created, deleted, and restored. Tool versions: Claude Code 2.1.322, codex-cli 0.154.0.

| Key | Value | Evidence |
|---|---|---|
| `APPEND_ONLY` | pending | Baseline (size + prefix hash of every Claude session file) recorded 2026-11-17; compare after a day of normal use (plan Task 0 step 2). |
| `CLAUDE_RESTORE` | **yes** | Deleting the session file makes `claude -p --resume <id>` fail with "No conversation found". Copying the file back to its original path makes the same command continue the same session id, and the model recalls the first turn. |
| `CODEX_RESTORE` | **yes** | `codex delete --force <id>` removes both the rollout file and the `threads` row in `state_5.sqlite`. Copying only the rollout file back makes `codex exec resume <id>` continue the same thread id with its history; Codex re-creates the `threads` row itself. |

## Notes for later tasks

- Task 9: set `codexRestoreSupported = true`. Restore never needs to write Codex's SQLite files, which keeps the "never modify source-tool files" rule intact.
- Codex restore was verified with `codex exec resume`, not the interactive `codex resume` TUI. Both take a session UUID; check the TUI once during Task 9's manual step.
- `codex exec` waits for stdin when stdin is not a terminal ("Reading additional input from stdin..."). Scripts must pass `</dev/null`.
