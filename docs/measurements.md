# Measurements (Task 0)

Results from running plan Task 0 on the author's machine. Only throwaway sessions were created, deleted, and restored. Tool versions: Claude Code 2.1.322, codex-cli 0.154.0.

| Key | Value | Evidence |
|---|---|---|
| `APPEND_ONLY` | **yes** | Baseline (size + prefix hash of every Claude session file) recorded, then compared about a day later. Every file that grew kept its first `<old size>` bytes unchanged, including a session that went through context compaction; no file shrank. Files that disappeared (deleted or swept) were skipped. |
| `CLAUDE_RESTORE` | **yes** | Deleting the session file makes `claude -p --resume <id>` fail with "No conversation found". Copying the file back to its original path makes the same command continue the same session id, and the model recalls the first turn. |
| `CODEX_RESTORE` | **yes** | `codex delete --force <id>` removes both the rollout file and the `threads` row in `state_5.sqlite`. Copying only the rollout file back makes `codex exec resume <id>` continue the same thread id with its history; Codex re-creates the `threads` row itself. |

## Notes for later tasks

- Task 2: `APPEND_ONLY` holds for Claude session files, so "backup size = copy offset" stands as designed. Codex rollouts were not measured; a violation there is caught by the edge comparison and preserved as a generation.
- Task 9: set `codexRestoreSupported = true`. Restore never needs to write Codex's SQLite files, which keeps the "never modify source-tool files" rule intact.
- Codex restore was verified with `codex exec resume`, not the interactive `codex resume` TUI. Both take a session UUID; check the TUI once during Task 9's manual step.
- `codex exec` waits for stdin when stdin is not a terminal ("Reading additional input from stdin..."). Scripts must pass `</dev/null`.

## Build phase 1 (Task 3)

Measured with `seance sync` on the author's machine, after a first full sync.

| Key | Value | Notes |
|---|---|---|
| No-change sync, elapsed | 1.3 s right after the first sync; about 0.23 s on a repeat run | Well above the "tens of ms" estimate in the design doc: every file is still stat-ed, and a compressed backup is checked by hashing the first and last 4KB of its source. The first figure includes cold file caches. |
| No-change sync, elapsed, after skipping unchanged files by timestamp (#28) | about 80 ms in the foreground on a repeat run; about 0.3 to 0.5 s under `taskpolicy -b`; about 0.4 to 0.8 s as a launchd job (those runs also copied or appended a few active sessions) | Before the change, on the same day: about 0.19 s in the foreground and about 0.83 s under `taskpolicy -b`, and 2 to 5 s for launchd runs that also appended. An unchanged file now costs only `stat` calls; the source and backup are not opened. |
| Backup size ÷ source size (`du` of `backups/claude` ÷ `du` of the Claude projects folder) | 0.39 | Most files were idle at first copy and stored gzip-compressed. The source folder also holds non-session files, so this is not a pure compression ratio. |
| Backed-up paths vs source paths | identical | Every source `.jsonl` has a backup `.jsonl` or `.jsonl.gz`. |
