// The sender of push notifications (push.md §6): RFC 8291's worked example byte for byte, a length that tells nothing,
// the token of RFC 8292, the addresses a push may go to, and what each answer of a push service means.
import { afterEach, describe, expect, it, vi } from "vitest";
import { AGENT_PROFILES } from "../../contracts/ts/src/agent-profiles.ts";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { base64url, fromBase64url } from "../src/lib/crypto.ts";
import { encrypt, localPushUrl, newKeyPair, post, publicKeyOf, pushUrl, signToken } from "../src/control/notify/webpush.ts";
import { duration, ENDS_WITH_QUESTION, project, sentence, titleOf } from "../src/control/notify/words.ts";
import { decrypt, newBrowserKeys } from "./helpers/push.ts";

afterEach(() => vi.unstubAllGlobals());

describe("encryption (RFC 8291)", () => {
  it("gives the worked example of section 5, byte for byte", async () => {
    const jwk = { kty: "EC", crv: "P-256", x: "_jP0qw3qcZFNtVgj9ztUlI9BMG2SBzLbuaWaUyhkgiA", y: "Dll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8", d: "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw" };
    const P256 = { name: "ECDH", namedCurve: "P-256" };
    const { d: _d, ...pub } = jwk;
    const pair = { privateKey: await crypto.subtle.importKey("jwk", jwk, P256, true, ["deriveBits"]), publicKey: await crypto.subtle.importKey("jwk", pub, P256, true, []) };
    const to = { p256dh: "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4", auth: "BTBZMqHH6r4Tts7J_aSIgg" };
    const body = await encrypt(to, "When I grow up, I want to be a watermelon", { pair, salt: fromBase64url("DGv6ra1nlYgDCS1FRnbzlw"), pad: 0 });
    expect(base64url(body)).toBe(
      "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_" +
        "yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN",
    );
  });

  it("reads back in the browser, has the same length for every text, and no two bodies share a key or a salt", async () => {
    const browser = await newBrowserKeys();
    const texts = ["", "short", "ü".repeat(200), "x".repeat(DEFAULTS.pushPadBytes)];
    const bodies = await Promise.all(texts.map((t) => encrypt(browser.keys, t)));
    expect(await Promise.all(bodies.map((b) => decrypt(b, browser)))).toEqual(texts);
    expect(new Set(bodies.map((b) => b.byteLength)).size).toBe(1);
    const again = await encrypt(browser.keys, "short");
    expect(base64url(again.slice(0, 16))).not.toBe(base64url(bodies[1]!.slice(0, 16)));
    expect(base64url(again.slice(21, 86))).not.toBe(base64url(bodies[1]!.slice(21, 86)));
    // A longer text goes without padding, and is still read.
    const long = "y".repeat(DEFAULTS.pushPadBytes + 500);
    expect(await decrypt(await encrypt(browser.keys, long), browser)).toBe(long);
  });
});

describe("the token (RFC 8292)", () => {
  it("names the push service, a time and the project, and verifies with the public key", async () => {
    const key = await newKeyPair();
    const [head, claims, sig] = (await signToken(key, "https://web.push.apple.com", 1_800_000_000)).split(".") as [string, string, string];
    expect(JSON.parse(atob(claims))).toEqual({ aud: "https://web.push.apple.com", exp: 1_800_000_000, sub: "https://github.com/hazemdawahi/lunafold" });
    expect(publicKeyOf(key)).toMatch(/^B[A-Za-z0-9_-]{86}$/);
    const pub = await crypto.subtle.importKey("raw", fromBase64url(publicKeyOf(key)) as Uint8Array<ArrayBuffer>, { name: "ECDSA", namedCurve: "P-256" }, false, ["verify"]);
    expect(await crypto.subtle.verify({ name: "ECDSA", hash: "SHA-256" }, pub, fromBase64url(sig) as Uint8Array<ArrayBuffer>, new TextEncoder().encode(`${head}.${claims}`))).toBe(true);
  });
});

describe("where a push may go (PUSH_HOSTS)", () => {
  it("takes the services of Apple, Google, Microsoft and Mozilla", () => {
    for (const ok of [
      "https://web.push.apple.com/QGuQyavXutnMH9X0nqyUj",
      "https://api.sandbox.push.apple.com/3/device/x",
      "https://fcm.googleapis.com/fcm/send/cX3kq0l9Yds:APA91bExample",
      "https://wns2-by3p.notify.windows.com/w/?token=BQYAAABExample%2bToken",
      "https://updates.push.services.mozilla.com/wpush/v2/gAAAAABExample",
    ]) expect(pushUrl(ok)?.href).toBe(ok);
  });

  it("refuses every other address", () => {
    for (const bad of [
      "https://evil-push.apple.com.example/x",
      "https://push.apple.com.evil.example/x",
      "https://notpush.apple.com/x",
      "https://push.apple.com/x", // the name itself is none of its services
      "https://evilfcm.googleapis.com/x",
      "https://x.fcm.googleapis.com/x",
      "https://fcm.googleapis.com.evil.example/x",
      "https://fcm.googleapis.com./x",
      "http://fcm.googleapis.com/x",
      "https://fcm.googleapis.com:8443/x",
      "https://user:pw@fcm.googleapis.com/x",
      "https://fcm.googleapis.com@evil.example/x",
      "https://evil.example/?https://fcm.googleapis.com/x",
      "https://17.0.0.1/x",
      "https://[::1]/x",
      "https://127.0.0.1/x",
      "https://localhost/x",
      "ftp://fcm.googleapis.com/x",
      "fcm.googleapis.com/x",
      "",
      `https://fcm.googleapis.com/${"x".repeat(DEFAULTS.pushEndpointMaxChars)}`,
    ]) expect(pushUrl(bad), bad).toBeNull();
  });

  it("sends to a local fake service only on 127.0.0.1", () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => undefined);
    expect(localPushUrl(undefined)).toBeNull();
    expect(localPushUrl("http://127.0.0.1:24500")).toBe("http://127.0.0.1:24500");
    expect(warn).not.toHaveBeenCalled();
    for (const bad of ["https://evil.example", "http://127.0.0.1.evil.example:80", "http://localhost:80", "http://127.0.0.1", "http://127.0.0.1:80/x", "http://127.0.0.1:80@evil.example"]) expect(localPushUrl(bad), bad).toBeNull();
    // The log line does not repeat what somebody set.
    expect(warn.mock.calls.flat().join(" ")).not.toContain("evil");
    warn.mockRestore();
  });
});

describe("one request", () => {
  const url = new URL("https://web.push.apple.com/abc");
  const sent: [string, RequestInit][] = [];
  const answers = (res: Response) =>
    vi.stubGlobal("fetch", async (to: string, init: RequestInit) => {
      sent.push([to, init]);
      return res;
    });
  const result = async (res: Response) => {
    answers(res);
    return post(url, { TTL: "60" }, new Uint8Array([1]), null, 1_800_000_000_000);
  };

  it("tells sent, gone, refused and unreachable apart, and follows no redirect", async () => {
    for (const status of [200, 201, 202, 204]) expect((await result(new Response(null, { status }))).result).toBe("sent");
    for (const status of [404, 410]) expect((await result(new Response("gone", { status }))).result).toBe("gone");
    for (const status of [400, 401, 403, 413]) expect((await result(new Response("no", { status }))).result).toBe("refused");
    expect((await result(new Response(null, { status: 302, headers: { Location: "https://evil.example/" } }))).result).toBe("refused");
    // 406 is Microsoft's answer to a sender that is over its limit: later, as 429 is everywhere else.
    for (const status of [406, 429, 500, 502, 503]) expect((await result(new Response("later", { status }))).result).toBe("unreachable");
    expect(sent.every(([to, init]) => to === url.href && init.redirect === "manual" && init.method === "POST")).toBe(true);
  });

  it("reads Retry-After as seconds or as a date", async () => {
    const after = async (v: string) => (await result(new Response(null, { status: 429, headers: { "Retry-After": v } }))).retryAfterMs;
    expect(await after("120")).toBe(120_000);
    expect(await after(new Date(1_800_000_000_000 + 30_000).toUTCString())).toBe(30_000);
    expect(await after(new Date(1_700_000_000_000).toUTCString())).toBe(0);
    expect(await after("soon")).toBe(0);
  });

  it("names the real address in a header only for the fake service", async () => {
    answers(new Response(null, { status: 201 }));
    sent.length = 0;
    await post(url, { TTL: "60" }, new Uint8Array([1]), null, 0);
    await post(url, { TTL: "60" }, new Uint8Array([1]), "http://127.0.0.1:24500", 0);
    expect(sent.map(([to, init]) => [to, init.headers])).toEqual([
      [url.href, { TTL: "60" }],
      ["http://127.0.0.1:24500", { TTL: "60", "Lunafold-Push-To": url.href }],
    ]);
  });
});

describe("words (push.md §5)", () => {
  it("says times as people do", () => {
    expect([0, 59_000, 7.9 * 60_000, 60 * 60_000, 120 * 60_000, 134 * 60_000].map(duration)).toEqual(["1 min", "1 min", "7 min", "1 h", "2 h", "2 h 14 min"]);
    expect(duration(Number.MAX_SAFE_INTEGER)).toBe("9999 h 59 min");
  });

  it("names agents it knows, and others from their id alone", () => {
    const name = (agent?: string) => sentence("plan", { ...(agent === undefined ? {} : { agent }) }).replace(" asks about its plan.", "");
    expect(["claude", "codex", "gemini", "opencode", "antigravity", "my-agent_2", "x", "constructor", undefined].map(name)).toEqual(["Claude", "Codex", "Gemini", "OpenCode", "Antigravity", "Myagent2", "Agent", "Constructor", "Agent"]);
    expect(AGENT_PROFILES.map((p) => name(p.kind))).toEqual(AGENT_PROFILES.map((p) => p.pickerName));
  });

  it("takes the kind of a tool from its list alone", () => {
    const asks = (tool: unknown) => sentence("permission", { agent: "claude", tool });
    expect(asks("execute")).toBe("Claude asks before it runs a command.");
    for (const tool of ["edit", "delete", "move"]) expect(asks(tool)).toBe("Claude asks before it changes a file.");
    expect(asks("fetch")).toBe("Claude asks before it opens a web page.");
    for (const tool of ["read", "other", "constructor", "rm -rf /", null, undefined, 7, {}]) expect(asks(tool)).toBe("Claude asks for your permission.");
  });

  it("cleans and cuts names", () => {
    expect(titleOf("build-box", "shop\u202e\u200b\u0007\u061c")).toBe("shop on build-box");
    expect(titleOf("b".repeat(60), "p".repeat(60))).toBe(`${"p".repeat(40)} on ${"b".repeat(40)}`);
    expect(Array.from(titleOf("💻".repeat(41))).length).toBe(40);
    expect(titleOf("MacBook", "\u200b")).toBe("MacBook");
    expect(titleOf("")).toBe("Lunafold");
    expect([project("Files", "clients/shop"), project("Files", "")]).toEqual(["shop", "Files"]);
    // A worktree of Claude Code is named after a task: the folder it was made in is the project.
    expect([project("Files", "clients/shop/.claude/worktrees/fix-the-payroll-leak"), project("Files", ".claude/worktrees/try/src")]).toEqual(["shop", "Files"]);
  });

  it("names a session's project as its owner calls it, wherever the session was started in it", () => {
    const repo = (root: string, name?: string) => ({ root, kind: "repository" as const, name });
    const tree = (root: string, main?: ReturnType<typeof repo>, name?: string) => ({ root, kind: "worktree" as const, name, main });
    const top = (name?: string) => ({ root: "", kind: "workspace" as const, name });
    expect([project("Files", "shop/src/cart", repo("shop")), project("Files", "shop/src/cart", repo("shop", "Web shop"))]).toEqual(["shop", "Web shop"]);
    expect([project("Files", "src/cart", repo("")), project("Files", "src/cart", repo("", "Monolith"))]).toEqual(["Files", "Monolith"]);
    // In none but the linked folder: a name for all of it says less than the folder.
    expect([project("Files", "clients/shop", top("All of it")), project("Files", "", top("All of it")), project("Files", "", top())]).toEqual(["shop", "All of it", "Files"]);
    // A worktree has a name of its own, unless Claude Code named it after a task.
    expect([project("Files", "shop-2", tree("shop-2", repo("shop"))), project("Files", "shop/.trees/fix", tree("shop/.trees/fix", repo("shop")))]).toEqual(["shop-2", "fix"]);
    const task = "shop/.claude/worktrees/fix-the-payroll-leak";
    expect([project("Files", task, tree(task, repo("shop", "Web shop"))), project("Files", task, tree(task)), project("Files", task, tree(task, repo("shop"), "Payroll"))]).toEqual(["Web shop", "shop", "Payroll"]);
    expect(project("Files", ".claude/worktrees/try", tree(".claude/worktrees/try", repo("")))).toBe("Files");
  });

  it("finds a question at the end of a text", () => {
    for (const yes of ["Shall I?", "Shall I？", "هل أكمل؟", "**Shall I?**", "`Shall I?`\n", '"Shall I?"', "„Soll ich?“", "(Shall I?)", "「行いますか？」", "First this. Then: shall I?  \n\n"]) expect(ENDS_WITH_QUESTION.test(yes), yes).toBe(true);
    for (const no of ["Done.", "Why? Because.", "Shall I? Yes", "?a", "", "What? 1. This 2. That"]) expect(ENDS_WITH_QUESTION.test(no), no).toBe(false);
  });
});
