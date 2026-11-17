# Agent Session Backup App — Design Draft v2

> This revision updates v1 (checked against source code, 2026-11-16) with results measured on the author's machine on 2026-11-17.
> Measurement environment: Claude Code 2.1.322, codex-cli 0.154.0, macOS.
> Changes are collected in "Changes from v1" at the bottom.

## TL;DR

Both Claude Code and Codex CLI store sessions as local JSONL files, and neither has an official schema — the format changes from version to version. So the safe MVP design centers on "incremental backup of whole source files," with parsing layered thinly on top. Session loss is real — on the author's machine, the oldest Claude session was exactly 30 days old. However, this loss can also be prevented with a single setting (`cleanupPeriodDays`), so "deletion prevention" alone isn't enough to justify charging money (see Section 7, Risk 1, and Section 8, Decisions).

## 1. Claude Code session storage

- Location: `~/.claude/projects/<encoded project path>/<session UUID>.jsonl`
- The folder-name encoding replaces `/` and other characters with `-`, a **lossy transformation** that can't be reversed. Example: the real cwd of folder `-Users-me-work-tool-call` could be `/Users/me/work/tool/call` or `/Users/me/work/tool-call` (the former was confirmed on the author's machine). → Always read the real path from the `cwd` field in the JSONL lines
- Format: JSON Lines. One event per line (user / assistant / system). Reportedly append-only, but unverified — the backup engine handles broken append-only safely (Section 4, F1)
- Common fields: `type`, `uuid`, `parentUuid`, `timestamp` (ISO 8601), `sessionId`, `cwd`, `gitBranch`, `version`
- Body: `message.content` is an array of blocks — `text` / `thinking` / `tool_use` (id, name, input) / `tool_result` (linked via tool_use_id). Token usage is in `message.usage`
- Subagent transcripts: separate files under `projects/<project>/<session>/subagents/`. **Measured on the author's machine: about 80% of all session files are subagent files**

### Caveats

- `cleanupPeriodDays` defaults to 30 days: after a session starts, a background sweep deletes expired transcripts. Measured on the author's machine: with the setting unset, the oldest session was exactly 30 days old → sessions really are being deleted
- The last line may be truncated mid-write — the parser silently skips an incomplete final line
- Lines containing base64 images can grow to several MB — a streaming parser is required
- The format is an internal spec and changes between versions
- Excluded from the sweep: `history.jsonl`, auto memory, Desktop/Cowork sessions (`desktopSessionCleanupPeriodDays`)

## 2. Codex CLI session storage

- Location: `${CODEX_HOME:-~/.codex}/sessions/YYYY/MM/DD/rollout-<timestamp>-<session id>.jsonl`. Folders are by date, so you have to read the first line to know the project
- Keys in the first-line `session_meta`, measured on the author's machine: `base_instructions`, `cli_version`, `context_window`, `cwd`, `git`, `history_mode`, `id`, `model_provider`, `originator`, `session_id`, `source`, `thread_source`, `timestamp`
- Record types measured on the author's machine: `session_meta` / `turn_context` / `response_item` / `event_msg` / `token_usage_record` / `world_state` / `compacted`
- Companion files:
  - `state_N.sqlite` (state_5 on the author's machine): the `threads` table has `id`, `rollout_path`, `cwd`, `title`, `first_user_message`, `preview`, `archived`, `history_mode`, `git_branch`, `tokens_used`, and more. **Codex has already computed the title and first prompt** → F2 uses them as-is. The N in the filename changes per release (pick the latest N via glob)
  - `thread_history_1.sqlite`: `thread_items`, `thread_turns`, `thread_history_projection_state`. Conversations of paginated sessions also land here (see history_mode below)
  - `history.jsonl`: prompts only, {session_id, ts, text}
  - `archived_sessions/`: sessions archived with `codex archive` (flat)
- No automatic deletion observed: rollouts older than six months are still there. The only loss path on the Codex side is `codex delete` (permanent deletion)

### Caveats

- `.zst` compression: zero files measured on the author's machine (including six-month-old files, 0.154.0). It appears to be off by default in this version. Backup still copies `.jsonl.zst` files whole, but the parser is low priority
- history_mode legacy→paginated migration: on the author's machine, most sessions are legacy and some are paginated. Paginated sessions still have `response_item` in the rollout file, and a projection also exists in `thread_history_1.sqlite`. **For now the rollout is the source, so file backup is sufficient.** If the source of truth moves to SQLite, file backup will miss content → add a detection mechanism (Section 4, F1)
- Sessions are grouped by `session_meta.id` (measured on the author's machine: regular sessions have `session_id == id`; subagents have `session_id` = parent id + their own `id` + `parent_thread_id`; older versions have no `session_id`). If several rollouts share an id, `threads.rollout_path` identifies the latest. No resume duplication was observed
- Tokens are recorded twice (`token_usage_record` vs `event_msg.token_count`) — token analysis is out of scope, so ignore it
- Tool calls and results are linked only by `call_id` — not indexed, so irrelevant for v1
- User records contain machine-generated blocks — using `threads.first_user_message` avoids most of them. Fall back to tag-stripping parsing only when the sqlite file is missing
- `agent_message` is Fernet-encrypted — only the outer envelope `Task name:` is shown
- `codex delete <id>` deletes permanently

## 3. Design strategy

- Strategy 1: Back up the original bytes as-is. Backup must always succeed, even if parsing breaks
- Strategy 2: The parser tolerantly reads only the fields it needs (cwd, sessionId, first prompt, text blocks) and ignores unknown record types
- Strategy 3: For metadata, use what the tool has already computed (Codex `threads`) first; parse directly only as a fallback
- Strategy 4: If the parser breaks, the backups are still intact — just update the parser

```mermaid
flowchart LR
  A["~/.claude/projects/**/*.jsonl"] --> W
  B["~/.codex/sessions/**/*.jsonl(.zst)<br/>~/.codex/archived_sessions/"] --> W
  W["Watch + periodic scan<br/>(incremental copy)"] --> C["Backup store<br/>original bytes as-is"]
  S["~/.codex/state_N.sqlite<br/>(title, cwd, rollout_path)"] --> P
  C --> P["Tolerant parser<br/>(backup survives failures)"]
  P --> D["SQLite FTS5 index"]
  D --> UI["Search UI<br/>project folder view"]
  UI --> O["open-in-place<br/>claude --resume / codex resume"]
```

## 4. MVP spec — 3 features

### F1. Automatic backup

- Watched paths: `~/.claude/projects/` + `~/.codex/sessions/` + `~/.codex/archived_sessions/`
- Method: FSEvents watching + a fallback periodic scan (to recover changes missed while the app was off)
- Incremental copy: record the last backed-up offset per file and append only the bytes after it
- **Guard against broken append-only**: if the source is smaller than the recorded offset, or the hash of the tail of the backed-up range (e.g., the last 4KB) differs from the source → leave the existing backup untouched and copy the whole file as a new generation. There is no code path that overwrites or truncates a backup
- `.zst` files are copied whole as a new generation whenever they change
- Subagent files are backed up too (at the same relative path under the parent session folder)
- Backup location: `~/Library/Application Support/<app name>/backups/<harness>/<source relative path>` + a metadata JSON with the source path, harness, and tool version
- Deletion tracking: keep the backup even when the source is deleted, and mark it "source deleted"
- **Detect Codex source-of-truth migration**: in paginated sessions, if the rollout's `response_item` count drops sharply relative to the `thread_items` count in `thread_history_1.sqlite`, log a warning. At that point, add SQLite backup (the `sqlite3 .backup` API — no plain file copies because of WAL) — v1 only detects
- Completes with file copies alone, no parsing. A parser bug must never block backup

### F2. Project folders + automatic titles

- Project key: unified on the real cwd path
  - Claude Code: the first line in the session file that has a `cwd` field. No folder-name decoding (lossy transformation)
  - Codex: `threads.cwd`, or `session_meta.cwd` if missing
- Automatic titles:
  - Codex: `threads.title` → first 60 characters of `threads.first_user_message` → parsing fallback
  - Claude Code: first 60 characters of the first real user prompt
  - If all else fails: "Session 2026-11-16 14:03"
- Subagents: grouped under the parent session in the list and hidden by default (they're 80% of the total, so showing them expanded would bury the list)
- Folders are a virtual view. Files on disk are never moved
- Manual folders/tags are excluded

### F3. Full-text search + open-in-place

- Index: SQLite FTS5. Index only user/assistant text blocks (exclude tool output, thinking, and base64)
- Search results: session cards (automatic title, project, last activity date, matching snippet, whether the source was deleted)
- open-in-place:
  - Claude Code: `claude --resume <sessionId>` (from the original cwd)
  - Codex: `codex resume <id>`
  - Read-only viewer for the raw transcript (the way to read sessions whose source was deleted)
  - Sessions whose source was deleted: restore into the empty slot, then resume (Section 8, Decision A)

### MVP data flow

```mermaid
flowchart TD
  S1["Session detected<br/>(new/append/shrink)"] --> CK{"Still<br/>append-only?"}
  CK -- Yes --> BK["Incremental copy"]
  CK -- No --> GEN["Copy whole file as new generation<br/>(previous backup preserved)"]
  BK --> IDX{"Parse succeeded?"}
  GEN --> IDX
  IDX -- Yes --> T1["Generate title +<br/>update FTS index"]
  IDX -- No --> T2["Keep backup only<br/>unindexed queue"]
  T1 --> UI["Folder view / search"]
  UI --> R["resume command<br/>or raw viewer"]
```

## 5. Out of scope

- Other agents such as Cursor — only an extension point in the parser interface
- Cloud sync, multi-machine, mobile
- Team sharing, collaboration
- Token usage analysis, cost reports
- Restores that overwrite existing files — risk of data corruption. (Restoring into an empty slot is included in v1 — Section 8)
- Codex SQLite backup — detection only; actual backup once a source-of-truth migration is confirmed
- Manual folders, tags, favorites
- LLM summaries/auto-tagging
- Pretty transcript rendering
- Auto-update, code signing/notarization
- Windows/Linux

## 6. Build plan

- Assumptions: solo developer, macOS
- Stack: single Go binary + SQLite FTS5 (`modernc.org/sqlite`), UI as a localhost web app (Section 8, Decisions)

### Order of work

1. Two parsers + a corpus. Validate against real local files (not committed to the repo). Confirm at this stage: whether Claude files are really append-only (track size and head hash over a day), the rollout↔SQLite relationship for paginated sessions, and **whether a restored file alone is enough to resume** (for Claude, whether the file alone suffices; for Codex, whether `codex delete` also removes the `threads` row so that restoring only the rollout leaves `codex resume` unable to find it)
2. Backup engine. Offset-based incremental copy, guard against broken append-only (generation preservation), whole-file .zst copies, deletion tracking, watch + periodic scan, resume after interruption
3. Indexer + search. FTS5 schema, text extraction, title rules (threads first for Codex), cwd-based project grouping, subagent grouping
4. open-in-place + CLI. `list/search/show/resume`. Up to here is "working value"
5. Minimal UI (local web)
6. Payments/licensing
7. Dogfooding
8. Landing page + early bird — headline "Pick up even deleted sessions where you left off" (Section 8, Decision A)
9. Release + community posts
10. Buffer

### Success criteria

- At least one paid purchase within 2 weeks → next stage
- Zero → pivot the assets to idea #4 (an agent regression-test harness)

## 7. Risks

1. **A single setting neutralizes the selling point**: one line, `"cleanupPeriodDays": 3650`, makes the 30-day deletion go away. This is already in public docs and blog posts. Codex has no automatic deletion to begin with. → It's hard to charge money just for "your sessions get deleted after 30 days." Paid differentiation has to come from unified search + resume (+ restore from Section 8)
2. Tracking format changes: both change without a schema. Mitigation: separating backup from parsing, plus a tolerant parser
3. Codex source of truth moving to SQLite: the paginated migration is underway. File backup may miss conversations. Mitigation: the detection mechanism in F1
4. Free OSS alternatives: SpecStory, deja-vu, claude-devtools
5. Willingness to pay is unverified — that's the purpose of this experiment

## 8. Decisions

- ~~v1 differentiator~~ → **Decision (2026-11-17): A. Include restoring deleted sessions in v1.** Copy the backup only into the empty slot at the original path (refuse if a file already exists), then continue working with `claude --resume`/`codex resume`. Landing headline: "Pick up even deleted sessions where you left off"
- **Decision (2026-11-17): Go stack.** Single binary, `modernc.org/sqlite` (pure Go, FTS5), web UI embedded via `embed`. Use a single periodic scan instead of file watching (FSEvents/fsnotify) — on macOS fsnotify uses kqueue, which needs one fd per file

## Changes from v1

| # | Item | v1 | v2 | Rationale |
|---|---|---|---|---|
| 1 | Claude project key | Decode folder name | JSONL `cwd` field | Folder names are a lossy transformation (counterexample measured on the author's machine) |
| 2 | Codex title | Parse with machine blocks stripped | `threads.title`/`first_user_message` first, parsing as fallback | Already present in state_5 |
| 3 | Risks | Free alternatives, format changes | Selling point neutralized by a single setting moved to #1 | `cleanupPeriodDays`, no automatic deletion in Codex |
| 4 | Incremental copy | Assumes append-only | On shrink/change, copy whole file as new generation and keep existing backup | Append-only unverified |
| 5 | Codex SQLite | Not mentioned | Detection mechanism for paginated source-of-truth migration | some sessions already paginated, thread_history_1.sqlite exists |
| 6 | .zst | Must handle | Whole-file copy only, parser low priority | Zero files measured on the author's machine |
| 7 | Subagents | Only mentioned as separate files | Included in backup, hidden under parent in the list | 80% of the total |
| 8 | Resuming deleted sessions | All write-back excluded | Restoring into an empty slot split out as pending decision | Different risk from overwriting |
