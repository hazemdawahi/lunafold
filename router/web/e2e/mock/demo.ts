import type { CanonicalEvent, SessionDetail } from "../../src/contract.ts";
import { remoteWrite } from "./files.ts";
import { DEMO_DOC, NS, S_DEMO, S_MAIN } from "./ids.ts";
import { projectIdOf } from "./projects.ts";
import type { State } from "./state.ts";
import { clone } from "./util.ts";
import type { Viewers } from "./viewer.ts";

// A session as an owner sees one in the middle of real work: a prompt, replies with a list, code and a table, tool
// calls, a document the agent wrote and an open permission. The shell tests and the screenshots for the owner's
// approval (e2e/shell.spec.ts) add it with POST /__mock/demo; no other test has it.

const DEVICE = "dev_01m3f0e8y8fyaaajtar921sh8d";
const SPACE = `@@LF_SPACE:${NS}@@`;
const FIRST_TURN = "trn_01mdem00000000000000000019";
const TURN = "trn_01mdem0000000000000000001a";
const PROMPT = "prm_01mdem0000000000000000001a";
const PERMISSION = "per_01mdem0000000000000000001a";

const DOC = `# Rate limits

The public API allows **60 requests a minute** for each API key. The gateway enforces the limit; the services behind it do not count requests.

## How it works

Each key has a token bucket:

- it holds up to 60 tokens;
- every request takes one;
- one token comes back each second.

A request that finds the bucket empty gets \`429 Too Many Requests\` with a \`Retry-After\` header.

## Limits

| Plan | Requests a minute | Burst |
|---|---|---|
| Free | 60 | 60 |
| Team | 600 | 120 |

## In code

\`\`\`go
limiter := ratelimit.New(60, time.Minute)
handler = limiter.Wrap(handler)
\`\`\`

> Buckets live in memory. A gateway restart refills every bucket.

The middleware is in [ratelimit.go](../gateway/middleware/ratelimit.go).
`;

const LIMITER = `package middleware

import "time"

type bucket struct {
	tokens float64
	seen   time.Time
}

func (b *bucket) take(now time.Time) bool {
	b.refill(now)
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
`;

const PLAN = `I'll add a token bucket for each API key in the gateway middleware:

1. Read how \`auth.go\` finds the key
2. Add \`ratelimit.go\` with one bucket per key
3. Answer \`429\` with a \`Retry-After\` header
4. Cover bursts and refill with tests

I wrote the design down in [docs/rate-limits.md](docs/rate-limits.md).`;

const DONE = `The limiter is in. Each key gets **60 tokens** and one comes back every second, so a short burst passes and a flood gets \`429\`.

\`\`\`go
func (b *bucket) take(now time.Time) bool {
	b.refill(now)
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
\`\`\`

| Case | Result |
|---|---|
| 60 requests in one second | all pass |
| the 61st in that second | \`429\`, \`Retry-After: 1\` |

The tests for both cases are written. I have not run them yet.`;

const OPTIONS = [
  { optionId: "allow_once", name: "Allow", kind: "allow_once" },
  { optionId: "allow_always", name: "Always allow", kind: "allow_always" },
  { optionId: "reject_once", name: "Reject", kind: "reject_once" },
];

export function seedDemo(st: State, viewers: Viewers): SessionDetail {
  const now = Date.now();
  const list: CanonicalEvent[] = [];
  const ev = (eventKey: string, type: string, data: Record<string, unknown>) => {
    const seq = list.length + 1;
    list.push({ seq, eventKey, type, ts: now - (60 - seq * 4) * 1000, contentHash: `demo-${seq}`, data, deviceId: DEVICE, epoch: 2 } as unknown as CanonicalEvent);
  };
  const update = (eventKey: string, u: Record<string, unknown>) => ev(eventKey, "acp.update", { update: u, source: "transcript", promptId: null, recordUuid: null, truncated: null });
  const text = (id: string, t: string) => update(`msg:${id}:0`, { sessionUpdate: "agent_message_chunk", content: { type: "text", text: t }, messageId: id });
  const auth = `${SPACE}/shop/gateway/middleware/auth.go`;
  const limiter = `${SPACE}/shop/gateway/middleware/ratelimit.go`;
  const test = { toolCallId: "toolu_demo3", title: "go test ./gateway/...", kind: "execute", status: "pending", rawInput: { command: "go test ./gateway/...", description: "Run the gateway tests" } };

  ev(`turn:${FIRST_TURN}:start`, "turn.started", { turnId: FIRST_TURN, promptId: "prm_01mdem00000000000000000019", source: "viewer", prompt: [{ type: "text", text: "Add rate limiting to the public API: 60 requests a minute for each key. Tell me how you tested it." }] });
  text("msg_demo1", PLAN);
  update("tool:toolu_demo1", { sessionUpdate: "tool_call", toolCallId: "toolu_demo1", title: "Read gateway/middleware/auth.go", kind: "read", status: "pending", locations: [{ path: auth }], rawInput: { file_path: auth } });
  update("tool:toolu_demo1:result", { sessionUpdate: "tool_call_update", toolCallId: "toolu_demo1", status: "completed", content: [{ type: "content", content: { type: "text", text: "func keyOf(r *http.Request) string {\n\treturn r.Header.Get(\"X-Api-Key\")\n}" } }] });
  update("tool:toolu_demo2", { sessionUpdate: "tool_call", toolCallId: "toolu_demo2", title: "Write gateway/middleware/ratelimit.go", kind: "edit", status: "pending", locations: [{ path: limiter }] });
  update("tool:toolu_demo2:result", { sessionUpdate: "tool_call_update", toolCallId: "toolu_demo2", status: "completed", content: [{ type: "diff", path: limiter, oldText: null, newText: LIMITER }] });
  text("msg_demo2", DONE);
  ev(`turn:${FIRST_TURN}:end`, "turn.ended", { turnId: FIRST_TURN, stopReason: "end_turn", error: null });
  ev(`turn:${TURN}:start`, "turn.started", { turnId: TURN, promptId: PROMPT, source: "viewer", prompt: [{ type: "text", text: "Run them, and commit if they pass." }] });
  text("msg_demo3", "Running the gateway tests first.");
  update("tool:toolu_demo3", { sessionUpdate: "tool_call", ...test });
  ev(`perm:${PERMISSION}`, "permission.requested", { requestId: PERMISSION, toolCall: test, options: OPTIONS, source: "acp" });

  const base = clone(st.sessions.get(S_MAIN)!) as unknown as Record<string, unknown>;
  const s = {
    ...base,
    sessionId: S_DEMO,
    title: "Add rate limiting to the API",
    cwd: "shop",
    projectId: projectIdOf(st, viewers, NS, "shop"),
    state: "awaiting_permission",
    epoch: 2,
    lease: { ...(base.lease as Record<string, unknown>), sessionId: S_DEMO, epoch: 2, grantedAt: now - 60_000, expiresAt: now + 60_000 },
    queue: [],
    queueLength: 0,
    pendingInputs: 1,
    permissions: [{ requestId: PERMISSION, toolCall: test, options: OPTIONS, requestedAt: now - 20_000, seq: list.length }],
    elicitations: [],
    currentTurn: { turnId: TURN, startedAt: now - 60_000, promptId: PROMPT },
    lastSeq: list.length,
    createdAt: now - 3_600_000,
    updatedAt: now - 20_000,
    lastActivityAt: now - 20_000,
    agentModeId: "acceptEdits",
    agentModes: { ...(base.agentModes as Record<string, unknown>), currentModeId: "acceptEdits" },
    // The proposed field of docs/LAUNCH.md item 11: this router offers the mode change for the session.
    canSetAgentMode: true,
    canSwitchToLaptop: true,
  } as unknown as SessionDetail;
  st.sessions.set(S_DEMO, s);
  st.events.set(S_DEMO, list);
  remoteWrite(st, NS, DEMO_DOC, DOC, viewers);
  remoteWrite(st, NS, "shop/gateway/middleware/ratelimit.go", LIMITER, viewers);
  viewers.sessionChanged(s);
  return s;
}
