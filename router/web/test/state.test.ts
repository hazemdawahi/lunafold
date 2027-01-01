import { afterEach, describe, expect, it } from "vitest";
import elicRequested from "../../../contracts/examples/stream/CanonicalEvent.elicitation-requested.json";
import errorSummary from "../../../contracts/examples/stream/SessionSummary.error.json";
import pausedSummary from "../../../contracts/examples/stream/SessionSummary.paused.json";
import runningSummary from "../../../contracts/examples/stream/SessionSummary.running.json";
import sessionsChanged from "../../../contracts/examples/stream/SessionsChangedMsg.json";
import statusYes from "../../../contracts/examples/files-api/DeploymentStatus.owner-yes.json";
import { D, type AcpElicitationSchema, type DeploymentStatus, type SessionRequest, type SessionSummary } from "../src/contract.ts";
import { ApiError } from "../src/api/errors.ts";
import { captureSetupLink, normalizeUserCode, parseApproveId } from "../src/auth/links.ts";
import { guessPasskeyName, PasskeyCancelled, passkeyError, unlockName } from "../src/auth/passkeys.ts";
import { completeStepUp, requestStepUp, StepUpCancelled, stepUpFresh, stepUpState, withOwnerYes, withStepUp } from "../src/auth/stepUp.ts";
import { serverClock } from "../src/lib/clock.ts";
import { app, leaveRequest, onViewerMessage, onViewerState, refreshStatus, showLastLook, signedOut } from "../src/state/app.ts";
import { buildContent, initialValues, parseSchema, typedIn } from "../src/state/elicitation.ts";
import { forgetFirstWords, noteFirstWords } from "../src/state/firstWords.ts";
import { nearLimit, promptBytes, promptPreview, textPrompt } from "../src/state/prompt.ts";
import { applySessionsChanged, canRetry, mergeSessionsPage, needsOwner, sessionTitle, sortedSessions } from "../src/state/sessions.ts";
import { sessionWords } from "../src/state/sessionWords.ts";
import { errorWords, PAUSED_REASONS, pausedWords } from "../src/state/words.ts";
import { answerPermission, needsApproveStepUp } from "../src/ui/sessions/PermissionCard.tsx";
import { href, parseHash } from "../src/ui/router.ts";
import { setFetch } from "../src/api/http.ts";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { flush } from "./helpers/timers.ts";

afterEach(() => {
  completeStepUp(false);
  app.set({ stepUpAt: null, status: null });
});

describe("step-up (auth.md §4.4)", () => {
  it("is fresh within stepUpMaxAgeMs minus a margin, on router time", () => {
    const now = serverClock.now();
    app.set({ stepUpAt: now - 60_000 });
    expect(stepUpFresh(D.stepUpMaxAgeMs, now)).toBe(true);
    app.set({ stepUpAt: now - D.stepUpMaxAgeMs + 1000 });
    expect(stepUpFresh(D.stepUpMaxAgeMs, now)).toBe(false);
    expect(stepUpFresh(D.stepUpApproveMaxAgeMs, now)).toBe(true);
    app.set({ stepUpAt: null });
    expect(stepUpFresh(D.stepUpMaxAgeMs, now)).toBe(false);
  });

  it("asks before the action when stale, and the action runs once confirmed", async () => {
    let runs = 0;
    const p = withStepUp(async () => ++runs, { reason: "Purge" });
    await flush();
    expect(stepUpState.get().request?.reason).toBe("Purge");
    expect(runs).toBe(0);
    completeStepUp(true);
    expect(await p).toBe(1);
  });

  it("skips the prompt when fresh and asks once more on 403 step_up_required", async () => {
    app.set({ stepUpAt: serverClock.now() });
    let runs = 0;
    const p = withStepUp(async () => {
      runs++;
      if (runs === 1) throw new ApiError(403, { code: "step_up_required" });
      return "ok";
    }, { reason: "Create app password" });
    await flush();
    expect(stepUpState.get().request).not.toBeNull();
    completeStepUp(true);
    expect(await p).toBe("ok");
    expect(runs).toBe(2);
  });

  it("does not retry other errors and rejects when cancelled", async () => {
    app.set({ stepUpAt: serverClock.now() });
    await expect(withStepUp(async () => Promise.reject(new ApiError(409, { code: "conflict" })), { reason: "x" })).rejects.toMatchObject({ code: "conflict" });
    app.set({ stepUpAt: null });
    let ran = false;
    const p = withStepUp(async () => {
      ran = true;
    }, { reason: "x" });
    await flush();
    completeStepUp(false);
    await expect(p).rejects.toBeInstanceOf(StepUpCancelled);
    expect(ran).toBe(false);
  });

  it("a second request cancels the first one", async () => {
    const first = requestStepUp("one");
    const second = requestStepUp("two");
    await expect(first).rejects.toBeInstanceOf(StepUpCancelled);
    expect(stepUpState.get().request?.reason).toBe("two");
    completeStepUp(true);
    await expect(second).resolves.toBeUndefined();
  });

  it("allow answers on laptop sessions need the approve step-up, others none", () => {
    const allow = { optionId: "allow_once", name: "Allow", kind: "allow_once" } as const;
    const reject = { optionId: "reject_once", name: "Reject", kind: "reject_once" } as const;
    expect(needsApproveStepUp(allow, { where: "laptop" })).toBe(true);
    expect(needsApproveStepUp({ ...allow, kind: "allow_always" }, { where: "laptop" })).toBe(true);
    expect(needsApproveStepUp(reject, { where: "laptop" })).toBe(false);
    expect(needsApproveStepUp(allow, { where: "cloud" })).toBe(false);
    expect(needsApproveStepUp(allow, null)).toBe(false);
    // The owner's yes covers it (D-378).
    app.set({ status: statusYes as unknown as DeploymentStatus });
    expect(needsApproveStepUp(allow, { where: "laptop" })).toBe(false);
  });

  it("answers send the option unchanged; a stale `where` still gets the passkey prompt on 403 step_up_required", async () => {
    const posted: unknown[] = [];
    let refuse = 1;
    setFetch(async (_input, init) => {
      posted.push(JSON.parse(String(init.body)));
      if (refuse-- > 0) return apiError(403, "step_up_required");
      return json(200, { resolved: true });
    });
    const allow = { optionId: "opt-allow", name: "Allow", kind: "allow_once" } as const;
    // The page thinks the session runs in the cloud: no prompt before the first try.
    const p = answerPermission("s1", "per_01", allow, { where: "cloud" });
    await flush();
    expect(posted).toHaveLength(1);
    expect(stepUpState.get().request?.reason).toBe("Allow this action on your computer");
    completeStepUp(true);
    await p;
    expect(posted).toEqual([
      { outcome: { outcome: "selected", optionId: "opt-allow" } },
      { outcome: { outcome: "selected", optionId: "opt-allow" } },
    ]);
  });

  it("a laptop allow asks before sending when the step-up is older than stepUpApproveMaxAgeMs; already_resolved is not an error", async () => {
    let posts = 0;
    setFetch(async () => {
      posts++;
      return apiError(409, "already_resolved");
    });
    app.set({ stepUpAt: serverClock.now() - D.stepUpApproveMaxAgeMs - 1 });
    const p = answerPermission("s1", "per_02", { optionId: "a", name: "Allow", kind: "allow_always" }, { where: "laptop" });
    await flush();
    expect(posts).toBe(0);
    completeStepUp(true);
    await expect(p).resolves.toBeUndefined();
    expect(posts).toBe(1);
    // Within the window: no prompt.
    app.set({ stepUpAt: serverClock.now() - 60_000 });
    await expect(answerPermission("s1", "per_03", { optionId: "a", name: "Allow", kind: "allow_once" }, { where: "laptop" })).resolves.toBeUndefined();
    expect(stepUpState.get().request).toBeNull();
    expect(posts).toBe(2);
  });
});

describe("setup and approval links (auth.md §3, §4.1)", () => {
  const code = `lfs_${"A".repeat(43)}`;
  const hist = () => {
    const calls: unknown[][] = [];
    return { calls, h: { replaceState: (...a: unknown[]) => void calls.push(a) } as unknown as History };
  };

  it("reads the code from /setup#code= and removes the fragment at once", () => {
    const { calls, h } = hist();
    expect(captureSetupLink({ pathname: "/setup", hash: `#code=${code}` }, h)).toEqual({ code, malformed: false });
    expect(calls).toEqual([[null, "", "/setup"]]);
  });

  it("reads that the hub has a passkey already, and no other word", () => {
    const { calls, h } = hist();
    expect(captureSetupLink({ pathname: "/setup", hash: `#code=${code}&has=passkey` }, h)).toEqual({ code, malformed: false, hasPasskey: true });
    expect(captureSetupLink({ pathname: "/setup", hash: `#code=${code}&has=<b>` }, h)).toEqual({ code, malformed: false });
    expect(captureSetupLink({ pathname: "/setup", hash: "#code=lfs_short&has=passkey" }, h)).toEqual({ code: null, malformed: true });
    expect(calls).toEqual([[null, "", "/setup"], [null, "", "/setup"], [null, "", "/setup"]]);
  });

  it("flags malformed codes, still clearing the fragment", () => {
    const { calls, h } = hist();
    expect(captureSetupLink({ pathname: "/setup", hash: "#code=lfs_short" }, h)).toEqual({ code: null, malformed: true });
    expect(captureSetupLink({ pathname: "/setup", hash: `#code=${code}<script>` }, h)).toEqual({ code: null, malformed: true });
    expect(calls).toHaveLength(2);
  });

  it("ignores other paths and a bare /setup", () => {
    const { calls, h } = hist();
    expect(captureSetupLink({ pathname: "/", hash: `#code=${code}` }, h)).toBeNull();
    expect(captureSetupLink({ pathname: "/setup", hash: "" }, h)).toEqual({ code: null, malformed: false });
    expect(calls).toEqual([]);
  });

  it("parses approval ids and normalizes typed user codes", () => {
    expect(parseApproveId("#atr_01m9zm50nr1avr1fbabceqxvvg")).toBe("atr_01m9zm50nr1avr1fbabceqxvvg");
    expect(parseApproveId("#atr_81m9zm50nr1avr1fbabceqxvvg")).toBeNull();
    expect(parseApproveId("#atr_01m9zm50nr1avr1fbabceqxvvi")).toBeNull();
    expect(normalizeUserCode("abcd efgh")).toBe("ABCD-EFGH");
    expect(normalizeUserCode("WXYZ-2345")).toBe("WXYZ-2345");
    expect(normalizeUserCode("ABCD-EFGI")).toBeNull(); // I is not in the alphabet
    expect(normalizeUserCode("ABCD-EFG0")).toBeNull();
    expect(normalizeUserCode("ABC")).toBeNull();
  });
});

describe("the owner's yes (auth.md §4.5, D-370)", () => {
  const status = statusYes as unknown as DeploymentStatus;
  const without = { ...status, ownerYes: undefined };
  const refused = new ApiError(422, { code: "invalid_request", message: "no", details: { field: "agentModeId", reason: "not_allowed" } });
  const asked = () => stepUpState.get().request?.yes ?? null;

  it("asks once before the two modes, and for nothing else", async () => {
    app.set({ status: without });
    await expect(withOwnerYes("acceptEdits", async () => "sent")).resolves.toBe("sent");
    let runs = 0;
    const p = withOwnerYes("bypassPermissions", async () => ++runs);
    await flush();
    expect(asked()).toEqual({ mode: "bypassPermissions", newSessions: true });
    expect(runs).toBe(0);
    completeStepUp(true);
    await expect(p).resolves.toBe(1);
    // While it stands, either mode is one tap.
    app.set({ status });
    await expect(withOwnerYes("auto", async () => "sent")).resolves.toBe("sent");
    expect(asked()).toBeNull();
  });

  it("a no runs nothing", async () => {
    app.set({ status: without });
    let runs = 0;
    const p = withOwnerYes("auto", async () => ++runs, false);
    await flush();
    expect(asked()).toEqual({ mode: "auto", newSessions: false });
    completeStepUp(false);
    await expect(p).rejects.toBeInstanceOf(StepUpCancelled);
    expect(runs).toBe(0);
  });

  it("with no status yet the router decides: its refusal asks, another failure does not", async () => {
    let runs = 0;
    const p = withOwnerYes("auto", async () => {
      if (++runs === 1) throw refused;
      return "sent";
    });
    await flush();
    expect(runs).toBe(1);
    expect(asked()).toEqual({ mode: "auto", newSessions: true });
    completeStepUp(true);
    await expect(p).resolves.toBe("sent");
    expect(runs).toBe(2);
    await expect(withOwnerYes("auto", () => Promise.reject(new ApiError(409, { code: "invalid_state" })))).rejects.toMatchObject({ code: "invalid_state" });
    await expect(withOwnerYes("plan", () => Promise.reject(refused))).rejects.toBe(refused);
    expect(asked()).toBeNull();
  });
});

describe("the unlock's name on the screens", () => {
  it("is what each system calls its own, and never the word passkey", () => {
    const ua = {
      iphone: "Mozilla/5.0 (iPhone; CPU iPhone OS 26_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.2 Mobile/15E148 Safari/604.1",
      ipad: "Mozilla/5.0 (iPad; CPU OS 26_2 like Mac OS X) AppleWebKit/605.1.15",
      mac: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.2 Safari/605.1.15",
      windows: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36",
      android: "Mozilla/5.0 (Linux; Android 16; Pixel 9) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Mobile Safari/537.36",
      linux: "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36",
    };
    expect(unlockName(ua.iphone, true)).toBe("Face ID");
    expect(unlockName(ua.mac, false)).toBe("Touch ID");
    expect(unlockName(ua.windows, true)).toBe("Windows Hello");
    expect(unlockName(ua.android, true)).toBe("your fingerprint or face");
    expect(unlockName(ua.linux, false)).toBe("your face, fingerprint or screen lock");
    // Most iPads have Touch ID, and Safari there says it is a Mac.
    expect(unlockName(ua.ipad, true)).toBe("Face ID or Touch ID");
    expect(unlockName(ua.mac, true)).toBe("Face ID or Touch ID");
  });
});

describe("passkey errors", () => {
  it("maps WebAuthn failures to owner-facing outcomes", () => {
    expect(passkeyError(Object.assign(new Error("x"), { name: "NotAllowedError" }))).toBeInstanceOf(PasskeyCancelled);
    expect(passkeyError({ name: "InvalidStateError" }).message).toMatch(/already has a Lunafold passkey/);
    expect(passkeyError({ name: "SecurityError" }).message).toMatch(/do not work at this address\. Open your hub/);
    // What else a browser says is for whoever wrote the page: the owner reads one sentence of ours.
    const theirs = Object.assign(new Error("Resident credentials or empty 'allowCredentials' lists are not supported at this time."), { name: "NotSupportedError" });
    expect(passkeyError(theirs)).toMatchObject({ message: "This browser could not use a passkey. Try again, or use another browser or device.", cause: theirs });
  });

  it("a new passkey gets the name of its device", () => {
    expect(guessPasskeyName("Mozilla/5.0 (iPhone; CPU iPhone OS 26_2 like Mac OS X)", true)).toBe("iPhone");
    expect(guessPasskeyName("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)", false)).toBe("Mac");
    expect(guessPasskeyName("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)", true)).toBe("iPad");
    expect(guessPasskeyName("Mozilla/5.0 (Linux; Android 16; Pixel 9)", true)).toBe("Android phone");
    expect(guessPasskeyName("Mozilla/5.0 (X11; Linux x86_64)", false)).toBe("Linux PC");
    expect(guessPasskeyName("curl/8", false)).toBe("Passkey");
  });
});

describe("elicitation forms (stream.md §10, files-api.md §10.8)", () => {
  it("parses the contract example", () => {
    const form = parseSchema(elicRequested.data.requestedSchema as unknown as AcpElicitationSchema);
    expect(form.fields.map((f) => [f.name, f.kind, f.title, f.required])).toEqual([["branch", "string", "Branch", true]]);
    expect(buildContent(form, { branch: "" })).toEqual({ content: null, errors: { branch: "Required" } });
    expect(buildContent(form, { branch: "main" })).toEqual({ content: { branch: "main" }, errors: null });
  });

  const schema = {
    type: "object",
    properties: {
      name: { type: "string", minLength: 2, maxLength: 4 },
      email: { type: "string", format: "email" },
      site: { type: "string", format: "uri" },
      day: { type: "string", format: "date" },
      count: { type: "integer", minimum: 1, maximum: 5, default: 2 },
      ratio: { type: "number" },
      ok: { type: "boolean", default: true },
      color: { type: "string", enum: ["r", "g"], enumNames: ["Red", "Green"] },
      size: { oneOf: [{ const: "s", title: "Small" }, { const: "l", title: "Large" }] },
      tags: { type: "array", items: { enum: ["a", "b", "c"] }, minItems: 1, maxItems: 2 },
      nested: { type: "object", properties: {} },
      apiToken: { type: "string" },
    },
    required: ["name", "tags"],
  } as unknown as AcpElicitationSchema;

  it("supports the field kinds, flags unsupported ones and secrets", () => {
    const form = parseSchema(schema);
    expect(form.fields.map((f) => f.kind)).toEqual(["string", "string", "string", "string", "integer", "number", "boolean", "select", "select", "multiselect", "string"]);
    expect(form.unsupported).toEqual(["nested"]);
    expect(form.asksForSecret).toBe(true);
    expect(form.fields.find((f) => f.name === "color")!.options).toEqual([
      { value: "r", label: "Red" },
      { value: "g", label: "Green" },
    ]);
    expect(initialValues(form)).toMatchObject({ count: "2", ok: true, tags: [], name: "" });
    // Only choices are ever kept in the browser (contracts/auth.md §9).
    const both = parseSchema({ type: "object", properties: { deploy: { type: "boolean" }, where: { type: "string", enum: ["staging", "production"] }, why: { type: "string" }, copies: { type: "integer" } } } as unknown as AcpElicitationSchema);
    const accept = (content: Record<string, string | number | boolean>) => typedIn(both, { action: "accept", content });
    expect([accept({ deploy: true, where: "staging" }), accept({ deploy: true, why: "the old key was sk-1" }), accept({ copies: 3 }), accept({ other: "?" }), typedIn(both, { action: "decline" })]).toEqual([false, true, true, true, false]);
    expect(parseSchema({ type: "object", properties: { pw: { type: "string", format: "password" } } } as unknown as AcpElicitationSchema).asksForSecret).toBe(true);
    expect(parseSchema({ type: "object", properties: { branch: { type: "string" } } } as unknown as AcpElicitationSchema).asksForSecret).toBe(false);
    expect(parseSchema(null).fields).toEqual([]);
  });

  it("validates every rule and leaves out empty optional fields", () => {
    const form = parseSchema(schema);
    const bad = buildContent(form, {
      ...initialValues(form),
      name: "x",
      email: "not-mail",
      site: "nope",
      day: "17/12/2026",
      count: "2.5",
      ratio: "abc",
      color: "blue",
      tags: ["a", "b", "c"],
    });
    expect(bad.errors).toEqual({
      name: "At least 2 characters",
      email: "Not an email address",
      site: "Not a URL",
      day: "Use YYYY-MM-DD",
      count: "Whole number only",
      ratio: "Not a number",
      color: "Not one of the choices",
      tags: "Choose at most 2",
    });
    const good = buildContent(form, { ...initialValues(form), name: "😀😀😀😀", count: "5", ok: false, tags: ["a", "zzz"], size: "l" });
    expect(good).toEqual({ content: { name: "😀😀😀😀", count: 5, ok: false, size: "l", tags: ["a"] }, errors: null });
    expect(buildContent(form, { ...initialValues(form), name: "ab", count: "9", tags: [] }).errors).toEqual({ count: "At most 5", tags: "Choose at least one" });
  });
});

describe("prompts (files-api.md §10.6)", () => {
  // Send is off for an empty one, and for one past the limit: composer.test.tsx and newSession.test.tsx.
  it("counts a prompt near promptMaxBytes of serialized content, and knows when it is over", () => {
    expect(nearLimit("hello")).toBeNull();
    const overhead = promptBytes(textPrompt(""));
    expect(nearLimit("a".repeat(D.promptMaxBytes * 0.8 - overhead))).toBeNull();
    expect(nearLimit("a".repeat(D.promptMaxBytes - overhead))).toEqual({ bytes: D.promptMaxBytes, over: false });
    expect(nearLimit("a".repeat(D.promptMaxBytes - overhead + 1))).toEqual({ bytes: D.promptMaxBytes + 1, over: true });
    expect(promptBytes(textPrompt('"'))).toBe(overhead + 2); // JSON escaping counts
    // So do the colours of a terminal's log: each of these letters is written as six.
    expect(nearLimit("\u001b".repeat(Math.ceil(D.promptMaxBytes / 6)))?.over).toBe(true);
  });

  it("previews the first line of queued prompts", () => {
    expect(promptPreview(textPrompt("first line\nsecond"))).toBe("first line");
    expect(promptPreview(textPrompt("x".repeat(200)))).toHaveLength(141);
  });
});

describe("sessions list (stream.md §6)", () => {
  const running = runningSummary as unknown as SessionSummary;
  /** Why a session waits and what helps, in one line. */
  const why = (reason: string | null) => Object.values(pausedWords(reason)).join(" ");

  it("applies sessions.changed with removals", () => {
    const map = applySessionsChanged({ "7e1d2c3b-4a5f-4e6d-9c8b-7a6f5e4d3c2b": running }, sessionsChanged.sessions as unknown as SessionSummary[], sessionsChanged.removed);
    expect(Object.keys(map)).toEqual([sessionsChanged.sessions[0]!.sessionId]);
  });

  it("never lets an older HTTP page overwrite newer live data", () => {
    const live = { ...running, updatedAt: 200, title: "live" };
    const merged = mergeSessionsPage({ [running.sessionId]: live }, [{ ...running, updatedAt: 100, title: "stale" }]);
    expect(merged[running.sessionId]!.title).toBe("live");
    expect(mergeSessionsPage({}, [running])[running.sessionId]).toBe(running);
  });

  it("sorts by last activity and filters archived and space", () => {
    const a = { ...running, sessionId: "a", lastActivityAt: 1 };
    const b = { ...running, sessionId: "b", lastActivityAt: 3 };
    const c = { ...running, sessionId: "c", lastActivityAt: 2, archived: true };
    const d = { ...running, sessionId: "d", lastActivityAt: 4, spaceId: "spc_other" };
    const map = { a, b, c, d };
    expect(sortedSessions(map).map((s) => s.sessionId)).toEqual(["d", "b", "a"]);
    expect(sortedSessions(map, { archived: true }).map((s) => s.sessionId)).toEqual(["c"]);
    expect(sortedSessions(map, { spaceId: running.spaceId }).map((s) => s.sessionId)).toEqual(["b", "a"]);
  });

  it("a session needs its owner for an open request, for a question in its terminal and for its folder's trust", () => {
    const needs = (over: Partial<SessionSummary>) => needsOwner({ pendingInputs: 0, pausedReason: null, ...over });
    expect([needs({}), needs({ pausedReason: "laptop_away" })]).toEqual([false, false]);
    expect([needs({ pendingInputs: 1 }), needs({ terminalAsk: "plan" }), needs({ pausedReason: "trust_needed" })]).toEqual([true, true, true]);
  });

  it("explains paused and error reasons and offers retry where it applies", () => {
    const paused = pausedSummary as unknown as SessionSummary;
    const errored = errorSummary as unknown as SessionSummary;
    expect(why(paused.pausedReason)).not.toBe(why("brand_new_reason"));
    // A reason of a newer hub gets a plain sentence, and its code is never on the screen.
    expect(why("brand_new_reason")).toBe("This session waits.");
    expect(errorWords("brand_new_reason")).toBe("This session stopped with an error.");
    // The agent's or the hub's own words stand after it (sessionWords.ts `detail`).
    const failed = sessionWords({ ...errored, errorReason: "resume_failed", errorMessage: "after 3 attempts" }, []);
    expect([failed.line, failed.detail]).toEqual(["Claude could not resume the session.", "after 3 attempts"]);
    expect(canRetry(errored)).toBe(true);
    expect(canRetry(running)).toBe(false);
    expect(sessionTitle({ title: "  ", cwd: "app", sessionId: "x" })).toBe("Session in app");
    expect(sessionTitle({ title: null, cwd: "", sessionId: "0123456789" })).toBe("Session 01234567");
    // One that this page has started has the first line of its message for a title, until the agent gives it its own.
    noteFirstWords("x", "Fix the checkout test\nIt fails with a discount.");
    expect(sessionTitle({ title: null, cwd: "app", sessionId: "x" })).toBe("Fix the checkout test");
    expect(sessionTitle({ title: "The checkout test", cwd: "app", sessionId: "x" })).toBe("The checkout test");
    forgetFirstWords();
    expect(sessionTitle({ title: null, cwd: "app", sessionId: "x" })).toBe("Session in app");
  });

  it("install_failed names what the machine installs from npm and that a retry can help (machine.md §1.7)", () => {
    // The image holds no Claude Code: the machine installs it and the ACP adapter from npm, which can be down.
    expect(errorWords("install_failed")).toMatch(/^The server could not install Claude Code or its ACP adapter from npm\. Retry/);
    expect(errorWords("install_failed", "build-box")).toMatch(/^build-box could not install Claude Code/);
    expect(canRetry({ state: "error", pausedReason: null })).toBe(true);
  });

  it("offers Retry only for the paused reasons an owner retry clears (modes.md §3.3), and the text says so", () => {
    const retryable = ["machine_start_failed", "input_timeout", "agent_auth_failed", "space_too_large", "state_unavailable"];
    expect(PAUSED_REASONS).toHaveLength(13);
    for (const reason of PAUSED_REASONS) {
      const offered = canRetry({ state: "paused", pausedReason: reason });
      expect([reason, offered]).toEqual([reason, retryable.includes(reason)]);
      // The banner never tells the owner to retry where no Retry button is shown.
      expect([reason, /retry/i.test(why(reason))]).toEqual([reason, offered]);
    }
    expect(canRetry({ state: "paused", pausedReason: "open_in_stale_terminal" })).toBe(false);
    expect(canRetry({ state: "paused", pausedReason: "laptop_away" })).toBe(false);
    expect(canRetry({ state: "paused", pausedReason: null })).toBe(false);
  });
});

describe("sessions snapshot marker (stream.md §6)", () => {
  const s = (id: string) => ({ ...(runningSummary as unknown as SessionSummary), sessionId: id });
  const page = (ids: string[], snapshot?: { done: boolean }) => onViewerMessage({ v: 1, type: "sessions.changed", ts: 1, sessions: ids.map(s), removed: [], ...(snapshot ? { snapshot } : {}) });
  const held = () => Object.keys(app.get().sessions).sort();
  afterEach(() => app.set({ sessions: {} }));

  it("drops a session held before a reconnect that the completed snapshot did not list", () => {
    app.set({ sessions: { a: s("a"), b: s("b"), c: s("c") } });
    onViewerState({ kind: "connecting" });
    page(["a"], { done: false });
    // A live change while the snapshot is open counts as listed.
    page(["c"]);
    expect(held()).toEqual(["a", "b", "c"]);
    page([], { done: true });
    expect(held()).toEqual(["a", "c"]);
  });

  it("never drops on live changes, and a snapshot cut by a reconnect does not count", () => {
    app.set({ sessions: { a: s("a"), b: s("b") } });
    page(["x"]);
    expect(held()).toEqual(["a", "b", "x"]);
    page(["a"], { done: false });
    onViewerState({ kind: "waiting", retryAt: 0, attempt: 0, lastCode: 1006 });
    onViewerState({ kind: "connecting" });
    page(["b"], { done: true });
    expect(held()).toEqual(["b"]);
  });
});

describe("the hub's status", () => {
  const says = (serverTime: number, name: string, patch: Partial<DeploymentStatus> = {}) => ({ ...(statusYes as unknown as DeploymentStatus), serverTime, routerVersion: name, ...patch });
  const push = (status: DeploymentStatus) => onViewerMessage({ v: 1, type: "status.changed", ts: 1, status } as never);
  const shown = () => app.get().status?.routerVersion;

  it("keeps what the live connection has said when an older answer comes after it", async () => {
    let give!: (s: DeploymentStatus) => void;
    setFetch(async () => json(200, await new Promise<DeploymentStatus>((resolve) => (give = resolve))));
    const asked = refreshStatus();
    await flush();
    push(says(2000, "newer"));
    give(says(1000, "older"));
    await asked;
    expect(shown()).toBe("newer");
    // One that is as new, or newer, takes its place, and so does one of another deployment, whose clock says nothing here.
    for (const next of [says(2000, "as new"), says(3000, "newest"), says(1, "another", { deploymentId: "dep_01m1kd33y8hkhye7qrcdejqwkt" })]) {
      setFetch(async () => json(200, next));
      await refreshStatus();
      expect(shown()).toBe(next.routerVersion);
    }
  });

  it("takes any answer over the copy of last time, whose time is this browser's", async () => {
    signedOut();
    app.set({ auth: "unknown" });
    showLastLook({ savedAt: 9000, needs: 0, jobs: 0, above: null, status: says(9000, "copy"), sessions: {}, projects: {}, kept: {}, models: {} });
    setFetch(async () => json(200, says(1000, "hub")));
    await refreshStatus();
    expect(shown()).toBe("hub");
    signedOut();
    app.set({ auth: "unknown" });
  });
});

describe("requests that wait (stream.md §6, D-344)", () => {
  const r = (requestId: string) => ({ requestId, state: "pending", pausedReason: "trust_needed" }) as unknown as SessionRequest;
  const push = (requests?: SessionRequest[]) => onViewerMessage({ v: 1, type: "sessions.changed", ts: 1, sessions: [], removed: [], ...(requests ? { requests } : {}) });
  const state = () => [app.get().requests.map((x) => x.requestId), app.get().openRequest?.requestId ?? null];
  afterEach(() => app.set({ requests: [], openRequest: null }));

  it("keeps the list a message brings, and leaves it when a message brings none", () => {
    push([r("req_1"), r("req_2")]);
    push();
    expect(state()).toEqual([["req_1", "req_2"], null]);
    push([]);
    expect(state()).toEqual([[], null]);
  });

  it("opens the question of a request whose sheet closed during its start, once", () => {
    leaveRequest("req_1");
    push([r("req_2")]);
    expect(state()).toEqual([["req_2"], null]);
    push([r("req_2"), r("req_1")]);
    expect(state()).toEqual([["req_2", "req_1"], "req_1"]);
    app.set({ openRequest: null });
    push([r("req_1")]);
    expect(state()).toEqual([["req_1"], null]);
    // The list was faster than the sheet's own poll.
    leaveRequest("req_1");
    expect(state()).toEqual([["req_1"], "req_1"]);
  });

  it("opens no sheet for one that failed, or waits for a sign-in: it is in the list, and its card on Home says why", () => {
    for (const patch of [{ state: "failed", pausedReason: null }, { pausedReason: "agent_auth_missing" }] as const) {
      const listed = { ...r("req_1"), ...patch } as SessionRequest;
      leaveRequest("req_1");
      push([listed]);
      expect(state()).toEqual([["req_1"], null]);
      leaveRequest("req_1");
      expect(state()).toEqual([["req_1"], null]);
      // Nor later: it was not kept for the next time.
      push([r("req_1")]);
      expect(state()).toEqual([["req_1"], null]);
      push([]);
    }
  });

  it("brings back one left waiting for its machine once its folder asks, once and not before", () => {
    const waits = (requestId: string, pausedReason: string) => ({ ...r(requestId), pausedReason }) as SessionRequest;
    push([waits("req_1", "machine_offline")]);
    leaveRequest("req_1");
    leaveRequest("req_2"); // the sheet's own poll was faster than the list
    push([waits("req_1", "machine_offline"), waits("req_2", "laptop_away")]);
    expect(state()).toEqual([["req_1", "req_2"], null]);
    push([r("req_1"), waits("req_2", "laptop_away")]);
    expect(state()).toEqual([["req_1", "req_2"], "req_1"]);
    app.set({ openRequest: null });
    // The other one failed: its card on Home says why, and nothing opens, then or later.
    push([r("req_1"), { ...r("req_2"), state: "failed", pausedReason: null }]);
    expect(state()).toEqual([["req_1", "req_2"], null]);
    push([r("req_1"), r("req_2")]);
    expect(state()).toEqual([["req_1", "req_2"], null]);
  });
});

describe("hash routes", () => {
  it("round-trips encoded parts and queries", () => {
    const h = href(["files", "spc_1"], { path: "Fotos/Ü & #1.jpg", empty: undefined });
    expect(h).toBe("#/files/spc_1?path=Fotos%2F%C3%9C+%26+%231.jpg");
    const r = parseHash(h);
    expect(r.parts).toEqual(["files", "spc_1"]);
    expect(r.query.get("path")).toBe("Fotos/Ü & #1.jpg");
    expect(parseHash("#/sessions/%E0%A4%A").parts).toEqual(["sessions", "%E0%A4%A"]);
    expect(parseHash("").parts).toEqual([]);
  });
});
