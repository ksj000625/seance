# read_session query Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `read_session` takes an optional `query` (and `match`) and returns the page around that occurrence of the phrase in the transcript.

**Architecture:** All in `cmd/seance/mcp.go`. The `read_session` case decodes two new arguments and passes them to `mcpRead`, which already renders the transcript to runes; with a query it finds the k-th case-insensitive occurrence in those runes and pages from just before it.

**Tech Stack:** Go standard library only.

**Spec:** `docs/superpowers/specs/2026-12-29-read-session-query-design.md`

## Global Constraints

- No new third-party dependencies beyond `modernc.org/sqlite`.
- English for code, comments, and all tool output.
- Tests use `t.TempDir()` and synthetic sessions only; default `go test` never runs `claude` or `codex`.
- Offsets and lengths are in runes of the text `index.WriteTranscript` writes, the same units `offset` and `max_chars` use today.
- Matching: the query as one exact substring, case-insensitive, lowering rune by rune with `unicode.ToLower` so positions stay aligned. Occurrences do not overlap.
- Page with a query: `start = max(0, pos - max_chars/4)`, `end = min(start + max_chars, total)`.
- First line with a query: `-- match <k> of <n> for "<query>" at character <pos>; characters <start>-<end> of <total>; next match: read_session query=<%q query> match=<k+1> --`; the `; next match: …` part only when `k < n`. Then the page text. Then, only when `end < total`, the existing last line `-- more: call read_session with offset=<end> (<total> characters in all) --`.
- `match` ≤ 0 or absent means 1. Ignored without a query.
- An empty or whitespace-only `query` is treated as absent.
- `query` with `offset > 0`: `isError` text `pass offset or query, not both`. `offset: 0` with a query is allowed.
- No match: `isError` text `"<query>" does not appear in this session (<total> characters)`.
- `match` beyond the count: `isError` text `only <n> matches for "<query>"`.
- New description sentences, verbatim:
  - `read_session` appends: `To jump to where a phrase appears, pass it as query (and match for later occurrences) instead of offset.`
  - `search_sessions` appends: `Then read around a hit with read_session, passing the same phrase as query.`

## Review Focus

- A case-insensitive match after text whose lowercase form differs in byte length (Korean is caseless, but `İ` lowers to a different-length UTF-8 form): `pos` must count runes of the original text. Pinned by `TestReadSession_QueryMultibyte`.
- Overlapping text (`"aa"` in `"aaaa"`): two matches, not three. Pinned by `TestReadSession_QueryMatches`.
- A match within the first `max_chars/4` runes: the page starts at 0, never negative. Pinned by `TestReadSession_QueryMatches`.
- A client that sends every default (`offset: 0`, `match: 0`) with a query still gets the first match. Pinned by `TestReadSession_QueryArgs`.
- A whitespace-only query behaves like no query (plain first page). Pinned by `TestReadSession_QueryArgs`.

---

### Task 1: `query` and `match` on `read_session`

**Files:**
- Modify: `cmd/seance/mcp.go` (`mcpTools` descriptions and `read_session` schema; the `read_session` case in the tool dispatch; `mcpRead`)
- Test: `cmd/seance/mcp_test.go`

**Interfaces:**
- Consumes: existing `mcpRead(c source.Config, db *index.DB, key string, offset, max int) mcpToolResult`, `toolText`, `clampLimit`, test helpers `homeConfig`, `writeClaudeSession(t, c, id, text)`, `runSync`, `capture`, `toolCall(t, c, name, argsJSON) (string, bool)`, `itoa`, constant `cliUUID`.
- Produces: `mcpRead(c source.Config, db *index.DB, key string, offset, max int, query string, match int) mcpToolResult` (only caller is the dispatch); `findMatches(text []rune, query string) []int` returning the rune positions of non-overlapping case-insensitive occurrences.

- [ ] **Step 1: Write the failing tests** in `cmd/seance/mcp_test.go`. Each builds a session with `writeClaudeSession` + `runSync` (as `TestReadSession_PagesMultibyte` does) and computes `total` from the full read.

  - `TestFindMatches`: `findMatches([]rune("aaaa"), "aa")` = `[0 2]`; `findMatches([]rune("Foo foo FOO"), "foo")` = `[0 4 8]`; `findMatches([]rune("İİ ab"), "AB")` = `[3]` (positions in runes of the original, though `İ` lowers to a 1-byte rune); `findMatches([]rune("abc"), "zz")` = empty.
  - `TestReadSession_QueryMatches`: session text `"alpha " + strings.Repeat("x", 100) + " needle one " + strings.Repeat("y", 100) + " NEEDLE two"`, `max_chars` 40.
    - `query:"needle"` → first line starts `-- match 1 of 2 for "needle" at character <p1>; characters <p1-10>-<p1+30> of <total>; next match: read_session query="needle" match=2 --`, where `p1` is the rune index of `needle` in the full read; the page contains `needle one`; the text ends with the `-- more: … offset=<p1+30> …` line.
    - `query:"needle","match":2` → first line has `match 2 of 2`, no `next match`; the page contains `NEEDLE two`; no `-- more:` line (the page reaches the end).
    - `query:"needle","match":3` → `isError`, text `only 2 matches for "needle"`.
    - `query:"alpha","max_chars":200` (the match sits within the first 50 runes, after the `[user] <time>` line) → `characters 0-200`.
    - `query:"zzz"` → `isError`, text `"zzz" does not appear in this session (<total> characters)`.
  - `TestReadSession_QueryMultibyte`: text `"안녕하세요 İstanbul 회의에서 재시도는 세 번으로 정했다"`, `query:"재시도"`, `max_chars` 8 → valid UTF-8, the page contains `재시도`, and `at character <p>` equals the rune index of `재시도` in the full read.
  - `TestReadSession_QueryArgs`: `query:"needle","offset":5` → `isError`, `pass offset or query, not both`; `query:"needle","offset":0,"match":0` → `match 1 of`; `query:"   "` → identical to a read without query (plain first page); `match:2` without query → identical to a read without it.
  - Extend `TestServeMCP_ToolsList` (or add an assertion there) so the `read_session` schema has `query` (type string) and `match` (type integer) properties.

- [ ] **Step 2: Run them to verify they fail**

  Run: `go test ./cmd/seance -run 'TestFindMatches|TestReadSession_Query|TestServeMCP_ToolsList' -count=1`
  Expected: build failure (`findMatches` undefined) or FAIL.

- [ ] **Step 3: Implement** in `cmd/seance/mcp.go`:
  - `read_session` schema: add `"query": {"type": "string", "description": "phrase to jump to"}` and `"match": {"type": "integer", "default": 1}`; append the two description sentences from Global Constraints.
  - Dispatch: decode `Query string` and `Match *int`; trim-check the query (whitespace-only → `""`); with a query and `Offset > 0` return the `bad(...)`/`isError` text above; `match := clampLimit(a.Match, 1, math.MaxInt)` or equivalent so ≤ 0 means 1.
  - `findMatches`: lower query and text rune by rune with `unicode.ToLower`, scan for the lowered query, advance past each match.
  - `mcpRead`: when `query != ""`, find matches, handle none / too few, compute `start`/`end`, and build the header and optional `-- more:` line exactly as in Global Constraints. Without a query, behavior is unchanged.

- [ ] **Step 4: Run the tests to verify they pass**

  Run: `go test ./cmd/seance -count=1` then `./scripts/check.sh`
  Expected: PASS, and `check.sh` exits 0.

- [ ] **Step 5: Commit**

  ```bash
  git add cmd/seance/mcp.go cmd/seance/mcp_test.go
  git commit -m "feat(mcp): jump to a phrase with read_session query"
  ```

### Task 2: Docs

**Files:**
- Modify: `README.md`, `README.ko.md` (the "Use it from Claude Code and Codex" section)

- [ ] **Step 1:** In the section's paragraph after the example, add one sentence (EN): `In a long session, the agent can jump straight to where the phrase it searched for appears.` KO: `긴 세션에서는 에이전트가 검색한 구절이 나온 곳으로 바로 갈 수 있습니다.`
- [ ] **Step 2:** `./scripts/check.sh` exits 0.
- [ ] **Step 3:** Commit `docs: mention jumping to a phrase in long sessions`.
