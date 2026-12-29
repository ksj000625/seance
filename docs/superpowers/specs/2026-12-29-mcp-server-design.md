# Let Claude Code and Codex use seance through MCP (#61) — design

## Intent

seance keeps every past Claude Code and Codex session, but the agents themselves do not know that. A user who asks "what did we decide about retries last week?" gets nothing unless they tell the agent to run `seance search`. This change makes the agents reach for seance on their own when an answer depends on an earlier session, for everyone who installs seance, without each user writing instructions for their agent.

MCP is the mechanism both CLIs share: a registered server's tool names and descriptions are shown to the model in every session, and the model decides when to call them.

## Goals, non-goals, anti-goals

- Goal: after `seance install` (and a yes to one question), a new Claude Code or Codex session lists the seance tools and can answer a question about an earlier session by calling them.
- Goal: no new third-party dependency; the server is part of the existing binary.
- Goal: `seance uninstall` leaves no registration behind.
- Non-goal: tools that write. No `restore` (writes into the source folders) and no `resume` (launches the agent inside itself). The model can tell the user to run `seance restore` or `seance resume`.
- Non-goal: Claude Code plugins or skills, and editing anyone's `CLAUDE.md` / `AGENTS.md`.
- Non-goal: HTTP transport. stdio only.
- **Anti-goal: seance editing a tool's config file itself.** A malformed write to `~/.claude.json` or `~/.codex/config.toml` would break the user's agent. Each CLI edits its own config through its own command.
- **Anti-goal: registering without the user knowing.** The install asks first and prints exactly what it ran.

## Approaches (user chose 1)

1. **MCP server in the binary, registered by `seance install` through each CLI's `mcp add` command.** Works in both tools; the model sees the tools without any per-user instruction. Chosen.
2. A Claude Code plugin with a skill. Claude Code only, and each user installs the plugin separately.
3. `seance install` appends a few lines to the user's global `CLAUDE.md` / `AGENTS.md`. Edits files the user writes by hand, and conflicts with the source-folder rule more directly.

## Rule change (user approved the direction; wording to approve with this doc)

`AGENTS.md` (Non-negotiables) and `docs/coding-conventions.md` rule 2 gain one exception, worded as:

> `seance install` may register, and `seance uninstall` may unregister, the seance MCP server by running `claude mcp add|remove` and `codex mcp add|remove`. Install asks first. seance never opens or writes those tools' config files itself.

## Design

### `seance mcp`

A new subcommand that speaks MCP over stdio: JSON-RPC 2.0, one JSON message per line on stdin and stdout. stdout carries protocol messages only; diagnostics go to stderr. The process exits when stdin closes.

Methods handled:

| Method | Response |
|---|---|
| `initialize` | `protocolVersion`, `capabilities: {tools: {}}`, `serverInfo: {name: "seance", version}`, and short `instructions` (the same guidance as the tool descriptions). |
| `notifications/initialized`, any other notification | none |
| `ping` | `{}` |
| `tools/list` | the three tools below |
| `tools/call` | the tool result |
| anything else | JSON-RPC error `-32601` |

Malformed JSON gets error `-32700` with a null id; the server keeps reading. `protocolVersion`: echo the client's requested version when it is one of `2025-06-18`, `2025-03-26`, `2024-11-05`, otherwise answer `2025-06-18`.

A tool failure (no index yet, no session matches, ambiguous prefix, unreadable backup) is a normal result with `isError: true` and a one-line text the model can act on, for example "no index yet; ask the user to run `seance sync`" or the candidate list for an ambiguous prefix. JSON-RPC errors are only for protocol faults.

Each call opens `state.db` with `index.OpenReadOnly` and closes it before replying, so a long-lived server never holds the database across a `sync` or `reindex`.

### Tools

All three are read-only and return one text content item. Rows use the CLI's `sessionLine` format, but with the full native id instead of the 8-character prefix, so the model can pass it back without ambiguity.

- **`search_sessions`** `{query: string, limit?: integer (default 10, max 50)}`
  Wraps `db.Search`. Each hit is its session line plus the snippet, as `seance search` prints them.
- **`list_sessions`** `{project?: string, harness?: "claude"|"codex", deleted_only?: boolean, limit?: integer (default 20, max 100)}`
  Wraps `db.List` (subagents excluded), newest first, cut to `limit`, with a final line "N more not shown" when cut. `project` is an exact working-directory path.
- **`read_session`** `{key: string, offset?: integer (default 0), max_chars?: integer (default 8000, max 20000)}`
  Resolves `key` like `seance show` (prefix of 8+ characters, subagent keys included), renders the transcript with `index.WriteTranscript`, and returns the runes `[offset, offset+max_chars)`. A cut page starts with a line `-- characters <offset>-<end> of <total>; next: read_session offset=<end> --` (no header when the page reaches the end) and ends with a line `-- more: call read_session with offset=<next> (<total> characters in all) --`. The cut is on rune boundaries; cutting mid-message is fine. The limits are small because Claude Code limits MCP tool output (`MAX_MCP_OUTPUT_TOKENS`, default 25,000 tokens) and Korean text is about one token per character.

Tool descriptions are the part that makes the model reach for seance, so they state when to use the tool, not only what it does. Draft:

- `search_sessions`: "Full-text search over the user's past Claude Code and Codex sessions, including sessions the tools have deleted. Use it when the user refers to earlier work ('last time', 'what did we decide', 'that session about X') or when context from a previous session would help. Matches the query as one exact phrase, so search for a short distinctive phrase."
- `list_sessions`: "List the user's past Claude Code and Codex sessions, newest first. Pass `project` as the current working directory to see earlier sessions of this project."
- `read_session`: "Read the transcript of one past session found with search_sessions or list_sessions. Long transcripts come in pages; follow the offset in the last line."

### Registration in `seance install`

After the first sync (so a failure here never blocks the backup setup), for each CLI in order `claude`, `codex`:

1. Look the CLI up on `PATH` (`exec.LookPath`). Not found: print "claude not found; skipped MCP registration" and continue.
2. Ask once, for all found CLIs together: `Let Claude Code and Codex search your past sessions through MCP? [Y/n]`. Enter means yes, because the point of the feature is that installers get it; they still see the question. When stdin is not a terminal, do not ask and do not register: print the two commands instead, so scripted installs stay unchanged.
3. Register with the absolute path of the running binary (the same resolved path the launchd plist uses), so it works even when `~/.local/bin` is not on `PATH`:
   - `claude mcp remove --scope user seance` (a "not found" failure is ignored), then `claude mcp add --scope user seance -- <exe> mcp`
   - `codex mcp remove seance` (ignored likewise), then `codex mcp add seance -- <exe> mcp`
   Remove-then-add makes a re-install idempotent and picks up a moved binary.
4. Print each command that ran and its result. A failed `add` is reported with the CLI's output and the command to run by hand; install still exits 0, because the backup part succeeded.

`seance install --no-mcp` skips steps 2–4 (my call: a way to opt out without answering a prompt).

### Unregistration in `seance uninstall`

For each CLI found on `PATH`, run its `mcp remove` for `seance` without asking (it undoes what install did) and ignore "not found". Backups stay, as today.

### `doctor`

One line per CLI, informational, never failing: `mcp: claude ✓ registered` / `not registered (run seance install)` / `claude not installed`, from `claude mcp get seance` and `codex mcp get seance`. A registration whose command is not the current binary path says so. (`claude mcp get` takes about a second, so `doctor` gets that much slower when Claude Code is installed.)

### Tests

- The JSON-RPC loop is a function over an `io.Reader` / `io.Writer`; tests drive it with scripted lines against a fixture index (`t.TempDir()`, synthetic sessions as in `internal/index` tests): initialize version echo and fallback, `tools/list` names and schemas, each tool's output, paging (offset, `max_chars`, multibyte text cut on rune boundaries, the "more" line), `isError` for missing index / unknown key / ambiguous prefix, `-32700` then continued reading, `-32601`, notifications get no reply.
- Running the CLIs goes through a replaceable function variable (as `launchctlPrint` in `doctor.go`); tests assert the exact argument lists for install, re-install, uninstall, a missing CLI, non-terminal stdin, and `--no-mcp`. Default `go test` never runs `claude` or `codex`.
- Manual verification (in the PR): `seance install` on a real machine, then a new Claude Code session and a new Codex session each list the tools and answer a question about an earlier session; `seance uninstall` removes both registrations.

### Docs

README.md and README.ko.md: a short "Use it from Claude Code and Codex" section, the `seance mcp` line in Commands, and the install paragraph mentions the question. AGENTS.md and `docs/coding-conventions.md`: the rule change above.

## Known limits and risks (accepted unless the owner says otherwise)

- **Every session, any project.** An agent working in one project can read sessions from every other project, including anything pasted into them (keys, customer data). This matches what the CLI already allows the same user. Narrowing to the current project would cost the cross-project questions that make the feature useful.
- **Old transcripts are untrusted text.** A past session may contain web pages or files that carried instructions; reading it puts that text into the model's context. MCP clients treat tool output as data, but the risk is real. The tool results do not try to filter it.
- Registration depends on each CLI's `mcp add|remove|get` command surface; a future CLI change can break it. Install reports the failure and prints the manual command.
- Claude Code starts the server per session; each tool call opens the database, which is cheap at the sizes seance sees.

## Left to the builder

- Exact wording of messages, as long as each says what happened and what to do next.
- How to detect "not found" from each CLI's `remove` (exit code or message).
- Whether `doctor` reads `get` output as JSON when a CLI offers it.
