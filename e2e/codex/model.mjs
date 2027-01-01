// A stand-in for OpenAI's model (the Responses API over SSE) on 127.0.0.1, so that the published Codex runs with no account
// and always says the same. It takes the prompts of the fake agent: each line of the last prompt that begins with "fake:"
// is one step of the reply (contracts/agents.md §6 and §8.11).
//
//   node model.mjs <folder>     prints its address; request n goes into <folder>/<n>.json
import { randomUUID } from "node:crypto";
import { mkdirSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import { setTimeout as sleep } from "node:timers/promises";

const folder = process.argv[2];
mkdirSync(folder, { recursive: true });
let requests = 0;
const run = randomUUID().slice(0, 8); // so that no two runs give a message the same id
const broken = new Set(); // the requests whose connection broke once (fake:retry)

const textOf = (item) =>
  typeof item.content === "string" ? item.content : (item.content ?? []).map((part) => part.text ?? "").join("");
// Codex sends what it knows about the folder as messages of the user too
const isPrompt = (item) => item.type === "message" && item.role === "user" && !/^\s*(<|# AGENTS\.md)/.test(textOf(item));
const isOutput = (item) => item.type === "function_call_output" || item.type === "custom_tool_call_output";

/**
 * The steps that are left of the last prompt: one request ends with a call, and the next one holds its output. Only the last
 * text of a prompt has steps: what stands in front of it is a conversation that was handed over.
 */
function stepsLeft(input) {
  const at = input.findLastIndex(isPrompt);
  const text = at < 0 ? "" : ([input[at].content].flat().findLast((part) => part.text !== undefined)?.text ?? textOf(input[at]));
  const steps = text.split("\n").flatMap((line) => /^\s*fake:(.*)$/.exec(line)?.[1] ?? []);
  for (let done = input.slice(at + 1).filter(isOutput).length; done > 0; done--) {
    steps.splice(0, steps.findIndex((step) => call(step, "") !== null) + 1);
  }
  return steps;
}

/** What a step calls, null when it only says something. $job in a tool's arguments is the last id of a job in `input`. */
function call(step, id, input = []) {
  const [name, rest] = split(step);
  const command = (cmd, more) => ({ type: "function_call", id: `fc_${id}`, call_id: `call_${id}`, name: "exec_command",
    arguments: JSON.stringify({ cmd, yield_time_ms: 20_000, ...more }) });
  switch (name) {
    case "run":
      return command(rest);
    case "leave": // a command that goes on after the reply, such as a dev server
      return command(rest, { yield_time_ms: 500 });
    case "read":
      return command(`cat ${rest}`);
    case "ls":
      return command(`ls -1A ${rest}`.trim());
    case "rm":
      return command(`rm -rf ${rest}`);
    case "permission": // it wants to leave the sandbox, which Codex asks the owner for
      return command("echo fake", { sandbox_permissions: "require_escalated", justification: "a test" });
    case "tool": { // one of a tool server: fake:tool mcp__<server> <name> <arguments>
      const [namespace, more] = split(rest);
      const [tool, args] = split(more);
      const job = input.filter(isOutput).flatMap((item) => JSON.stringify(item.output).match(/job_[0-9a-hjkmnp-tv-z]{26}/g) ?? []).at(-1);
      return { type: "function_call", id: `fc_${id}`, call_id: `call_${id}`, namespace, name: tool, arguments: args.replaceAll("$job", job ?? "") };
    }
    case "write": {
      const [path, text] = split(rest);
      return { type: "custom_tool_call", id: `ct_${id}`, call_id: `call_${id}`, name: "apply_patch",
        input: `*** Begin Patch\n*** Add File: ${path}\n+${text}\n*** End Patch\n` };
    }
  }
  return null;
}

function split(text) {
  const [first] = text.split(" ", 1);
  return [first, text.slice(first.length + 1)];
}

/** What the model was sent: who said what, oldest first. */
function said(input) {
  const out = [];
  for (const item of input) {
    if (isPrompt(item) || (item.type === "message" && item.role === "assistant")) out.push({ who: item.role, text: textOf(item) });
    else if (isOutput(item)) out.push({ who: "tool", text: typeof item.output === "string" ? item.output : textOf({ content: item.output }) });
  }
  return out;
}

async function* reply(input, n) {
  let spoke = false;
  let part = 0;
  async function* message(words, ms = 0) {
    const id = `msg_${n}_${part++}`;
    spoke = true;
    yield { type: "response.output_item.added", output_index: 0, item: { type: "message", role: "assistant", id, content: [] } };
    for (const [i, delta] of words.entries()) {
      if (i > 0 && ms > 0) await sleep(ms);
      yield { type: "response.output_text.delta", item_id: id, output_index: 0, content_index: 0, delta };
    }
    yield { type: "response.output_item.done", output_index: 0,
      item: { type: "message", role: "assistant", id, content: [{ type: "output_text", text: words.join("") }] } };
  }
  const words = (text) => text.match(/\S+\s*|\s+/g) ?? [];
  yield { type: "response.created", response: { id: `resp_${n}` } };
  for (const step of stepsLeft(input)) {
    const [name, rest] = split(step);
    const item = call(step, n, input);
    if (item !== null) {
      spoke = true;
      yield { type: "response.output_item.done", output_index: 0, item };
      break;
    }
    if (name === "echo") yield* message(words(rest));
    if (name === "context") yield* message(words(`context ${JSON.stringify(said(input))}`));
    if (name === "sleep") await sleep(Number(rest));
    if (name === "stream") {
      const [count, ms] = split(rest);
      yield* message(Array.from({ length: Number(count) }, (_, i) => `chunk ${i + 1} `), Number(ms));
    }
    if (name === "think") {
      const id = `rs_${n}_${part++}`;
      const summary = [{ type: "summary_text", text: rest }];
      yield { type: "response.output_item.added", output_index: 0, item: { type: "reasoning", id, summary: [] } };
      yield { type: "response.reasoning_summary_text.delta", item_id: id, output_index: 0, summary_index: 0, delta: rest };
      yield { type: "response.output_item.done", output_index: 0, item: { type: "reasoning", id, summary, encrypted_content: "bm9uZQ==" } };
    }
  }
  if (!spoke) yield* message(["Done."]);
  const usage = { input_tokens: 100, input_tokens_details: { cached_tokens: 0 }, output_tokens: 5, output_tokens_details: { reasoning_tokens: 0 }, total_tokens: 105 };
  yield { type: "response.completed", response: { id: `resp_${n}`, usage } };
}

const server = createServer(async (req, res) => {
  const chunks = [];
  for await (const chunk of req) chunks.push(chunk);
  if (req.method !== "POST") {
    res.setHeader("content-type", "application/json").end('{"object":"list","data":[],"models":[]}');
    return;
  }
  const body = JSON.parse(Buffer.concat(chunks).toString("utf8"));
  writeFileSync(`${folder}/${++requests}.json`, JSON.stringify(body));
  const n = `${run}_${requests}`;
  const says = (text) => [{ type: "message", role: "user", content: `fake:echo ${text}` }];
  // With approvals_reviewer = "auto_review" Codex asks a model, and no person, whether a call may go on: this one says yes.
  // codex-acp asks another model for a title of a session that has none, with the whole prompt in it
  const input = JSON.stringify(body.text ?? "").includes('"outcome"') ? says('{"outcome":"allow"}') : body.model === "gpt-6-luna" ? body.input : says("A title from a model");
  const fail = stepsLeft(input).find((step) => step.startsWith("fail "));
  if (fail !== undefined) {
    const [status, message] = split(fail.slice(5));
    res.writeHead(Number(status), { "content-type": "application/json" }).end(JSON.stringify({ error: { message } }));
    return;
  }
  res.writeHead(200, { "content-type": "text/event-stream" });
  if (stepsLeft(input).includes("retry") && !broken.has(JSON.stringify(input))) {
    broken.add(JSON.stringify(input));
    res.write(": the connection breaks\n\n", () => res.destroy());
    return;
  }
  for await (const event of reply(input, n)) {
    if (res.destroyed) return; // the reply was cut
    res.write(`event: ${event.type}\ndata: ${JSON.stringify(event)}\n\n`);
  }
  res.end();
});
server.listen(0, "127.0.0.1", () => console.log(`http://127.0.0.1:${server.address().port}`));
process.stdin.resume().on("end", () => process.exit()); // it goes with whoever started it
