// A stand-in for Anthropic's model (the Messages API) on 127.0.0.1, so that the published Claude Code runs with no account
// and always says the same. Claude Code asks it because ANTHROPIC_BASE_URL names it. As in ../codex/model.mjs each line of
// the last prompt that begins with "fake:" is one step of the reply:
//
//   fake:tool <name> <arguments>    calls a tool; $job in the arguments is the last id of a job that a tool named
//   fake:echo <text>                says it
//
//   node claude-model.mjs <folder>     prints its address; request n goes into <folder>/<n>.json
import { mkdirSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";

const folder = process.argv[2];
mkdirSync(folder, { recursive: true });
let requests = 0;

const blocks = (message) => (typeof message.content === "string" ? [{ type: "text", text: message.content }] : message.content);
const textOf = (content) => (typeof content === "string" ? content : (content ?? []).map((part) => part.text ?? "").join("\n"));

/** The next call of the last prompt, or what it says at its end. */
function next({ messages, tools = [] }) {
  const isPrompt = (m) => m.role === "user" && blocks(m).some((b) => b.type === "text" && /^\s*fake:/m.test(b.text));
  const at = messages.findLastIndex(isPrompt);
  if (at < 0 || tools.length === 0) return { type: "text", text: "Done." }; // Claude Code asks for a title too
  const steps = blocks(messages[at]).flatMap((b) => (b.text ?? "").split("\n")).flatMap((line) => /^\s*fake:(.*)$/.exec(line)?.[1] ?? []);
  const later = messages.slice(at + 1).flatMap(blocks);
  const called = later.filter((b) => b.type === "tool_use").map((b) => b.name);
  const calls = steps.map((step) => /^tool (\S+) (.*)$/.exec(step)).filter((call) => call !== null);
  const [, name, args] = calls[called.filter((name) => name !== "ToolSearch").length] ?? [];
  if (name === undefined) return { type: "text", text: steps.filter((s) => s.startsWith("echo ")).map((s) => s.slice(5)).join("\n") || "Done." };
  const id = `toolu_${requests}_${process.pid}`;
  // A tool whose definition the model has not got yet is looked for first, as Claude Code tells every model.
  const query = `select:${name}`;
  if (!tools.some((t) => t.name === name && t.defer_loading !== true) && tools.some((t) => t.name === "ToolSearch") && !later.some((b) => b.input?.query === query)) {
    return { type: "tool_use", id, name: "ToolSearch", input: { query, max_results: 5 } };
  }
  const job = later.filter((b) => b.type === "tool_result").flatMap((b) => textOf(b.content).match(/job_[0-9a-hjkmnp-tv-z]{26}/g) ?? []).at(-1);
  return { type: "tool_use", id, name, input: JSON.parse(args.replaceAll("$job", job ?? "")) };
}

const server = createServer(async (req, res) => {
  const chunks = [];
  for await (const chunk of req) chunks.push(chunk);
  const json = (status, body) => res.writeHead(status, { "content-type": "application/json" }).end(JSON.stringify(body));
  const path = new URL(req.url, "http://model").pathname;
  if (req.method !== "POST" || !path.startsWith("/v1/messages")) return json(404, { type: "error", error: { type: "not_found_error", message: path } });
  const body = JSON.parse(Buffer.concat(chunks).toString("utf8"));
  if (path !== "/v1/messages") return json(200, { input_tokens: 100 });
  writeFileSync(`${folder}/${++requests}.json`, JSON.stringify(body));
  const block = next(body);
  const message = { id: `msg_${requests}_${process.pid}`, type: "message", role: "assistant", model: body.model, content: [], stop_reason: null, stop_sequence: null,
    usage: { input_tokens: 100, output_tokens: 1 } };
  const stop_reason = block.type === "tool_use" ? "tool_use" : "end_turn";
  if (body.stream !== true) return json(200, { ...message, content: [block], stop_reason });
  res.writeHead(200, { "content-type": "text/event-stream" });
  const [empty, delta] = block.type === "text"
    ? [{ type: "text", text: "" }, { type: "text_delta", text: block.text }]
    : [{ ...block, input: {} }, { type: "input_json_delta", partial_json: JSON.stringify(block.input) }];
  for (const event of [
    { type: "message_start", message },
    { type: "content_block_start", index: 0, content_block: empty },
    { type: "content_block_delta", index: 0, delta },
    { type: "content_block_stop", index: 0 },
    { type: "message_delta", delta: { stop_reason, stop_sequence: null }, usage: { output_tokens: 5 } },
    { type: "message_stop" },
  ]) res.write(`event: ${event.type}\ndata: ${JSON.stringify(event)}\n\n`);
  res.end();
});
server.listen(0, "127.0.0.1", () => console.log(`http://127.0.0.1:${server.address().port}`));
process.stdin.resume().on("end", () => process.exit()); // it goes with whoever started it
