# MCP Server Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `seance mcp` serves read-only session tools over MCP stdio, and `seance install` registers it with Claude Code and Codex (after asking) so agents use seance on their own.

**Architecture:** Everything lives in `cmd/seance` (package `main`), next to the CLI commands it reuses (`sessionLine`, `index.Resolve`, `index.WriteTranscript`). `mcp.go` is a JSON-RPC loop over `io.Reader`/`io.Writer` plus three tool handlers. `mcp_register.go` runs each CLI's own `mcp add|remove|get` through replaceable function variables, called from `runInstall`, `runUninstall`, and `doctorChecks`.

**Tech Stack:** Go standard library only (`bufio`, `encoding/json`, `os/exec`, `runtime/debug`). No new dependencies.

**Spec:** [docs/superpowers/specs/2026-12-29-mcp-server-design.md](../specs/2026-12-29-mcp-server-design.md). Read it whole before starting; the tool descriptions and the rule wording are fixed text from it.

## Global Constraints

- No new third-party dependencies beyond `modernc.org/sqlite`.
- seance never opens or writes `~/.claude.json`, `~/.claude/`, or `~/.codex/` for registration; only the CLIs' own `mcp add|remove|get` commands touch them.
- Tools are read-only: `search_sessions`, `list_sessions`, `read_session`. No restore or resume tool.
- Limits: search default 10 / max 50; list default 20 / max 100; read `max_chars` default 8000 / max 20000 (a cut page starts with a `-- characters <offset>-<end> of <total>; next: read_session offset=<end> --` header; Claude Code limits MCP tool output, `MAX_MCP_OUTPUT_TOKENS` default 25,000 tokens, and Korean text is about one token per character). A value ≤ 0 means the default; a value above the max is clamped to the max.
- Supported protocol versions: `2025-06-18`, `2025-03-26`, `2024-11-05`; fallback `2025-06-18`.
- stdout of `seance mcp` carries protocol messages only; anything else goes to stderr.
- Default `go test` never runs `claude`, `codex`, or `launchctl`, and never touches the real `~/.claude`, `~/.codex`, or `~/Library` (use `homeConfig(t)` / `t.TempDir()`).
- English for code, comments, docs, commits. README.md and README.ko.md change together.
- No AI attribution in commits or PRs. Branch `feat/61-mcp-server`; PR title `feat: let Claude Code and Codex use seance through MCP`; body `Closes #61`.

## Review Focus

1. A client that uses string ids (`"id":"abc"`) or id `0`: the reply echoes the id byte for byte. Pinned by `TestServeMCP_EchoesID` (Task 1).
2. A Korean or emoji transcript cut by `max_chars`: the page is valid UTF-8 and pages join back to the full text. Pinned by `TestReadSession_PagesMultibyte` (Task 1).
3. The server starts before the first sync ever ran, then a sync creates `state.db`: the first call is `isError`, a later call in the same server works, and `seance mcp` never creates `state.db`. Pinned by `TestServeMCP_IndexAppearsLater` (Task 1).
4. Re-install after the binary moved: remove is called first and add carries the new absolute path. Pinned by `TestSetupMCP_ReinstallRemovesThenAdds` (Task 2).
5. The user answers `n`, or presses Ctrl-D (EOF) at the prompt: nothing is registered and install's exit code is unchanged. Pinned by `TestSetupMCP_Declined` (Task 2).

---

### Task 1: `seance mcp` — protocol loop and tools

**Files:**
- Create: `cmd/seance/mcp.go`, `cmd/seance/mcp_test.go`
- Modify: `cmd/seance/main.go` (add `"mcp": runMCP` and a usage line `  mcp         MCP server on stdio for Claude Code and Codex`)
- Modify: `cmd/seance/query.go` (`sessionLine`: share formatting with a full-id variant; CLI output unchanged), `cmd/seance/restore_test.go` (helper split below)

**Interfaces:**
- Produces: `func runMCP(args []string) int`; `func serveMCP(c source.Config, in io.Reader, out io.Writer) error`.
- Consumes: `index.OpenReadOnly`, `(*DB).Search`, `(*DB).List`, `(*DB).Resolve`, `index.AmbiguousError`, `index.ErrNotFound`, `index.WriteTranscript`, `sessionLine` (query.go), test helpers `homeConfig`, `cliSession` (`cliUUID` is the main session id), `capture`.
- Test helper to add in `restore_test.go`: split the file-writing part out of `cliSession` as `writeClaudeSession(t *testing.T, c source.Config, id, text string)` (writes one user message with that text under `cliProj`); `cliSession` keeps its behavior by calling it.

Fixed behavior (from the spec, plus these decisions):
- One JSON message per line. Read with `bufio.Scanner`, buffer max 4 MiB; a scanner error ends `serveMCP` with that error. Blank lines are skipped. Write each reply with a `json.Encoder` (one line each), `SetEscapeHTML(false)`.
- A message without an `id` member is a notification: never answered. Keep `id` as `json.RawMessage` and echo it unchanged.
- Parse error → `{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"parse error"}}`, keep reading. Unknown method → `-32601`. `tools/call` with an unknown tool name → `-32602` `unknown tool: <name>`.
- `initialize` result: `protocolVersion` (spec rule), `capabilities: {"tools":{}}`, `serverInfo: {"name":"seance","version":<v>}` where `<v>` is `debug.ReadBuildInfo().Main.Version`, or `"dev"` when unavailable or empty, and `instructions`: `seance keeps the user's past Claude Code and Codex sessions, including ones the tools deleted. When the user refers to earlier work, search them with search_sessions, then read one with read_session.`
- `tools/list`: the three tools with the spec's descriptions verbatim and JSON Schema `inputSchema` objects (`required: ["query"]` / none / `["key"]`; `harness` has `enum: ["claude","codex"]`).
- `tools/call` result: `{"content":[{"type":"text","text":...}],"isError":<bool>}`. Bad arguments (missing or empty `query`/`key`, wrong JSON types, negative `offset`) → `isError` with a one-line reason.
- Each call: if `<DataDir>/state.db` does not exist → `isError` `no index yet; ask the user to run "seance sync"`. Otherwise `index.OpenReadOnly`, run, close before replying.
- Session lines use the full native id (`sessionLine` today cuts to 8). Search hits print the line then `"    " + snippet` (whitespace collapsed as `runSearch` does). No hits → text `no sessions match`. List cut to `limit` adds a last line `<n> more not shown`; no rows → `no sessions`.
- `read_session`: `db.Resolve(key)`; `ErrNotFound` → `isError` `no session matches <key>`; ambiguous → `isError` `ambiguous key, candidates:` plus one full-id line per candidate. Render with `WriteTranscript` into a buffer, convert to runes, return `[offset, min(offset+max, total))`. If cut, append `\n-- more: call read_session with offset=<next> (<total> characters in all) --`. `offset > total` → `isError` `offset <o> is past the end (<total> characters in all)`; `offset == total` returns empty text without the more line.
- `runMCP`: no arguments accepted (any → usage on stderr, exit 2); `loadConfig` error → stderr, exit 1; `serveMCP` error → stderr, exit 1; clean EOF → exit 0.

- [ ] **Step 1: Write the failing tests in `cmd/seance/mcp_test.go`**

Drive `serveMCP` with a `strings.Reader` of request lines and decode each output line. A helper `mcpCall(t, c, lines ...string) []map[string]any` keeps the tests short. Tests and their assertions:
- `TestServeMCP_Initialize`: request version `2025-03-26` → echoed; `1999-01-01` → `2025-06-18`; `serverInfo.name == "seance"`; `capabilities.tools` present.
- `TestServeMCP_EchoesID`: ids `"abc"`, `0`, `7` come back byte-identical (compare raw JSON); `notifications/initialized` and an id-less `ping` produce no output line.
- `TestServeMCP_Errors`: `not json` → code `-32700`, id null, and the next line's `ping` still answers `{}`; `foo/bar` → `-32601`; `tools/call` name `nope` → `-32602`.
- `TestServeMCP_ToolsList`: names are exactly `search_sessions`, `list_sessions`, `read_session`; each `inputSchema.type == "object"`; `read_session` requires `key`.
- `TestServeMCP_IndexAppearsLater`: one `serveMCP` running in a goroutine over an `io.Pipe`, with `c := homeConfig(t)` and no sync. First `search_sessions{query:"hi"}` → `isError`, text contains `seance sync`, and `state.db` still does not exist. Then `writeClaudeSession(t, c, cliUUID, "hi")` and `runSync(nil)`, and a second request on the same pipe → not `isError`, text contains `cliUUID` in full.
- `TestSearchAndList`: after `cliSession(t)`, `search_sessions{query:"hi"}` contains the full `cliUUID` and an indented snippet line; `list_sessions{}` contains `cliUUID` but not the subagent id; after `writeClaudeSession` of a second id and another `runSync(nil)`, `list_sessions{limit:1}` ends with `1 more not shown`; `list_sessions{harness:"codex"}` → `no sessions`; `search_sessions{query:""}` → `isError`.
- `TestReadSession_Pages`: `read_session{key: cliUUID[:8]}` returns the same text as `WriteTranscript`; `max_chars:5` returns 5 runes then the more line with `offset=5`; `offset:` past the end → `isError`; key `99999999` → `isError` `no session matches`.
- `TestReadSession_PagesMultibyte`: a session written with `writeClaudeSession` whose text is `"안녕하세요 세계 🙂 끝"`; pages of `max_chars:3` are each `utf8.ValidString` and, with the more lines stripped, concatenate to the full transcript.
- `TestRunMCP_Args`: `runMCP([]string{"x"}) == 2`.

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./cmd/seance -run 'MCP|SearchAndList|ReadSession' -v`
Expected: FAIL (`undefined: serveMCP`).

- [ ] **Step 3: Implement `serveMCP` and `runMCP` in `cmd/seance/mcp.go`, register the command in `main.go`, and factor `sessionLine` in `query.go`**

Keep `sessionLine(s)` printing the 8-character prefix (existing CLI tests pin it) and add the full-id variant through a shared helper.

- [ ] **Step 4: Run the tests and the full check**

Run: `go test ./cmd/seance -run 'MCP|SearchAndList|ReadSession' -v && ./scripts/check.sh`
Expected: PASS.

- [ ] **Step 5: Manual smoke test**

Run: `go build -o /tmp/seance-mcp ./cmd/seance && printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}' '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' | /tmp/seance-mcp mcp` (use the scratchpad instead of `/tmp` if one is given).
Expected: two JSON lines, the second listing three tools. Do not paste real session text into the report.

- [ ] **Step 6: Commit**

```bash
git add cmd/seance/mcp.go cmd/seance/mcp_test.go cmd/seance/main.go cmd/seance/query.go cmd/seance/restore_test.go
git commit -m "feat: add seance mcp, an MCP server with read-only session tools"
```

---

### Task 2: Register in `install`, unregister in `uninstall`, rule change

**Files:**
- Create: `cmd/seance/mcp_register.go`, `cmd/seance/mcp_register_test.go`
- Modify: `cmd/seance/launchd.go` (`runInstall`: parse `--no-mcp`, call `setupMCP` after `runSync`; `runUninstall`: call `teardownMCP`; extract the executable resolution into `resolvedExe`)
- Modify: `AGENTS.md` (Non-negotiables, first bullet), `docs/coding-conventions.md` (Data safety rule 2)

**Interfaces:**
- Produces (Task 3 uses these):
  - `type mcpClient struct{ Bin, Label string; Add, Remove, Get func(exe string) []string }` and `var mcpClients = []mcpClient{...}` in order claude, codex.
  - `var lookPath = exec.LookPath`
  - `var runCLI = func(name string, args ...string) (string, error)` (combined output)
  - `var stdinIsTerminal = func() bool` (`os.Stdin.Stat()` has `os.ModeCharDevice`)
  - `func resolvedExe() (string, error)` (`os.Executable` + `filepath.EvalSymlinks`)
  - `func setupMCP(w io.Writer, in io.Reader, exe string, noMCP bool)` and `func teardownMCP(w io.Writer)`
- Arguments, exactly:
  - claude: Remove `mcp remove --scope user seance`; Add `mcp add --scope user seance -- <exe> mcp`; Get `mcp get seance`; Label `Claude Code`.
  - codex: Remove `mcp remove seance`; Add `mcp add seance -- <exe> mcp`; Get `mcp get seance`; Label `Codex`.

Fixed behavior:
- `setupMCP`: if `noMCP`, print `MCP registration skipped (--no-mcp)` and return. For each client not found by `lookPath`, print `<bin> not found; skipped MCP registration`. If none found, return. If `!stdinIsTerminal()`, print `MCP not registered (not a terminal). To register, run:` and, per found client, `  <bin> <Add args>` with the exe single-quoted (`'` → `'\''`, as `internal/restore` quotes cwd); return. Otherwise print the prompt `Let <labels joined by " and "> search your past sessions through MCP? [Y/n] ` and read one line from `in`: a trimmed, lowercased answer of `""` (Enter) / `y` / `yes` is yes; anything else, or EOF with no input, is no (`MCP registration skipped`). On yes, per found client: run Remove (ignore its error and output), then Add; on success print `registered seance with <Label>`; on failure print `could not register with <Label>: <err>: <trimmed output>` and `  run by hand: <bin> <Add args>`.
- `runInstall`: flags parsed with a `flag.FlagSet` before any side effect; a bad flag returns 2. After `code := runSync(nil)`, call `setupMCP(os.Stdout, os.Stdin, exe, noMCP)` and return `code`.
- `teardownMCP`: per client found by `lookPath`, run Remove; on success print `removed seance from <Label>`; ignore failures. Called in `runUninstall` after the plist is removed; it never changes the exit code.
- Rule text: append the spec's "Rule change" sentence verbatim to `docs/coding-conventions.md` rule 2 and to the AGENTS.md bullet that forbids modifying `~/.claude` / `~/.codex` (keep the restore exception as is).

- [ ] **Step 1: Write the failing tests in `cmd/seance/mcp_register_test.go`**

A helper `fakeCLIs(t, found map[string]bool, fail map[string]bool, terminal bool) *[]string` replaces `lookPath`, `runCLI`, `stdinIsTerminal` (restored with `t.Cleanup`) and records each call as `"<bin> <args joined by space>"`; `fail` keys are `"<bin> add"` / `"<bin> remove"`. Tests:
- `TestSetupMCP_RegistersBoth`: both found, terminal, input `"\n"` → calls exactly `claude mcp remove --scope user seance`, `claude mcp add --scope user seance -- /opt/s mcp`, `codex mcp remove seance`, `codex mcp add seance -- /opt/s mcp`; output contains `Claude Code and Codex` and both `registered seance with` lines.
- `TestSetupMCP_ReinstallRemovesThenAdds`: remove fails (already absent) for claude → add still runs with exe `/new/path/seance`; for each client the remove call comes before the add call.
- `TestSetupMCP_Declined`: inputs `"n\n"` and `""` (EOF) → no calls; output contains `skipped`.
- `TestSetupMCP_OnlyCodex`: claude not found → prompt says `Let Codex search`, output has `claude not found`, only codex calls.
- `TestSetupMCP_NotTerminal`: no calls; output has both by-hand commands, exe `/a b/seance` printed as `'/a b/seance'`.
- `TestSetupMCP_NoMCP` and `TestSetupMCP_NoneFound`: no calls, no prompt.
- `TestSetupMCP_AddFails`: `claude add` fails → output has `could not register with Claude Code` and `run by hand`; codex still registered.
- `TestTeardownMCP`: both found → calls exactly the two remove commands; a failing remove prints no `removed` line for that client.
- `TestRunInstall_BadFlag`: `runInstall([]string{"--bogus"}) == 2` (parsing happens before any side effect).

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./cmd/seance -run 'SetupMCP|TeardownMCP|RunInstall_BadFlag' -v`
Expected: FAIL (`undefined: setupMCP`).

- [ ] **Step 3: Implement `mcp_register.go`, wire `runInstall` / `runUninstall`, update AGENTS.md and coding conventions**

- [ ] **Step 4: Run the tests and the full check**

Run: `go test ./cmd/seance -run 'SetupMCP|TeardownMCP|RunInstall_BadFlag' -v && ./scripts/check.sh`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add cmd/seance/mcp_register.go cmd/seance/mcp_register_test.go cmd/seance/launchd.go AGENTS.md docs/coding-conventions.md
git commit -m "feat: register the MCP server in install and remove it in uninstall"
```

---

### Task 3: `doctor` lines and READMEs

**Files:**
- Modify: `cmd/seance/doctor.go` (`doctorChecks` appends two checks), `cmd/seance/doctor_test.go` (`doctorSetup` stubs the CLIs; new test)
- Modify: `README.md`, `README.ko.md`

**Interfaces:**
- Consumes from Task 2: `mcpClients`, `lookPath`, `runCLI`, `resolvedExe`.
- Produces: `func mcpChecks() []check`.

Fixed behavior:
- One check per client, named `mcp: <bin>`, always `OK: true`. Detail:
  - not found by `lookPath` → `not installed`
  - Get fails, or its output contains `No MCP server named` → `not registered; run seance install`
  - output contains the `resolvedExe()` path → `registered`
  - otherwise → `registered with another command; run seance install`
- `doctorSetup` stubs `lookPath` to always fail (restored with `t.Cleanup`), so the existing doctor tests never run a real CLI and their counts stay correct.
- README.md (and the same in README.ko.md, in Korean):
  - Install: after the `seance install` paragraph, one sentence: install asks whether Claude Code and Codex may search past sessions through MCP; `--no-mcp` skips it.
  - New section `## Use it from Claude Code and Codex` after Usage: what gets registered (`seance mcp`, the three read-only tools), that the agent calls them on its own when you refer to earlier work, an example prompt ("what did we decide about retries in the payment session last week?"), that `seance uninstall` removes the registration, and the cross-project note from the spec's Known limits in one sentence.
  - Commands: `seance install [--no-mcp]` and a line `seance mcp                 MCP server on stdio (started by Claude Code or Codex)`; the `doctor` line adds `MCP registration`.
  - Korean section title: `## Claude Code·Codex에서 쓰기`.

- [ ] **Step 1: Write the failing test `TestDoctor_MCPChecks` in `doctor_test.go`**

Table over stubbed `lookPath`/`runCLI` (exe from `resolvedExe()` in the test): not installed → `not installed`; Get output `No MCP server named "seance"` → `not registered`; output containing the exe path → `registered`; output with `/elsewhere/seance` → `registered with another command`; every case `OK == true`. Also assert `doctorChecks` contains `mcp: claude` and `mcp: codex`.

- [ ] **Step 2: Run it and see it fail**

Run: `go test ./cmd/seance -run TestDoctor -v`
Expected: FAIL (`undefined: mcpChecks`).

- [ ] **Step 3: Implement `mcpChecks`, append it in `doctorChecks`, stub in `doctorSetup`, write both README changes**

- [ ] **Step 4: Run the full check**

Run: `./scripts/check.sh`
Expected: PASS, and `grep -c 'seance mcp' README.md README.ko.md` shows at least 1 for each.

- [ ] **Step 5: Commit**

```bash
git add cmd/seance/doctor.go cmd/seance/doctor_test.go README.md README.ko.md
git commit -m "feat: show MCP registration in doctor; document the MCP server"
```

---

### After the tasks: manual verification on a real machine (controller, not a subagent)

Needs the owner's yes first, because it changes the real Claude Code and Codex configs: build and run `./dist/install.sh`, answer yes, check `claude mcp get seance` and `codex mcp get seance`, start a new Claude Code session and a new Codex session and ask about an earlier session, then report what happened in the PR body (no real session text, paths, or counts).
