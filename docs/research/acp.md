# Agent Client Protocol and the Claude Code ACP adapter: research (retrieved 2026-12-16)

Versions researched:

- ACP schema release `schema-v1.39.0` (tag commit `0514d64fa228df0b9def0446829d49046fc2e0f4`, published 2026-12-16T13:44:46Z).
- `@agentclientprotocol/claude-agent-acp` 0.118.1 (npm; `gitHead` `37be4f3713172c663ab048485f34e683e117bdc7` = tag `v0.118.1`, released 2026-12-16T14:24:14Z).
- `github.com/coder/acp-go-sdk` v0.20.0 (tag commit `6217b27711bef6b0c461f8041090c6b79f69e64b`, released 2026-11-18).
- Claude Code docs from code.claude.com as `.md` pages and the Claude Code CHANGELOG (top entry 2.1.351), both fetched on 2026-12-16.
- `@agentclientprotocol/codex-acp` 2.16.1, Gemini CLI 0.74.0, OpenCode 1.19.6 (tags cloned).

Nothing that was downloaded was run. Everything below comes from reading the schema, the docs and the source, not from running the adapter.

Short names for sources. Paths are relative to the repo root at the tag named:

- **[ACP]** github.com/agentclientprotocol/agent-client-protocol at `schema-v1.39.0`
- **[ADP]** github.com/agentclientprotocol/claude-agent-acp at `v0.118.1`
- **[GO]** github.com/coder/acp-go-sdk at `v0.20.0`
- **[CC x]** https://code.claude.com/docs/en/x.md, with line numbers in the fetched file
- **[CL]** https://raw.githubusercontent.com/anthropics/claude-code/main/CHANGELOG.md, cited by version heading

## Answers

### 1. ACP spec at schema-v1.39.0

**Files.** The GitHub release `schema-v1.39.0` has four assets. They are byte-identical to `schema/v1/*` at the tag; the sha256 digests were checked against `gh release view`.

| asset | bytes | sha256 |
|---|---|---|
| `schema.json` (stable) | 332519 | `db91ef5f4f7b2d3ef00be47ecc0ce0ae8212a54e4f7b4b657ae08a86a85b7079` |
| `schema.unstable.json` | 457997 | `2a253ff749172d3a30b3bbf5ff16796d1caa53c685f5d805f48b7a5c6ab68d3e` |
| `meta.json` | 1329 | `b3e1d9bd2338503472ffb964cba2e26f7d553bbccf0034590c50601c6655374f` |
| `meta.unstable.json` | 1881 | `21740b30eee42e5d02f385f2ecbc38fe9c11219c12e5551248ab75a6af6b5b51` |

- `docs/research/acp-schema.json` in this repo is the stable `schema.json`: JSON Schema 2020-12, title "Agent Client Protocol", 216 `$defs`. Each method type carries `x-method` and `x-side`.
- The unstable schema adds 70 `$defs`. It is not copied here. Get it from `https://github.com/agentclientprotocol/agent-client-protocol/releases/download/schema-v1.39.0/schema.unstable.json`.
- The repo also has a draft protocol v2 in `schema/v2/`, whose meta says `"version": 2`.
- What changed in 1.39.0: session options became stable; unstable `token_usage` updates and `cumulativeUsage` were added; session rewind became v2-only [ACP schema/v1/CHANGELOG.md, 1.39.0 entry; schema/v1/Cargo.toml `version = "1.39.0"`].

**Wire basics.**

- JSON-RPC 2.0, UTF-8.
- The only defined transport is stdio. Messages are delimited by `\n` and MUST NOT contain embedded newlines. The agent MUST NOT write anything to stdout that is not an ACP message. A Streamable HTTP transport is only an RFD so far [ACP docs/protocol/v1/transports.mdx:6-24].
- `protocolVersion` is an integer (uint16) and is `1` for v1. The client sends the latest version it supports; the agent answers with the same version, or with its own latest [initialization.mdx:91-99].
- A capability left out of `initialize` counts as unsupported [initialization.mdx:109]. A capability object `{}` means supported; omitted or `null` means unsupported.
- Every agent must support `session/new`, `session/prompt`, `session/cancel` and `session/update` [initialization.mdx:325]. Every agent must accept `text` and `resource_link` prompt content [:279].
- Extension methods and notifications start with `_`. Extension data goes in `_meta`, which is allowed on every object.

**Client → agent methods.** "Stable" means the method is in `meta.json`/`schema.json`; "unstable" means it is only in `meta.unstable.json`/`schema.unstable.json`.

| wire name | kind | status | gated by | params | result |
|---|---|---|---|---|---|
| `initialize` | request | stable | — | `protocolVersion`, `clientCapabilities?`, `clientInfo?` {name, title?, version} | `protocolVersion`, `agentCapabilities?`, `authMethods?` [AuthMethod], `agentInfo?` |
| `authenticate` | request | stable | an id from `authMethods` | `methodId` | `{}` |
| `logout` | request | stable | `agentCapabilities.auth.logout` | `{}` | `{}` |
| `auth/status` | request | stable | `agentCapabilities.auth.status` | `{}` | `state` (authenticated, unauthenticated, not_required, unknown, other), `accounts?` [{label, description?, active?, name?, email?, organization?}] |
| `session/new` | request | stable | — | `cwd` (absolute), `mcpServers` [McpServer], `additionalDirectories?` ¹, `systemPrompt?` ², `configOptions?` ³ | `sessionId`, `modes?` {currentModeId, availableModes [{id, name, description?}]}, `configOptions?` [SessionConfigOption] |
| `session/load` | request | stable | `agentCapabilities.loadSession` | `sessionId`, `cwd`, `mcpServers`, `additionalDirectories?` ¹, `systemPrompt?` ², `configOptions?` ³ | `modes?`, `configOptions?` (sent after the full replay) |
| `session/resume` | request | stable | `sessionCapabilities.resume` | same as load, but `mcpServers` is optional | `modes?`, `configOptions?` (no replay) |
| `session/list` | request | stable | `sessionCapabilities.list` | `cwd?` (absolute), `cursor?`; unstable adds `archived?` (exclude, include, only) | `sessions` [{sessionId, cwd, additionalDirectories?, title?, updatedAt?}], `nextCursor?` |
| `session/delete` | request | stable | `sessionCapabilities.delete` | `sessionId` | `{}` |
| `session/close` | request | stable | `sessionCapabilities.close` | `sessionId` | `{}` |
| `session/options` | request | stable since 1.39.0 | `sessionCapabilities.options` | `cwd`, `additionalDirectories?`, `sessionId?` | `modes?`, `configOptions?` |
| `session/set_title` | request | stable | `sessionCapabilities.title` | `sessionId`, `title` | `title` (the title the agent stored) |
| `session/set_mode` | request | stable | `modes` returned by session setup | `sessionId`, `modeId` | `{}` |
| `session/set_config_option` | request | stable | `configOptions` returned by setup; a boolean option needs client `session.configOptions.boolean` | `sessionId`, `configId`, `value` (a value-id string), or `type: "boolean"` with `value` | `configOptions` (the full set) |
| `session/prompt` | request | stable | content types gated by `promptCapabilities` | `sessionId`, `prompt` [ContentBlock] | `stopReason` |
| `session/cancel` | notification | stable | — | `sessionId` | — |
| `session/fork` | request | unstable | `sessionCapabilities.fork` | `sessionId`, `cursorId?`, `cwd`, `additionalDirectories?`, `mcpServers?`, `systemPrompt?`, `configOptions?` | `sessionId` (new), `modes?`, `configOptions?` |
| `session/archive`, `session/unarchive` | request | unstable | `sessionCapabilities.archive` | `sessionId` | `{}` |
| `session/status` | request | unstable | `sessionCapabilities.status` | `sessionId` | `status`: open (in memory), saved (resumable), other |
| `providers/list`, `providers/set`, `providers/disable` | request | unstable | `agentCapabilities.providers` | provider id and config | provider list and current config |
| `quota/status` | request | unstable | `agentCapabilities.quota` | `{}` | `pools` [{poolId, label?, description?, url?, state?, meters}] |
| `mcp/message` | notification | unstable | `mcpCapabilities.acp` | an MCP-over-ACP message | — |

¹ Needs `sessionCapabilities.additionalDirectories`; paths are absolute. ² Needs `sessionCapabilities.systemPrompt`. Its shape is {mode: `append` or `override`, content [text blocks only]}; `override` also needs `sessionCapabilities.systemPrompt.mode.override`. ³ Needs `sessionCapabilities.options`. Its shape is [{configId, value}].

Version 1.39 has no `session/set_model`, stable or unstable. A model is a config option with `category: "model"`.

**Agent → client methods.**

| wire name | kind | status | gated by | params | result |
|---|---|---|---|---|---|
| `session/update` | notification | stable | — | `sessionId`, `update` (SessionUpdate, below) | — |
| `session/request_permission` | request | stable | — | `sessionId`, `toolCall` (ToolCallUpdate), `options` [PermissionOption] | `outcome`: `{"outcome":"cancelled"}` or `{"outcome":"selected","optionId":…}` |
| `fs/read_text_file` | request | stable | `clientCapabilities.fs.readTextFile` | `sessionId`, `path` (absolute), `line?` (1-based), `limit?` | `content` |
| `fs/write_text_file` | request | stable | `clientCapabilities.fs.writeTextFile` | `sessionId`, `path`, `content` | `{}` |
| `terminal/create` | request | stable | `clientCapabilities.terminal` | `sessionId`, `command`, `args?`, `env?` [{name, value}], `cwd?`, `outputByteLimit?` | `terminalId` |
| `terminal/output` | request | stable | `terminal` | `sessionId`, `terminalId` | `output`, `truncated`, `exitStatus?` {exitCode?, signal?} |
| `terminal/wait_for_exit` | request | stable | `terminal` | `sessionId`, `terminalId` | `exitCode?`, `signal?` |
| `terminal/kill` | request | stable | `terminal` | `sessionId`, `terminalId` | `{}` |
| `terminal/release` | request | stable | `terminal` | `sessionId`, `terminalId` | `{}` |
| `elicitation/create` | request | stable | `clientCapabilities.elicitation.form` or `.url` | `message`, plus either `mode: "form"` {requestedSchema, scope} or `mode: "url"` {elicitationId, url, scope}. The scope is {sessionId, toolCallId?} or {requestId}. | `action`: `accept` {content?}, `decline` or `cancel` |
| `elicitation/complete` | notification | stable | `elicitation.url` | `elicitationId` | — |
| `auth/status_update` | notification | stable | agent advertises `auth.status` | `state`, `accounts?` (a full snapshot for the whole connection) | — |
| `quota/status_update` | notification | unstable | `agentCapabilities.quota` | `pools` | — |
| `mcp/message` | request | unstable | `mcpCapabilities.acp` | an MCP message | an MCP result |

- Either side can send `$/cancel_request` {requestId}. The receiver MUST still answer the original request, with a result or with error `-32800`. Either side may ignore `$/` notifications.
- The unstable schema also has proxy methods: `proxy/initialize` and `proxy/successor`.

**`session/update` variants.** The notification is `SessionNotification {sessionId, update}`, and the discriminator is `update.sessionUpdate`. 19 variants are stable and 3 are unstable (U).

| `sessionUpdate` | payload | gated by |
|---|---|---|
| `user_message_chunk`, `agent_message_chunk`, `agent_thought_chunk` | `content` (ContentBlock), `messageId?` | — |
| `tool_call` | `toolCallId`, `title`, `name?`, `kind?`, `status?`, `content?` [ToolCallContent], `locations?` [{path, line?}], `rawInput?`, `rawOutput?` | — |
| `tool_call_update` | `toolCallId`. Every other ToolCall field is optional; `content` and `locations` replace the whole collection. | — |
| `plan` | `entries` [{content, priority: high/medium/low, status: pending/in_progress/completed}] | — |
| `plan_update` | `plan`: {type `items`, planId, entries} or {type `markdown`, planId, content, path?} | client `plan` |
| `plan_removed` | `planId` | client `plan` |
| `available_commands_update` | `availableCommands` [{name, description, input? {hint}}] | — |
| `current_mode_update` | `currentModeId` | — |
| `config_option_update` | `configOptions` (the full set) | — |
| `session_info_update` | `title?`, `updatedAt?` (patch: omitted = unchanged, `null` = cleared) | — |
| `usage_update` | `used` (tokens in context, uint64), `size` (context window, uint64), `cost?` {amount (double), currency}; U adds `cumulativeUsage?` | — |
| `notice` | `severity` (info, warning, error, other), `title`, `description?`. Live only; not replayed. | client `session.notices` |
| `compaction_update` | `compactionId`, `status` (in_progress, completed, failed, cancelled, other), `summary?`, `error?` | client `session.compaction` |
| `compaction_summary_chunk` | `compactionId`, `content` | client `session.compaction` |
| `subagent_update` | child `sessionId`, `title?`, `description?`, `capabilities?` {cancel?}, `state?` (running, idle {stopReason?}, requires_action, unknown), `cwd?`, `additionalDirectories?` | client `subagents` |
| `session_message` | `messageId`, `senderSessionId?`, `recipientSessionId?`, `senderMessageId?`, `recipientMessageId?`, `content?` | client `subagents` |
| `session_message_chunk` | `messageId`, `content` | client `subagents` |
| U `prompt_suggestions_update` | `suggestions` [{prompt [ContentBlock]}] | client `session.promptSuggestions` |
| U `cursor_update` | `cursorId`, `capabilities?` {fork?}, `anchor?`: user_message, agent_message, agent_thought or session_message {messageId, position before/after}; tool_call {toolCallId, position}; compaction {compactionId, position} | client `session.cursors` |
| U `token_usage` | `usage` {totalTokens, inputTokens?, outputTokens?, thoughtTokens?, cachedReadTokens?, cachedWriteTokens?}, `model?` | client `session.tokenUsage` |

**Shared shapes.**

- **ContentBlock** (`type`):
  - `text` {text, annotations?}
  - `image` {data (base64), mimeType, uri?}
  - `audio` {data, mimeType}
  - `resource_link` {uri, name, title?, description?, mimeType?, size?}
  - `resource` {resource: {uri, text, mimeType?} or {uri, blob (base64), mimeType?}}
  - Annotations: {audience?, lastModified?, priority?}.
  - Gated by `promptCapabilities.image`, `.audio` and `.embeddedContext`.
- **ToolKind**: read, edit, delete, move, search, execute, think, fetch, switch_mode, other.
- **ToolCallStatus**: pending, in_progress, completed, failed.
- **ToolCallContent** (`type`): `content` {content}, `diff` {path (absolute), oldText?, newText}, `terminal` {terminalId}, `session` {sessionId}.
- **StopReason**: `end_turn`, `max_tokens`, `max_turn_requests`, `refusal`, `cancelled`.
- **PermissionOption**: {optionId, name, kind}. `kind` is one of `allow_once`, `allow_always`, `reject_once`, `reject_always`. The outcome is `cancelled` (the turn was cancelled before an answer) or `selected` with `optionId`.
- **McpServer**:
  - stdio: {name, command (absolute path), args [], env [{name, value}]}, with no `type`
  - `type: "http"`: {name, url, headers [{name, value}]}
  - `type: "sse"`: same fields as http
  - unstable `type: "acp"`: MCP over ACP
- **SessionConfigOption**:
  - Common fields: {id, name, description?, category?}. The category is one of mode, model, model_config, speed, thought_level, other.
  - Then either `type: "select"` {currentValue, options: a flat list [{value, name, description?}] or groups [{group, name, options}]}, or `type: "boolean"` {currentValue}.
- **AuthMethod**:
  - {id, name, description?}: the agent handles it in `authenticate`.
  - `type: "terminal"` {id, name, description?, args?, env?}: the client runs the agent binary with these args. Needs client `auth.terminal`.
- **Error codes**:
  - -32700, -32600, -32601, -32602, -32603 (standard JSON-RPC)
  - -32800 request cancelled
  - -32000 authentication required
  - -32002 resource not found
  - unstable: -32003 quota exceeded, -32004 overloaded

**Capabilities.**

- **Client** (`clientCapabilities`):
  - `fs` {readTextFile, writeTextFile}
  - `terminal` (bool: all of `terminal/*`)
  - `session` {compaction, configOptions {boolean}, notices; U: promptSuggestions, cursors, tokenUsage}
  - `subagents`, `plan`
  - `auth` {terminal}
  - `elicitation` {form, url}
- **Agent** (`agentCapabilities`):
  - `loadSession` (bool)
  - `promptCapabilities` {image, audio, embeddedContext}
  - `mcpCapabilities` {http, sse; U: acp}
  - `sessionCapabilities` {list, delete, additionalDirectories, systemPrompt {mode {override}}, options, title, resume, close; U: fork, archive, status}
  - `auth` {status, logout}
  - U: `providers`, `quota`

**What matters for history replay and resume.**

- **`session/load`.** The agent MUST replay the whole conversation as `session/update` notifications, with the same chunk and patch semantics as live delivery. It MUST answer the request only after every entry is streamed [session-setup.mdx:136, 191]. Compactions are replayed only to a client with `session.compaction`. Notices SHOULD NOT be replayed. Replayed `messageId`s are opaque [:138-147, 189].
- **`session/resume`.** The agent MUST NOT replay. It restores context, reconnects the requested MCP servers and returns; the response MAY include modes and config options [:207-270].
- **`session/fork` (unstable).**
  - The response carries no history. A client that wants to show it calls `session/load` on the new id, so agents that advertise fork SHOULD also advertise `loadSession`.
  - The new session's message ids can differ from the source's.
  - Without `cursorId`, the agent forks at the latest position it can [draft/session-fork.mdx:99-130].
- **Request contents on load and resume.**
  - The client MUST send the full `additionalDirectories` list again; stored roots are not restored implicitly.
  - The client SHOULD resend the same `systemPrompt` [session-setup.mdx:358-400].
  - `configOptions` on new, load and resume are applied in order, as if `session/set_config_option` were called for each [:426].
- **`cwd`.** It must be absolute. It is used no matter where the agent process was spawned, and it is the base for relative paths [:444-447].
- **`session/close`.** It cancels work as `session/cancel` does, then frees resources. It is idempotent; clients SHOULD treat `-32002` as a successful close [:312-330].
- **Active sessions.** A session is active on a connection from new, load or resume until close. Session-scoped requests for an unknown or inactive session SHOULD get `-32002` with `data.sessionId`. `session/set_title` and `session/options` are exceptions [error.mdx:53-59].
- **Cancel.**
  - The client SHOULD mark unfinished tool calls cancelled and MUST answer every pending `session/request_permission` with `cancelled`.
  - The agent may still send updates, then MUST answer `session/prompt` with `cancelled` [prompt-turn.mdx:646-665].
- **`session/list`.** Paging is by opaque cursor. Clients MUST NOT parse or persist cursors. Empty params return the first page [session-list.mdx:84, 172-177]. Agents can push `session_info_update` so that clients need not poll [:8].

### 2. `@agentclientprotocol/claude-agent-acp` 0.118.1

**Package and runtime.**

- The bin is `claude-agent-acp` → `dist/index.js` (a `#!/usr/bin/env node` script) [ADP package.json].
- `engines.node` is `>=22`. The license is Apache-2.0.
- Exact dependencies: `@agentclientprotocol/sdk` 2.15.0, `@anthropic-ai/claude-agent-sdk` 0.3.347, `diff` 9.0.0, `zod` 4.6.7 [ADP package.json; `npm view`].
- **The Claude CLI comes with the SDK.**
  - The adapter does not ship a `claude` itself. `@anthropic-ai/claude-agent-sdk` 0.3.347 (`claudeCodeVersion: "2.1.347"`, node >=18.14.0) ships the native `claude` binary as optional platform packages `@anthropic-ai/claude-agent-sdk-{darwin,linux,win32}-{x64,arm64}` plus `linux-{x64,arm64}-musl` [`npm view @anthropic-ai/claude-agent-sdk@0.3.347`].
  - The adapter picks the CLI in this order: `CLAUDE_CODE_EXECUTABLE`, then a `claude` next to a standalone executable, then the SDK platform package. It detects glibc vs musl on Linux [ADP src/claude-cli.ts:22-37, 156-191].
  - No separately installed `claude` is needed.
  - A CLI named by `CLAUDE_CODE_EXECUTABLE` must be Claude Code 2.1.327 or newer. The reason: MCP servers (since 2.1.326) and settings (since 2.1.327) are sent over stdin (`mcpServersDelivery`/`settingsDelivery: "initialize"`) [src/claude-cli.ts:71-100; README.md:52-54].
- **Standalone archives.** Each GitHub release attaches archives for Linux (glibc and musl), macOS and Windows, on x64 and arm64. Each holds `claude-agent-acp` plus `claude` and needs no Node install. For 0.118.1 they are 191–219 MB each [README.md:42-50; `gh release view v0.118.1`].
- **Flags and environment.**
  - `--cli …` hands the arguments to the claude binary; terminal logins use it [src/index.ts:14-43]. `--version` prints the version.
  - `CLAUDE_AGENT_LOGS=<dir>` writes `agent.log` [:65-84].
  - `CLAUDE_AGENT_ACP_PROTOCOL` is `v1`, `v2` or `auto` (the default). Under `auto`, a client that asks for protocolVersion 2 or higher gets v2; v2 is a preview [README.md:67-75].
  - The adapter exits when stdin closes [src/index.ts:98-101].
- **Release cadence.** 12 releases between 2026-11-23 and 2026-12-16, plus a `preview` dist-tag.

**Advertised capabilities.** From v1 `initialize` [src/v1/acp-agent.ts:1909-2062]:

- `protocolVersion: 1` and `loadSession: true`.
- `sessionCapabilities`: additionalDirectories, close, delete, fork (U), list, options, resume, status (U), systemPrompt, title. JetBrains AIR clients also get `subagents`.
- `promptCapabilities`: image and embeddedContext (no audio).
- `mcpCapabilities`: http, sse, acp.
- `auth`: logout and status. `quota` (U) and `providers` (U).
- `agentInfo`: {name `@agentclientprotocol/claude-agent-acp`, title `Claude Agent`, version}.
- `_meta.claudeCode.promptQueueing: true` and `_meta.authStatus` (an extension marker). At the top level, `_meta.sessionRead` and `_meta.steering.supported`.

**Session id, transcript file, fork.**

- **New session.** The ACP `sessionId` is a fresh `randomUUID()` and is passed to the SDK as `options.sessionId`. So the ACP sessionId equals the Claude session id [src/v1/acp-agent.ts:10964-10979, 11410-11413].
- **Load and resume** pass the same id as the SDK `resume` option; no new id is made [:10826, 11390].
- **Fork** makes a new UUID and passes SDK `forkSession` [:10966-10967, 11398]. A fork starts with the custom title `"<source title> (fork)"` [src/session-titles.ts:22-27].
- **Transcript path.** `<CLAUDE_CONFIG_DIR or ~/.claude>/projects/<encode(realpath(cwd))>/<sessionId>.jsonl` [src/paths.ts:4-12; src/session-index/project-dirs.ts:83-91; CC sessions.md:283].
  - `encode` replaces every character outside `[A-Za-z0-9]` with `-`.
  - A name longer than 200 characters is cut to 200 and gets `-` plus base36 of the absolute 32-bit string hash.
  - "the CLI (Bun) and the SDK (Node) compute different hashes, so a long name is matched by its prefix".
  - On macOS the path is NFC-normalized first [project-dirs.ts:1-61].
  - Only UUIDs are treated as transcript names [src/paths.ts:14-20].
- **Unknown id.** If load or resume names an id Claude Code doesn't know ("No conversation found with session ID"), the adapter returns ACP session-not-found (`-32002`) [src/v1/acp-agent.ts:11448-11462].

**Resuming sessions created in the TUI; cwd rules.**

- Any stored session can be resumed by id. `session/resume` and `session/load` both go through `getOrCreateSession`, which uses SDK `resume` [src/v1/acp-agent.ts:2419-2484, 10762-10826].
- The adapter's own transcript reads search every project directory, "A client may reopen a session from a worktree or normalized path" [src/resumed-session.ts:60-78, 303-330].
- Claude Code resolves `--resume <id>` "from any directory". It looks in the current project directory and its git worktrees first, then in every other project. The cross-project search resolves only "when exactly one other project holds a transcript with messages for it"; a hand-copied duplicate gives "not found" [CC sessions.md:161-168].
- `cwd` must be absolute and must exist on the machine; `additionalDirectories` entries must be absolute [src/v1/acp-agent.ts:10852-10885].
- Sessions made by the SDK, which includes this adapter, are left out of the TUI picker and out of `claude --continue`. `claude --resume <id>` still resumes them [CC sessions.md:151].
- **Two writers.** "If you resume the same session in two terminals or two `claude -p` runs at the same time, both write to one transcript. When you resume that session later, messages from one of them can be missing." [CC sessions.md:250].
  - The adapter has a writer guard, but only for AIR clients that declare `sessionWriterGuard` [src/v1/acp-agent.ts:2502-2547].
  - The guard reads Claude Code's undocumented live registry `<config>/sessions/<pid>.json`, with fields pid, sessionId, cwd, kind, entrypoint (`cli`, `sdk-ts`, `sdk-py`, `sdk-cli`), status (e.g. `busy`, `idle`), statusUpdatedAt and procStart [src/session-index/live-registry.ts:1-60; src/v1/session-writers.ts:1-25].
  - Claude Code documents `sessions/` as "one small file per running session, used to detect concurrent sessions and crashes" [CC claude-directory.md:348].
- **Open issue #1019 (2026-08-21).** A session made by native `claude --session-id <uuid>` and then resumed through the adapter ran a turn without the native history. It gave no error and echoed the same id. This was on adapter 0.70.0 with bundled 2.1.232 against an installed 2.1.235; version skew is the suspected cause. The issue is still open.

**Load and replay.**

- `session/load` replays the whole history as `session/update` and then answers. The replay includes history before compactions and is cut at a pending rewind point [src/v1/acp-agent.ts:2458-2484, 8714-8738].
- **`messageId`.** For assistant chunks it is the Anthropic API `message.id`; for user messages it is the transcript record `uuid`. It is "identical at `message_start`, on the consolidated assistant message, and in the persisted transcript", so live and replay match. Tool calls use the `tool_use` id as `toolCallId` [src/sdk-to-acp.ts:146-192].
- "A live v1 prompt is not reported to the client that sent it" [README.md:111-112].
- Replayed messages carry no timestamp (open #1307).
- `session/load` replays every subagent transcript up front, which made one long session take 100–170 s (open #1721).

**`session/list`.** It calls SDK `listSessions({dir: cwd, includeWorktrees: false})`, newest first, with page size 1000 and cursor `offset:N`. `title` is the SDK `summary`; `updatedAt` is the transcript's modification time [src/v1/acp-agent.ts:1592, 2553-2585].

**Permission requests.**

| optionId | kind | meaning |
|---|---|---|
| `allow-once` | allow_once | allow this call |
| `allow-with-updates` | allow_always | "Yes, and don't ask again …". Applies Claude permission updates; destinations are `session`, `userSettings`, `projectSettings`, `localSettings` [src/permissions/normalization.ts:20-24] |
| `allow-skill-exact`, `allow-skill-prefix` | allow_always | Skill rules |
| `exit-plan-auto`, `exit-plan-bypass`, `exit-plan-accept-edits` | allow_always | ExitPlanMode, switching to that mode |
| `exit-plan-default` | allow_once | ExitPlanMode, then Manual mode |
| `reject` | reject_once | deny |

- Sources: [src/permissions/options/shared.ts:4-41; src/permissions/options/tools.ts:22-97].
- `reject_always` is never offered.
- Order: allow_once, allow_always, others, reject. Reject comes first when Claude Code sets `defaultToNo` [src/permissions/options.ts:25-100].
- `AskUserQuestion` goes through ACP form elicitation. Without client `elicitation.form`, the tool is disallowed [src/v1/acp-agent.ts:9985-10002, 11081].

**Session modes.**

- `default` ("Manual", always ask), `acceptEdits` ("Accept edits"), `plan`, `auto` (left out when `disableAutoMode` is set), `bypassPermissions` [src/session-mode.ts:561-607; src/v1/acp-agent.ts:11036-11046].
- `bypassPermissions` is left out when running as root unless `IS_SANDBOX` is set, when settings disable it, or when `_meta…allowDangerouslySkipPermissions` is false [src/permissions/modes.ts:7-9].
- `set_mode` only accepts an id in `availableModes`. `dontAsk` gets past the parser but is never in that list, so it is rejected [src/session-mode.ts:355-356, 524-536].
- `auto` is also unavailable when the current model lacks `supportsAutoMode` [:515-522].
- The initial mode comes from settings `permissions.defaultMode`; `manual` is an alias of `default` [modes.ts:11-60].
- Config option ids: `mode`, `model`, `effort`, `fast`, `ultracode`, `agent` [src/session-mode.ts:25; src/session-model.ts:16; src/session-fast-mode.ts:15; src/session-config-ids.ts].

**Client fs and terminal.** Not used.

- Since 0.18.0 the adapter relies on Claude's built-in tools: "This means it won't use client capabilities for files or terminals" [CHANGELOG.md:1719-1721].
- The agent class has pass-through `readTextFile`/`writeTextFile` methods, but nothing calls them [src/v1/acp-agent.ts:9421-9429].
- Bash output can stream through the `_meta.terminal_info`, `_meta.terminal_output` and `_meta.terminal_exit` extension when the client sets `_meta.terminal_output` (or `terminal_output_delta`) [src/tool-calls/client-capabilities.ts:18-58].

**Authentication.**

- **Environment.** The claude process gets `process.env`, plus `_meta.claudeCode.options.env`, plus provider env, plus `CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS=1` [src/v1/acp-agent.ts:11152-11161]. So `CLAUDE_CODE_OAUTH_TOKEN` or `ANTHROPIC_API_KEY` set on the adapter process applies to every session.
- **`authMethods`.** Empty unless the client advertises `auth.terminal` or `_meta["terminal-auth"]`. Then:
  - `claude-ai-login`: args `--cli auth login --claudeai`.
  - `console-login`: args `--cli auth login --console`.
  - When `NO_BROWSER`, `SSH_*` or `CLAUDE_CODE_REMOTE` is set, `claude-login` (args `--cli`, then `/login` in the TUI) replaces `claude-ai-login`.
  - Gateway methods appear only with client `auth._meta.gateway` [src/auth-methods.ts:22-83; src/v1/acp-agent.ts:1919-1953].
- **Status reporting.** `auth/status` and `auth/status_update` (stable) plus the `_auth/status_update` extension. The identity comes from `claude auth status --json` and the SDK `AccountInfo`. Example labels are "Claude subscription" with detail "OAuth token", and "Anthropic API key" with the key source as description [src/auth-status.ts:1-47, 240-282; src/auth-status-reporter.ts:306].
- `--hide-claude-auth` refuses sessions that a Free, Pro, Max or Team plan would pay for [src/hide-claude-auth.ts:1-20].

**Usage, cost and titles.**

- **`usage_update` at each turn result.**
  - `used`: tokens in context.
  - `size`: the context window, 1,000,000 until Claude Code reports it [src/session-usage.ts:40].
  - `cost`: {amount: SDK `total_cost_usd`, currency `"USD"`} [src/v1/acp-agent.ts:6599-6613].
  - A rate-limit event triggers an extra `usage_update` with `_meta["_claude/rateLimit"]` [:7781-7800].
  - Turns carry `_meta.quota` token counts [src/session-usage.ts].
- **Cost reset.** When a session's process is recreated, the new process can start before the old one writes its `cost-state` line, so the reported cost restarts at 0 (open #1513).
- **Titles.** Claude Code's AI title comes through the `generate_session_title` control request and goes out as `session_info_update {title}`. `session/set_title` stores a custom title [src/session-titles.ts:1-28]. Reads use the custom title first, then the last `custom-title` record, then the last `ai-title` record [docs/session-read.md:19].

**Settings and MCP servers.**

- `settingSources: ["user", "project", "local"]` [src/v1/acp-agent.ts:11199]. A client's `_meta.claudeCode.options` overrides SDK options [:11060, 11220].
- **Open issue #1319** (reported on 0.79.0, bundled 2.1.274): with the SDK-bundled binary, the CLI ran with `--setting-sources=project,local`, so user settings, skills, plugins, hooks and MCP servers were dropped. The workaround is `CLAUDE_CODE_EXECUTABLE`. This was not re-checked for 0.118.1.
- **MCP servers from `session/new`.** They become SDK `mcpServers`: stdio (no `type`), http, sse, or acp (MCP over ACP). They are merged over `_meta.claudeCode.options.mcpServers`, so the ACP entries win on equal names [src/mcp-servers.ts:98-136; src/v1/acp-agent.ts:11236-11239].
- `strictMcpConfig` is set only for option probes [src/claude-cli.ts:106-116], so servers from user, project and local config still load alongside them. Which wins when a name collides with a settings server: **not verified**.
- A managed `disableSideloadFlags` makes Claude Code refuse client servers; the adapter then restarts the session without them and posts a notice [src/mcp-servers.ts:180-200; README.md:19].

**Other extensions.**

- **`_session/read`** replays a stored session, and follows it with cursors while a terminal keeps writing it. Claude Code and MCP servers stay in the writer process.
  - `-32002` for a missing transcript.
  - `-32600` `session_already_open` for a session open on the same connection.
  - Polling is cheap when the file is unchanged [docs/session-read.md:1-21].
- `_session/list/subscribe`, `_session/batch_get`, `_session/rename`, `_session/archive` [src/v1/acp-agent.ts:2590-2615].
- `_session/steering` injects input into a running turn (advertised in `_meta.steering`).

**Open issues that matter for resume and handoff** (all open on 2026-12-16; https://github.com/agentclientprotocol/claude-agent-acp/issues/N):

- #1019: a native session's history is lost on resume.
- #1580: sessions synced from a machine with a different home path are hidden from cwd-filtered lists, because each session's recorded `cwd` differs; resume by id works.
- #1319: the user setting source is dropped.
- #1513: cost restarts at zero.
- #1011: orphaned `claude` children pile up across repeated `session/load` on a long-lived adapter.
- #1721: slow subagent replay.
- #1307: no timestamps in replay.
- #1842: `session/load` after a restart loses a `set_mode` made after the last prompt.
- #864: updates arrive after `session/prompt` resolves, and there is no session-level idle signal.
- #1269: the agent stalls (600 s per tool) when the client stops reading stdout.
- #1343: CLAUDE.md `@`-imports are not expanded.
- #1056: a `_meta` model is overridden by `settings.model`.

### 3. `github.com/coder/acp-go-sdk` v0.20.0

- **Schema version.** It targets ACP schema **1.32.0** (`const SchemaVersion = "1.32.0"`) [GO constants_gen.go:9; schema/version], seven schema releases behind 1.39.0.
  - The `Agent`/`Client` interfaces are frozen at the stable methods of schema 1.25.0. Later methods get optional interfaces, and unstable ones get an `Unstable` prefix [README.md:194, 202].
  - Stable in its schema: `session/list`, `session/resume`, `session/close`, `session/delete`, `session/load`.
  - Exposed as `Unstable*`: `session/fork`, `session/options`, `session/set_title`, `auth/status`, `session/status`, archive, providers, `mcp/message` [schema/meta.json, meta.unstable.json; client_gen.go:190-285].
  - Missing compared with 1.39.0: the `cursor_update` and `token_usage` updates, `quota/status` and `quota/status_update`, and the cursor types.
- **Module and license.** `go 1.21`, no `require` directives [go.mod; README.md:182]. Apache-2.0 [LICENSE].
- **Client API.**
  - You implement `acp.Client`: `SessionUpdate`, `RequestPermission`, `ReadTextFile`, `WriteTextFile`, `CreateTerminal`, `TerminalOutput`, `ReleaseTerminal`, `WaitForTerminalExit`, `KillTerminal`, `CreateElicitation`, `CompleteElicitation`. Unsupported ones return `acp.NewMethodNotFound`.
  - You start the agent process yourself and call `acp.NewClientSideConnection(client, agentStdin, agentStdout)`.
  - Outbound calls include `Initialize`, `NewSession`, `LoadSession`, `ResumeSession`, `ListSessions`, `Prompt`, `Cancel`, `CloseSession`, `SetSessionMode`, `SetSessionConfigOption`, `UnstableSetSessionTitle`.
  - Extension calls use `CallExtension`/`NotifyExtension`. A low-level `NewConnection` takes raw params [README.md:64-75, 193-197].
  - The example spawns `npx -y @agentclientprotocol/claude-agent-acp@latest` [example/claude-code/main.go:185].
- **Semantics.**
  - Notifications run one at a time, in arrival order.
  - An inbound request waits for the handlers of earlier notifications.
  - A `Prompt` whose ctx ends sends `session/cancel`.
  - `$/cancel_request` is handled in both directions.
  - Patch fields use `Patch[T]`. `_meta`, `rawInput` and `rawOutput` stay raw JSON [README.md:199-222].
- **Hard limits.** The connection **closes** when more than 1024 notifications are queued [connection.go:19] or when an input line reaches 10 MiB [connection.go:425-430]. Neither limit is configurable. Decoding into the 1.32.0 types drops fields added later; an unknown union variant fails with `no matching variant for union` and the notification is logged and dropped [README.md:218, 223].
- **Tests.** 55 `_test.go` files in the repo, with 137 `Test*` functions in the root package's test files. CI runs `make check` and `make test` [.github/workflows/ci.yaml:41-44].
- **Releases.** v0.4.3 (2025-09-26) through v0.13.5 (2026-06-02), then v0.14.0–v0.20.0, all on 2026-11-18. No release since then [`gh release list`].
- **Recommendation:** a hand-written client. Reasons are in Implications §13.

### 4. Claude Code headless auth and billing

- **`claude setup-token`.**
  - "generate a one-year OAuth token with `claude setup-token`".
  - It "opens the same browser authorization flow as `/login`, and the token prints to the terminal … It does not save the token anywhere; copy it and set it as the `CLAUDE_CODE_OAUTH_TOKEN` environment variable".
  - "This token authenticates with your Claude subscription and requires a Pro, Max, Ultra, Team, or Enterprise plan. It can't establish Remote Control sessions or fetch claude.ai connectors."
  - `--bare` does not read it [CC authentication.md:341-369].
  - The env var reference says it is ignored in project and local settings, "Takes precedence over keychain-stored credentials", and "To replace an expired token, generate a new one and restart" [CC env-vars.md:383].
  - The token prefix can end in `oat01-` or `oat02-` [CL 2.1.332].
- **Precedence.** Claude Code uses the first credential present [CC authentication.md:290-300]:
  1. cloud-provider variables
  2. `ANTHROPIC_AUTH_TOKEN`
  3. `ANTHROPIC_API_KEY`
  4. `apiKeyHelper`
  5. `CLAUDE_CODE_OAUTH_TOKEN`
  6. Anthropic profiles and federation credentials
  7. the `/login` subscription
  - So **`ANTHROPIC_API_KEY` beats `CLAUDE_CODE_OAUTH_TOKEN`**. "In non-interactive mode (`-p`), the key is always used when present"; interactive mode asks once [authentication.md:296; env-vars.md:140].
  - `apiKeyHelper` and `ANTHROPIC_AUTH_TOKEN` also outrank the OAuth token.
- **Checking which auth is used.**
  - `claude auth status` prints "authentication status as JSON. Use `--text` for human-readable output. Exits with code 0 if logged in, 1 if not."
  - Its `authMethod` is one of `none`, `claude.ai`, `oauth_token`, `api_key`, `api_key_helper`, `third_party`.
  - `configDirectory` was added in 2.1.268. `loginExpiresAt` was added in 2.1.318 and gives a stored login's expected end date, or `null` [CC cli-reference.md:35; CL 2.1.41, 2.1.268, 2.1.318].
  - `claude -p` JSON results carry `credential_expires_at` [CL 2.1.318].
  - Inside a session, `/status` shows it; the adapter answers `auth/status`.
- **What the docs say about subscription tokens on your own server or container.** Quoted verbatim, links removed:
  - Authentication: "For CI pipelines, scripts, or other environments where interactive browser login isn't available, generate a one-year OAuth token with `claude setup-token`" [CC authentication.md:341].
  - Dev containers: "To carry authentication across codespaces, store `ANTHROPIC_API_KEY` or a `CLAUDE_CODE_OAUTH_TOKEN` from `claude setup-token` as a Codespaces secret. Codespaces exposes secrets as environment variables inside the container automatically." [CC devcontainer.md:117]
  - Legal: "Advertised usage limits for Pro, Max, and Ultra plans assume ordinary, individual usage of Claude Code and the Agent SDK." [CC legal-and-compliance.md:56]
  - Legal: "**OAuth authentication** is intended exclusively for purchasers of Claude Free, Pro, Max, Ultra, Team, and Enterprise subscription plans and is designed to support ordinary use of Claude Code and other native Anthropic applications." [:62]
  - Legal: "**Developers** building products or services that interact with Claude's capabilities, including those using the Agent SDK, should use API key authentication through Claude Console or a supported cloud provider. Anthropic does not permit third-party developers to offer Claude.ai login into their own applications, or to route requests through Free, Pro, Max, or Ultra plan credentials on behalf of their users. Moreover, developers may not collect, store, or intermediate Claude.ai credentials or session tokens — sign-in to a Claude account must complete through Anthropic's own flow." [:63]
  - Legal: "… Nor does it prevent an end user from signing in to the unmodified Claude Code binary with their own Claude subscription, including where a platform hosts Claude Code as described under *Can customers offer Claude Code in their products?* above." [:65]
  - Legal, *Can customers offer Claude Code in their products?*: "preinstalling or running Claude Code in your products or services (e.g. in hosted sandboxes or other agent infrastructure) requires agreeing to our Commercial Terms of Service …" and "Each end user must authenticate with their own Anthropic API key, Claude subscription plan credentials, or 3P inference provider credential" [:29-34]
  - Agent SDK: "Unless previously approved, Anthropic does not allow third party developers to offer claude.ai login or rate limits for their products, including agents built on the Claude Agent SDK. Use the API key authentication methods described in the Quickstart instead." [CC agent-sdk/overview.md:53]
  - No page explicitly addresses "my own subscription token in my own always-on server running an Agent-SDK-based adapter". That case is **not settled by the docs**; see Open risks.

### 5. Later agents (brief)

- **Codex: `@agentclientprotocol/codex-acp` 2.16.1** (tag `v2.16.1`, commit `39db6945`).
  - The bin is `codex-acp` (`dist/index.js`, Node). It starts the Codex App Server from the bundled `@openai/codex` ^0.178.0, or from `CODEX_PATH` [README.md:7, 50-54; npm view].
  - ACP: `loadSession: true`; `sessionCapabilities` resume, list, close, delete, fork, title, additionalDirectories, and options when enabled [src/CodexAcpServer.ts:988-1022].
  - Auth: ChatGPT login, `CODEX_API_KEY`/`OPENAI_API_KEY`, or a gateway [README.md:66-90].
  - Storage: under `CODEX_HOME`, which "defaults to `~/.codex`" [developers.openai.com/codex/config-advanced, fetched 2026-12-16].
    - Rollout files `rollout-<time>-<uuid>.jsonl`; when archived, `.jsonl.zst` under `$CODEX_HOME/archived_sessions/`.
    - The thread index is SQLite `state_<n>.sqlite` (with WAL); renames go to `session_index.jsonl` [src/CodexHomeWatcher.ts:25-33; docs/air-extensions.md:1280, 1462-1476].
    - The directory layout of active rollouts and whether the ACP id equals the thread UUID were **not verified**.
- **Gemini CLI 0.74.0** (tag `v0.74.0`, commit `1f9ca729`).
  - ACP mode is `gemini --acp`; `--experimental-acp` still works but is deprecated [packages/cli/src/config/config.ts:373-381].
  - ACP: `loadSession: true` and `sessionCapabilities: {close}` only, so **no `session/resume`, `session/list` or fork**. Prompts accept image, audio and embedded context; MCP over http and sse [packages/cli/src/acp/acpRpcDispatcher.ts:86-105].
  - Sessions live in `~/.gemini/tmp/<project_hash>/chats/` [docs/cli/session-management.md:18-21]. The hash algorithm was not verified.
- **OpenCode 1.19.6** (npm `opencode-ai` with native per-platform binaries; tag `v1.19.6`, commit `f4e363c8`).
  - ACP mode is `opencode acp [--cwd]` [packages/opencode/src/cli/cmd/acp.ts:10-14].
  - ACP: `loadSession: true`; `sessionCapabilities` close, fork, list, resume [packages/opencode/src/acp/service.ts:115-129].
  - Sessions are in a **SQLite** database `<XDG_DATA_HOME>/opencode/opencode.db`. Other channels use `opencode-<channel>.db`, and `OPENCODE_DB` overrides the path. The same directory holds `auth.json` (credentials), `mcp-auth.json`, `snapshot/` and `plans/` [packages/core/src/global.ts:10-14; packages/core/src/database/database.ts:43-54; packages/opencode/src/auth/index.ts:10].

## Implications for Lunafold (proposed changes to docs/DESIGN.md)

1. **§6, pin ACP v1.**
   - The runner sends `protocolVersion: 1` and starts the adapter with `CLAUDE_AGENT_ACP_PROTOCOL=v1`.
   - Contracts reference schema-v1.39.0 (`docs/research/acp-schema.json`).
   - v1 contracts must not depend on unstable features: fork, status, cursors, `token_usage`, rewind, quota.
   - Why: the adapter serves v2 to any client that asks, and v2 is a moving preview [ADP README.md:67-75].
2. **§3 and §6, session identity is confirmed.**
   - ACP sessionId = Claude session UUID = transcript file stem. Load and resume keep the id; fork makes a new UUID.
   - Handoff continues a session with **`session/resume`** (stable, no replay). Use `session/load` only when the runner must rebuild history from the agent.
   - Treat `-32002` on resume as "transcript not materialized here yet": sync, then retry.
3. **§0, §6 and §10, pin one Claude Code binary everywhere.**
   - Today the adapter would run its SDK's Claude Code 2.1.347, while the laptop TUI is 2.1.341 and npm latest is 2.1.351.
   - Set `CLAUDE_CODE_EXECUTABLE` on the laptop and on the cloud machine to the same Claude Code (≥ 2.1.327) that the TUI uses. Report its version in presence. The machine installs `@anthropic-ai/claude-code@<laptop version>` and caches it in `/data`.
   - With `CLAUDE_CODE_EXECUTABLE` set, the image can install the adapter with `--omit=optional` to skip a second CLI of about 200 MB; the adapter's own error message names that combination.
   - Why: issues #1019 and #1319 come from version skew, and "The entry format is internal to Claude Code and changes between versions" [CC sessions.md:285].
4. **§6, §10 and §11, auth environment hygiene and status.**
   - The runner builds the agent environment from an allowlist. For the subscription kind it sets `CLAUDE_CODE_OAUTH_TOKEN` and removes `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN` and `CLAUDE_CODE_USE_BEDROCK`/`_VERTEX`/`_FOUNDRY`.
   - Synced `settings.json` must drop credential variable **names** from `env`, not only their values. A kept `ANTHROPIC_API_KEY` with a redacted value would override the subscription and fail. `CLAUDE_CODE_OAUTH_TOKEN` is "Ignored in project and local settings" only [CC env-vars.md:383], so (by inference) a user-settings `env` entry applies; it must never be synced.
   - Auth status = `claude auth status --json` (`authMethod`, exit code) at runner start, plus ACP `auth/status`. Warn on `api_key` or `api_key_helper`.
   - Setup-token tokens last one year. Record when the token was created and warn at 11 months. Whether `loginExpiresAt` covers env tokens is unverified.
   - Add `oat01-`/`oat02-` tokens to the secret detectors.
5. **Plan "Risks" and §12, terms.**
   - Quote the legal text (§4 above) in setup and README.
   - Get an explicit owner acknowledgement that the token is used only for their own account.
   - Keep the token only in the machine secret store; this is already the case in §11.
   - Present an API key as the documented option for Agent-SDK-based use.
   - The "paid hosted version later" falls under the Commercial-Terms conditions: an unmodified binary, and each user signs in with their own credentials.
6. **§6, canonical history keys.**
   - Key events by the ids the adapter emits identically live and in replay: assistant `messageId` = API `message.id`, user `messageId` = record `uuid`, `toolCallId` = `tool_use` id [ADP src/sdk-to-acp.ts:146-192]. "Record uuid + block index" does not match live ACP chunks, because one API message spans several records.
   - A live v1 prompt is not echoed back, so the runner emits the user-prompt event itself.
   - Timestamps come from transcript records or arrival time; replay has none (#1307).
7. **§6, history for TUI sessions.**
   - Run a spike on the adapter's `_session/read`: a cursor-based replay and follow of a transcript that a terminal is writing, which needs no Claude process [ADP docs/session-read.md]. It could replace most of a hand-written transcript parser, which the docs warn against.
   - Keep a minimal tail reader for turn state.
   - It is a non-standard extension and can change, so pin the adapter version and test it.
8. **§5, state paths.**
   - Sync the whole `projects/<enc>/<sessionId>/` directory, not just `subagents/`. It also holds `tool-results/` (spilled large tool outputs) and `mcp-tasks/` [CC claude-directory.md:320-324].
   - Decide on `<session>.orphaned-*.jsonl` and `.jsonl.superseded-*`; recommendation: do not sync them.
   - Plans live in `~/.claude/plans/`; `todos/` is legacy and no longer written [:326, 344].
   - Auto memory lives in `projects/<project>/memory/`; the sweep never deletes it [CC claude-directory.md:350].
   - Add **`~/.claude/sessions/`** to the never-synced list: it is per-machine and pid-based.
   - The `enc` rule for long paths is now verified (§2): first 200 characters + `-` + base36 hash. The hash differs between CLI and SDK, so match on the 200-character prefix and run `realpath` + NFC first.
   - Keep exactly one copy of a transcript per machine, under the encoding of the machine's own path. Claude Code's cross-project lookup fails when two project directories hold the same id.
   - With pathMode `rewrite`, transcript `cwd` values must be rewritten, or cwd-filtered lists hide synced sessions (#1580).
9. **§4 and §5, retention sweep.**
   - Claude Code deletes transcripts, subagent transcripts, file history and plans once they are older than `cleanupPeriodDays` (default 30, minimum 1) [CC claude-directory.md:314-327].
   - A sweep on one machine must never become a synced delete. Agent-state deletes should only propagate through an explicit session delete.
   - The cloud machine should also set a large `cleanupPeriodDays` in `/etc/claude-code/managed-settings.json`.
10. **§6, permission relay.**
    - Pass `{optionId, name, kind}` through unchanged and answer `{"outcome":{"outcome":"selected","optionId":…}}`.
    - On cancel, handoff or lease loss, answer every pending request with `{"outcome":{"outcome":"cancelled"}}`; the spec says MUST.
    - `allow-with-updates` and `exit-plan-*` change Claude permission rules or the mode, possibly in `userSettings`. §5 makes user config one-way (laptop → cloud), so such a change made on the cloud is lost. Either sync `permissions` both ways or hide `allow_always` options while running on the cloud.
11. **§6, client capabilities to advertise.**
    - `fs.readTextFile=false`, `fs.writeTextFile=false`, `terminal=false`: the adapter does not use them.
    - `elicitation.form=true`, or `AskUserQuestion` is disabled. The contracts then need an elicitation event with a form schema, and a response, for the phone.
    - Optional: `_meta.terminal_output: true` to stream Bash output.
    - `session.notices` and `session.compaction` are cheap to add.
    - Do not advertise unstable cursors, `tokenUsage` or `promptSuggestions`.
12. **§7, turn end, cancel and handoff.**
    - "Idle" = the `session/prompt` response arrives, but updates can still follow (#864, background tasks). The runner must drain agent stdout continuously, even with no viewer (#1269).
    - Graceful handoff:
      1. Send `session/cancel`.
      2. Answer pending permission requests with `cancelled`.
      3. Wait for `stopReason: "cancelled"`.
      4. Close stdin.
      5. Wait for the adapter and its `claude` child to exit, and kill the process group after a timeout (#1011).
      6. Do the final transcript flush. Claude Code writes its `cost-state` line at exit (#1513).
      7. Release the lease.
13. **§13 A3, ACP client in Go: hand-write a thin JSON-RPC client instead of using coder/acp-go-sdk v0.20.0.** Reasons:
    - Lunafold relays `session/update` mostly as raw JSON. Decoding into the SDK's 1.32.0 structs and encoding again drops fields added later (e.g. `cumulativeUsage`), and drops new variants as decode errors.
    - The SDK lags the schema (1.32.0 vs 1.39.0), while the adapter ships every few days.
    - The 10 MiB line limit and the 1024-notification queue limit close the connection and cannot be changed. A `session/load` of a long session, or a diff of a large file, can hit them.
    - The surface Lunafold needs is small: about 12 methods plus `_session/read`.
    - Use the SDK's README semantics (ordering, cancel) as the reference, and its types only in tests.
    - If the SDK is chosen anyway: notification handlers must never block, and lines over 10 MiB must be documented as a known limit.
14. **§6 and §9, usage and titles.**
    - Show `usage_update.used/size` and `cost` (USD from the SDK).
    - Titles: a custom title (`session/set_title`, `custom-title` records) outranks `ai-title`. §6 mentions only `ai-title`.
15. **§6, later agents.**
    - Gemini 0.74.0 has no `session/resume` or `session/list`, so the agent interface needs "resume via load, discard the replay" and local listing.
    - OpenCode keeps sessions in a live SQLite database, and Codex keeps rollouts plus a SQLite index. Copying a live SQLite file is unsafe, so state capture must be per agent (export/import or stop-then-copy), not "a JSONL per session".
    - OpenCode's `auth.json` must never be synced.
16. **§14, testing.**
    - Pin `@agentclientprotocol/claude-agent-acp@0.118.1` exactly.
    - E2E cases:
      - resume of a TUI-created session, checking that the model knows the history (#1019)
      - listing after a path rewrite (#1580)
      - user settings and skills loaded in an ACP session (#1319)
      - a large-file Write passing through the relay
    - The fake ACP agent should reproduce the adapter's `messageId`/`toolCallId` and permission-option shapes.

## Open risks and unknowns

- **Terms.**
  - The docs allow `CLAUDE_CODE_OAUTH_TOKEN` "for CI pipelines, scripts, or other environments" and in Codespaces secrets.
  - They also say third parties "may not collect, store, or intermediate Claude.ai credentials", and that Agent-SDK products should not offer claude.ai login.
  - Whether a self-hosted tool that stores the owner's own setup token as a machine secret and drives Claude Code through the Agent-SDK-based adapter is "ordinary, individual usage" is not settled by the docs. This is an owner decision; Anthropic sales/support is the authority.
- **#1019.** A TUI-created session resumed through the adapter may silently lose its history. This is unconfirmed for 0.118.1 with matched versions and must be tested.
- **#1319.** The user setting source may be dropped with the bundled binary. Not re-checked for 0.118.1; mitigate with `CLAUDE_CODE_EXECUTABLE`.
- **Transcript format.** It is internal and "changes between versions" [CC sessions.md:285]. Both the parser and the path rewriting depend on it.
- **`~/.claude/sessions/<pid>.json`.** The format is undocumented; the fields come from the adapter's reader only.
- **Not verified:**
  - MCP server name collisions between ACP-provided servers and settings servers
  - whether `loginExpiresAt` covers env tokens
  - where `custom-title.json` lives
  - the Codex active-rollout layout and whether its ACP id equals the thread id
  - the Gemini `<project_hash>` algorithm
  - the OpenCode DB schema
- **Other risks:**
  - The adapter's v1 `session/rewind`, `_session/read`, `_meta.claudeCode.*`, `_auth/status_update` and `_meta.terminal_output` are non-standard extensions that can change with any release.
  - `session/load` cost on long sessions with subagents (#1721).
  - Cost resets after process recreation (#1513).
  - Orphaned `claude` children (#1011).
- **Method.** The adapter was not run (by the research rules). Everything here comes from source and docs at the pinned versions.

## Sources

- ACP:
  - https://github.com/agentclientprotocol/agent-client-protocol/releases/tag/schema-v1.39.0 (assets and digests)
  - https://github.com/agentclientprotocol/agent-client-protocol/tree/schema-v1.39.0: `schema/v1/{schema,schema.unstable,meta,meta.unstable}.json`, `schema/v1/CHANGELOG.md`, `docs/protocol/v1/{transports,initialization,session-setup,session-list,prompt-turn,error}.mdx`, `docs/protocol/v1/draft/session-fork.mdx`
- Claude adapter:
  - https://registry.npmjs.org/@agentclientprotocol/claude-agent-acp/-/claude-agent-acp-0.118.1.tgz
  - https://github.com/agentclientprotocol/claude-agent-acp/tree/v0.118.1, files cited inline
  - https://github.com/agentclientprotocol/claude-agent-acp/releases/tag/v0.118.1
  - issues #1019, #1580, #1319, #1513, #1011, #1721, #1307, #1842, #864, #1269, #1343, #1056 at https://github.com/agentclientprotocol/claude-agent-acp/issues/
- Claude Agent SDK: `npm view @anthropic-ai/claude-agent-sdk@0.3.347` (claudeCodeVersion, optionalDependencies, engines)
- Go SDK: https://github.com/coder/acp-go-sdk/tree/v0.20.0 (README.md, constants_gen.go, client_gen.go, connection.go, go.mod, LICENSE, schema/, .github/workflows/ci.yaml) and https://github.com/coder/acp-go-sdk/releases
- Claude Code docs, fetched 2026-12-16:
  - https://code.claude.com/docs/en/authentication.md
  - https://code.claude.com/docs/en/cli-reference.md
  - https://code.claude.com/docs/en/env-vars.md
  - https://code.claude.com/docs/en/legal-and-compliance.md
  - https://code.claude.com/docs/en/agent-sdk/overview.md
  - https://code.claude.com/docs/en/devcontainer.md
  - https://code.claude.com/docs/en/headless.md
  - https://code.claude.com/docs/en/sessions.md
  - https://code.claude.com/docs/en/claude-directory.md
  - https://code.claude.com/docs/en/overview.md
  - https://code.claude.com/docs/llms.txt
- Claude Code changelog: https://raw.githubusercontent.com/anthropics/claude-code/main/CHANGELOG.md (2.1.41, 2.1.94, 2.1.224, 2.1.225, 2.1.268, 2.1.318, 2.1.332, 2.1.337)
- Codex:
  - https://github.com/agentclientprotocol/codex-acp/tree/v2.16.1
  - `npm view @agentclientprotocol/codex-acp@2.16.1`
  - https://developers.openai.com/codex/config-advanced
- Gemini CLI: https://github.com/google-gemini/gemini-cli/tree/v0.74.0 and `npm view @google/gemini-cli@0.74.0`
- OpenCode: https://github.com/sst/opencode/tree/v1.19.6 and `npm view opencode-ai@1.19.6`
