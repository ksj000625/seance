# Compact idle raw backups (#20) — design

## Intent

Most session files stop changing soon after the session ends, but their raw backups stay full size forever. v1 already gzips files that are idle at their *first* backup (§7 `COLD`). This change gzips raw backups that become idle *later*, so the backup folder stops growing with dead sessions. On a real machine, raw backups idle for 7+ days were about 70% of all backup bytes; gzip brings a sample to about 19%.

## Goals, non-goals, anti-goals

- Goal: a raw backup whose bytes have not changed for 7 days is replaced by a byte-identical `.gz`, automatically, as part of `seance sync`.
- Goal: every reader keeps working unchanged (`source.OpenBackup` already reads `.gz`).
- Non-goal: zstd (needs a new dependency), recompressing `.prev-*` generations, compressing Codex `.zst` sources (already compressed).
- Non-goal: avoiding the `.gz.prev-*` link when a compacted session resumes (see Known limits).
- **Anti-goal: any path where a crash, a full disk, or a bug leaves zero intact copies of some backup bytes.** That is the failure the app exists to prevent; a smaller backup folder is never worth it.

## Approaches (user chose 1)

1. **A compaction pass at the end of `backup.Run`**, under the existing lock, with a per-run byte budget. Hands-off; spreads the initial backlog over many runs. Chosen.
2. A separate `seance compact` command. Easy to watch, but nothing keeps it up afterwards.
3. Command first, automation later. Safest rollout, two PRs.

## Data-safety rule change (user approved)

Rule 1 in `docs/coding-conventions.md` gains one exception, worded as:

> Compaction may remove a raw backup's name, and only after `dst.gz` is fsynced, renamed into place, its directory fsynced, and a full decompression of `dst.gz` is byte-identical to `dst`.

The design doc §7 flowchart and the package comment in `internal/backup/syncfile.go` change to match.

## Design

**Candidate.** A raw backup `dst` named `*.jsonl` (so not `.gz`, not `.zst`, not a `.prev-*` generation) is compacted when all hold:
- `dst`'s mtime (the t0 stamp of its last write) is more than `coldAfter` (7 days) before this run's t0, and not after t0;
- its source is unchanged since that write (`size == dst size` and `upToDate`), or the source no longer exists;
- `dst.gz` does not exist.

**Steps for one file**, in this order:
1. Free-space check for the `.gz` (conservatively, as if it were as large as `dst`).
2. Write the gzip copy to a temp file in the same directory and fsync it (`writeTmpChecked`). The gzip header comment is `gzComment` of `dst` itself (`dst` equals the source's first `size` bytes, so a later `syncGz` sees "unchanged" while the source stays idle). Stamp mtime with t0 as every write does. Refuse to start if `dst.gz` already exists, since the rename would replace it.
3. Before the rename, decompress the temp file fully and compare it byte for byte with `dst` (streaming, also checking lengths). On any mismatch or read error: remove only the temp file, report an error, keep `dst`; `dst.gz` is never created. Only a match is renamed to `dst.gz`, followed by a directory fsync.
4. Remove the `dst` name and fsync the directory.

A test hook between steps 3 and 4 (like `afterRename`) lets tests stop the run there.

**Crash between steps 3 and 4.** Both `dst` and `dst.gz` exist. Today `SyncFile` treats that as "a resume stopped half way": it links `dst.gz` to a `.gz.prev-*` generation and removes the `dst.gz` name. That is safe but leaves a fake previous generation. New rule in that branch, checked first: if `dst.gz`'s header comment equals `gzComment(dst)` and a full decompression of `dst.gz` equals `dst`, finish the compaction (remove `dst`) and continue as the gz-only case. Otherwise keep today's behavior.

`SyncFile` only sees files whose source still exists. When the source is gone, the compaction pass runs the same finish check on an idle raw backup that has a `dst.gz`: on a match it removes `dst` and counts the file in `Compacted` (and against the budget); otherwise it leaves both files and counts nothing in `Compacted`, though the attempt still uses the budget. A live source's pair is left to `SyncFile`, which runs earlier in the same sync.

**Budget.** At most 256 MiB of raw input per run, counted before each file and for every attempt, failed or not, since a failed check may have read the whole file (#43). A permission error is not charged: it fails before reading, and charging it every run would starve the files after it. One file larger than the budget is still compacted when it is the first of the run. On this machine the initial backlog takes about 45 runs (under 4 hours at the 5-minute interval).

**Report.** `Report` gains `Compacted int`; `seance sync` prints it; `last_sync.json` carries it. A failure is counted in `Errors` and logged like any per-file error; it never stops the backup pass, which runs first.

**Index.** The next index update sees `x.jsonl` gone and `x.jsonl.gz` new, deletes the old file's rows, and parses the `.gz` (one reparse per compacted file, spread by the budget). No index code change is expected; a test confirms the session keeps its key, title, and transcript.

## Known limits (accepted)

- A compacted session that resumes goes through today's `syncGz`: `dst.gz` is kept as a `.gz.prev-*` generation and the full source is copied raw. The old bytes are stored twice until a later compaction of the raw copy; the UI shows one extra previous generation. Accepted: rare (a resume after 7+ idle days) and safe.
- The candidate check costs one `stat` of the source per raw backup per run; the pass stops at the budget.
- Each resume after compaction adds one `.gz.prev-*` generation, so a session resumed many times after 7+ idle days can reach the generation warning (more than 10).
- On low disk the pass stops at the first skipped file, so `Skipped` counts one file, not the whole backlog.

## Left to the builder

The budget's constant name, how the pass walks backups (reuse `Enumerate` results or walk `backups/`), and test names. Tests are required for every data-safety case above: success, mismatch, crash at each step, both-exist finish, both-exist mismatch (old behavior), source changed, source missing, low disk, budget, and the index round trip.
