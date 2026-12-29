# read_session: jump to a search phrase (#63) — short design

## Intent

`read_session` pages from the start of a transcript. When `search_sessions` finds a phrase in a very long session (hundreds of thousands of characters), the agent cannot reach the matching part without dozens of calls, so in practice it reads the first page and gives up. In a real check after #62 that is what happened.

## Goals, non-goals, anti-goals

- Goal: one call takes the agent to the part of a session where a phrase appears, and further calls step through later matches or keep reading from there.
- Non-goal: changing `search_sessions` output, ranking, or the index schema.
- Anti-goal: a new tool, or any tool that writes.

## Approaches (user chose A)

- **A. `query` on `read_session`.** Find the phrase in the rendered transcript and start the page just before it. One tool changes; the model passes the phrase it searched for. Chosen.
- B. `search_sessions` returns an offset per hit. Every search would render every hit's transcript (slow when several are long) and could point only at one match.
- C. A separate in-session search tool. Does what A does with one more tool for the model to choose between.

## Design

`read_session` gains two optional arguments:

- `query: string` — a phrase to jump to. Matching is the same as `seance search`: the phrase as one exact substring, case-insensitive.
- `match: integer` — which occurrence, 1-based, default 1. Values ≤ 0 mean the default (as `limit` does today). Ignored without `query`.

Behavior with `query`:

- Matches are found in the rendered transcript (the same text `index.WriteTranscript` writes and paging cuts), counted in runes, case-insensitive rune by rune so offsets stay aligned with the paged text.
- The page starts `max_chars/4` runes before the match (clamped at 0) and is `max_chars` long, like any page, so the match sits in the first quarter with some context before it.
- The page's first line is `-- match <k> of <n> for "<query>" at character <pos>; characters <start>-<end> of <total>; next match: read_session query=<%q query> match=<k+1> --` (the `next match` part only when `k < n`). The last line is the usual `-- more: call read_session with offset=<end> … --` when the page does not reach the end.
- `query` together with an `offset` above 0 is an `isError` result: "pass offset or query, not both". `offset: 0` counts as absent, because clients often send every default (my call).
- No match: `isError` result `"<query>" does not appear in this session (<total> characters)`.
- No match in the session but a match in one of its subagent sessions (`search_sessions` credits subagent hits to the parent): `isError` result `"<query>" does not appear in this session but appears in its subagent session <id>; read it with read_session key=<id> query=<%q query>` (with several, `subagent sessions <id1>, <id2>; read one with …`).
- `match` beyond the count: `isError` result `only <n> matches for "<query>"`.
- An empty or whitespace-only `query` is treated as absent.
- Occurrences do not overlap: after a match, the search resumes after its last rune (my call; "aa" occurs twice in "aaaa").

Tool descriptions gain a sentence each:

- `read_session`: "To jump to where a phrase appears, pass it as query (and match for later occurrences) instead of offset."
- `search_sessions`: "Then read around a hit with read_session, passing the same phrase as query."

## Tests

Extend `cmd/seance/mcp_test.go` with synthetic sessions: several matches and `match` stepping, `match` past the count, case-insensitive match, a match after multibyte text (rune offsets), a match near the start (clamp at 0), `query` with `offset`, no match, empty `query`.

## Left to the builder

- Exact message wording beyond the lines fixed above.
- Whether the rune-lowering helper lives in `mcp.go` or next to `cut` in `internal/index`.
