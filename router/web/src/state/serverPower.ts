import { POWER_PROVIDERS, type HostProvider, type MachinePower, type NoPlan, type PowerError, type PowerStopRequest } from "../contract.ts";
import { DOT, relativeTime } from "../lib/format.ts";
import { WAKE_ONE } from "./powerState.ts";

// The words of a server's Stop and Start (power.md §11, §12, §14): what its card says and offers in each state. What a
// stopped server costs is said only with the sentence of POWER_PROVIDERS, and the provider's own words stay as they are;
// every other line has at most 12 words.

export interface PowerButton {
  words: string;
  /** `start_key` and `drop_key`: the start key's yes, and what takes it back (power.md §8.6). */
  action: "stop" | "start" | "restart" | "start_key" | "drop_key";
  /** Of a stop or a restart. */
  body?: PowerStopRequest;
}
/** What the owner agrees to before a stop: one question for all of it. */
export interface PowerSheet {
  title: string;
  lines: string[];
  yes: PowerButton;
}
export interface PowerCard {
  /** What goes on now. */
  line: string;
  /** With a `sheet`, a tap on Stop, here or as `second`, opens that and sends nothing yet. */
  button?: PowerButton;
  second?: PowerButton;
  sheet?: PowerSheet;
  /** One or more lines, with "\n" between them. */
  note?: string;
  /** The one session that it waits for: `line` leads there. */
  session?: string;
  /** The server's provider, where only its own page helps. */
  page?: { words: string; href: string };
}
export interface PowerMachine {
  name: string;
  /** False without a connection to it; absent: not known. */
  online?: boolean;
  /** The hub has no room for what the server kept (state/hubRoom.ts `noRoomFor`). */
  noRoom?: boolean;
  /** What the owner reads before a Stop, whatever it ends: text from outside. */
  warn?: string;
  /** Absent from an older router. */
  power?: MachinePower;
}

/** Each provider's page with the owner's servers. */
const PAGES: Partial<Record<HostProvider, string>> = {
  aws: "https://console.aws.amazon.com/ec2/home",
  gcp: "https://console.cloud.google.com/compute/instances",
  azure: "https://portal.azure.com/",
  hetzner: "https://console.hetzner.com/",
  digitalocean: "https://cloud.digitalocean.com/droplets",
};

/** A session that a stop can wait for; `asks`: it waits for the owner's answer itself. */
export interface PowerSession {
  id: string;
  title: string;
  asks?: boolean;
}

type Verb = "stop" | "start";

const NEW_KEY = "Its start key stopped working. Wake a computer for a new one.";
const MAY_RUN = "It may be running.";

const rowOf = (p: MachinePower) => POWER_PROVIDERS.providers.find((r) => r.provider === p.provider);
/** "AWS"; at home, and for a provider that this page does not know, "your provider". */
const placeOf = (p: MachinePower) => (PAGES[p.provider] ? rowOf(p)?.name : undefined) ?? "your provider";
const upper = (text: string) => text.charAt(0).toUpperCase() + text.slice(1);
const files = (n: number) => `${n} file${n === 1 ? "" : "s"}`;
/** A name that ends in "/" is a folder: nobody knows which files of it are not saved. */
const isFolder = (name: string) => name.endsWith("/");

/** Nobody who could do it was awake then, and somebody is now: the router says that without words of a provider. */
const wasAlone = (p: MachinePower, e: PowerError, verb: Verb | "key"): boolean => e.class === "no_way" && !e.message && verb !== "key" && p.can[verb];

/** Why a stop, a start or a new start key did not end as asked, with one way on. A class that this page does not know is `failed`. */
function why(p: MachinePower, e: PowerError, verb: Verb | "key"): string {
  const at = placeOf(p);
  const tool = rowOf(p)?.tool;
  // With every computer asleep it was the key that the provider refused.
  if (p.asleep && p.key !== "none" && (e.class === "not_signed_in" || e.class === "not_allowed")) return NEW_KEY;
  switch (e.class) {
    case "busy":
      return verb === "stop" ? "Something was still busy with it. Try again." : "Something is still busy with it. Try again in a minute.";
    case "not_signed_in":
      return `Sign in to ${at} on your computer, then try again.`;
    case "not_allowed":
      return `Your sign-in at ${at} may not do this. Use another.`;
    case "not_found":
      return `${upper(at)} has no such server any more. Remove it here.`;
    case "not_tagged":
      return "Its tag is gone. Remove this server, then add it again.";
    case "no_capacity":
      return `${upper(at)} has no room for it now. Try again later.`;
    case "protected":
      return `It is protected at ${at}. Take that off there first.`;
    case "would_erase":
      return p.left?.digest ? "A stop erases its disks, and some files are not saved." : "Stopping it erases its local disks. It needs your yes.";
    case "too_many_rights":
      return "The start key could do too much. Allow a new one.";
    case "not_adopted":
      return `Run lunafold ${verb === "stop" ? "stop" : "start"} on a computer. It asks you once.`;
    case "no_tool":
      return tool ? `Your computer needs the ${tool} tool. Install it, then try again.` : "Your computer has no tool for it.";
    case "no_way":
      if (p.asleep && verb !== "key") return WAKE_ONE(verb);
      if (wasAlone(p, e, verb)) return "No computer was awake. Try again.";
      return `Lunafold cannot do this with this server. ${PAGES[p.provider] ? `Do it at ${at}` : "Do it by hand"}.`;
    case "unreachable":
      if (verb !== "start") return "No answer. Check that it has a connection, then try again.";
      if (p.provider === "home") return "Wake a computer in its own network, then try again.";
      return `No answer. ${p.mayRun ? MAY_RUN : "Try again."}`;
    case "ok":
    case "already":
    case "timeout":
      if (verb === "key") return "That took too long. Try again.";
      if (verb === "stop") return "It did not go off in time. Try again.";
      return `It did not come online. ${p.mayRun ? MAY_RUN : "Try again."}`;
    default:
      if (!e.message) return "Something went wrong. Try again.";
      return PAGES[p.provider] ? `${at} says: ${e.message}` : `The answer was: ${e.message}`;
  }
}

/** Why a server that is on has no Stop at all. */
function stays(p: MachinePower, reason: NoPlan): string {
  switch (reason) {
    case "grouped":
      return `Its group at ${placeOf(p)} would replace it, so it stays on.`;
    case "system_disk":
      return "Stopping it would erase its whole system, so it stays on.";
    case "no_return":
      return "Lunafold would not come back after a stop, so it stays on.";
    case "ids":
      return `Lunafold could not read which server it is at ${placeOf(p)}.`;
    case "wifi":
      return "Connect it with a cable. Nothing wakes it over Wi-Fi.";
    case "wake":
      return "Its network card cannot wake it, so it stays on.";
    case "not_seen":
      return "Add it again from a computer in its own network.";
    default:
      return "Lunafold cannot start this server again, so it stays on.";
  }
}

/** What helps where nothing works right now. */
function noWay(p: MachinePower, verb: Verb, away: boolean): string {
  if (p.noPlan) {
    if (!away) return stays(p, p.noPlan);
    return PAGES[p.provider] ? `Start it at ${placeOf(p)}.` : "Start it by hand.";
  }
  if (p.asleep) return WAKE_ONE(verb);
  return `Run lunafold ${verb} on a computer. It asks you once.`;
}

/** What the page shows from the tap until the hub has answered. */
export function afterTap(p: MachinePower, tap: Pick<PowerButton, "action">, now: number): MachinePower {
  const { step, next, waitsFor, result, left, ...same } = p;
  if (tap.action === "restart") return { ...same, state: "stopping", step: "reply", restarting: true, since: now, can: { start: false, stop: false, restart: false } };
  if (tap.action !== "start" && tap.action !== "stop") return p;
  const start = tap.action === "start";
  // Too late to change what goes on: it comes after that, or a wish of before is taken back.
  if (p.state === "starting" || step === "going_off") {
    const takesBack = start === (p.state === "starting");
    return { ...same, step, left, ...(takesBack ? {} : { next: start ? "start" : "stop" }) };
  }
  if (p.state === "stopping") return start ? { ...same, state: "on", since: now } : { ...same, step: "reply" };
  return { ...same, state: start ? "starting" : "stopping", since: now, ...(start ? {} : { step: "reply" }), can: { start: false, stop: false, restart: false } };
}

function programLines(p: Pick<MachinePower, "programs">): string[] {
  const programs = [...new Set(p.programs?.map((x) => x.name))];
  return programs.length === 0 ? [] : [programs.length === 1 ? "This program ends:" : "These programs end:", ...programs];
}

/** The same before a restart, which ends programs and nothing else. */
export function restartSheet(name: string, p: Pick<MachinePower, "programs">): PowerSheet | undefined {
  const lines = programLines(p);
  return lines.length === 0 ? undefined : { title: `Restart ${name}?`, lines, yes: { words: "Restart", action: "restart", body: { endPrograms: true } } };
}

/** What a stop ends that the owner has to agree to; undefined: nothing. */
function sheetOf(m: PowerMachine, p: MachinePower): PowerSheet | undefined {
  const lines = programLines(p);
  const body: PowerStopRequest = {};
  if (lines.length > 0) body.endPrograms = true;
  if (m.warn) lines.unshift(m.warn);
  if (p.erases) {
    lines.push(POWER_PROVIDERS.erases[p.erases], "Synced files are saved first. What does not sync is lost.");
    body.eraseOK = true;
  }
  const digest = p.result?.class === "would_erase" ? p.left?.digest : undefined;
  if (p.left && digest) {
    const names = p.left.names ?? [];
    const some = names.some(isFolder) ? "Some files" : files(p.left.files);
    lines.push(`${some} could not be saved and would be lost:`, ...names.map((n) => (isFolder(n) ? `what is new in ${n}` : n)));
    if (p.left.files > names.length) lines.push(`and ${p.left.files - names.length} more`);
    body.loseLeft = digest;
  }
  if (lines.length === 0) return undefined;
  return { title: `Stop ${m.name}?`, lines, yes: { words: digest ? "Stop without them" : "Stop", action: "stop", body } };
}

const START: PowerButton = { words: "Start", action: "start" };
const STOP: PowerButton = { words: "Stop", action: "stop" };
const KEEP_ON: PowerButton = { words: "Keep it on", action: "start" };

/** A server that stops: Stop now only while a reply runs, Keep it on until it goes off. */
function stopping(p: MachinePower, sessions: readonly PowerSession[]): PowerCard {
  if (p.step === "going_off") {
    // All is saved, and who could switch it off is asleep.
    const note = p.asleep && p.by.length === 0 ? { note: WAKE_ONE("stop") } : {};
    if (p.next === "start") return { line: "Going off, then it starts again", button: { words: "Leave it off", action: "stop" }, ...note };
    return { line: p.restarting && p.next !== "stop" ? "Restarting" : "Going off", ...note };
  }
  if (p.step === "saving") return { line: p.left?.files ? `Saving, ${files(p.left.files)} left` : "Saving everything", button: KEEP_ON };
  const waits = p.waitsFor ?? [];
  if (waits.length === 0) return { line: p.restarting ? "Restarting" : "Stopping", button: KEEP_ON };
  const card: PowerCard = { line: waits.length === 1 ? "Waits for 1 reply" : `Waits for ${waits.length} replies`, button: KEEP_ON };
  if (!p.restarting) [card.button, card.second] = [{ words: "Stop now", action: "stop", body: { now: true } }, KEEP_ON];
  const known = sessions.filter((s) => waits.includes(s.id));
  // A reply that asks the owner ends only after his answer.
  const one = known.find((s) => s.asks) ?? (waits.length === 1 ? known[0] : undefined);
  if (one) {
    const title = one.title.trim().split(/\s+/);
    const short = `${title.slice(0, 7).join(" ")}${title.length > 7 ? "..." : ""}`;
    card.line = one.asks ? `${short} needs you first` : `Waits for the reply in ${short}`;
    card.session = one.id;
  }
  return card;
}

/** The card of a server's Stop and Start; null without `power`: an older router, whose page stays as it is. */
export function powerCard(m: PowerMachine, sessions: readonly PowerSession[], now: number): PowerCard | null {
  const p = m.power;
  if (!p) return null;
  if (p.state === "stopping") return stopping(p, sessions);

  const sheet = p.can.stop ? sheetOf(m, p) : undefined;
  const stop: Pick<PowerCard, "button" | "sheet"> = p.can.stop ? { button: STOP, ...(sheet && { sheet }) } : {};
  if (p.state === "starting") {
    if (p.next === "stop") return { line: "Starting, then it goes off", button: KEEP_ON };
    return { line: p.restarting ? "Restarting" : "Starting", ...stop };
  }

  const off = p.state === "off" || p.state === "not_started";
  // A server that is on can be started only while there is no connection to it.
  const away = off || m.online === false || p.can.start;
  const card: PowerCard = { line: away ? "Not connected" : "On", ...stop };
  if (p.can.start) {
    card.button = START;
    if (p.can.stop) {
      // Away it may run all the same, and only the provider knows. What the owner asked for last comes first.
      if (p.state === "not_stopped") [card.button, card.second] = [STOP, START];
      else card.second = STOP;
    }
  }
  const notes: string[] = [];
  if (p.state === "off") {
    // The page's clock ticks every 30 s, and a phone's can be behind: it went off just now, not "in a moment".
    card.line = `Off${DOT}${relativeTime(p.since, Math.max(now, p.since))}`;
    if (p.left?.files) {
      const [some, s] = p.left.names?.some(isFolder) ? ["Some files", ""] : [(p.left.files === 1 && p.left.names?.[0]) || files(p.left.files), p.left.files === 1 ? "s" : ""];
      notes.push(m.noRoom ? `${some} stay${s} on it until your hub has room.` : `${some} wait${s} on it for its next start.`);
    }
    const bill = rowOf(p)?.stopped;
    if (bill) notes.push(bill);
  } else if (p.state === "not_started") {
    card.line = "Did not start";
  } else if (p.state === "not_stopped") {
    card.line = away ? "Not stopped, and not connected" : "Not stopped, still on";
  }
  if (p.result && (p.state === "not_started" || p.state === "not_stopped")) {
    const programs = p.state === "not_stopped" && p.result.class === "busy" && p.programs?.length;
    const words = programs ? "Programs still run on it." : why(p, p.result, p.state === "not_started" ? "start" : "stop");
    notes.push(words);
    if (m.noRoom && p.result.class === "would_erase" && p.left?.digest) notes.push("Your hub has no room for them.");
    // Whatever this start failed on, it can cost money meanwhile. A server without a place, or that is gone, does not run.
    if (p.mayRun && !words.endsWith(MAY_RUN) && p.result.class !== "no_capacity" && p.result.class !== "not_found") notes.push(MAY_RUN);
  }
  if (!card.button) {
    const more = noWay(p, away ? "start" : "stop", away);
    if (!notes.includes(more)) notes.push(more);
  }
  const href = PAGES[p.provider];
  const there = p.state === "not_stopped" && p.result !== undefined && (p.result.class === "protected" || (p.result.class === "no_way" && !wasAlone(p, p.result, "stop")));
  if (href && ((away && !card.button) || p.state === "not_started" || there)) card.page = { words: `Open ${placeOf(p)}`, href };

  if (card.second === undefined && p.keyOffer) {
    if (p.keyError) notes.push(why(p, p.keyError, "key"));
    notes.push(p.key === "failed" ? "Its start key stopped working. Allow a new one?" : "Start and stop it with your computers off, too?");
    card.second = { words: "Allow", action: "start_key" };
  } else if (p.noPlan) {
    // Nobody stops or starts such a server, so its key says nothing. The key goes when he removes the server.
  } else if (p.key === "failed") {
    if (!notes.includes(NEW_KEY)) notes.push(NEW_KEY);
  } else if (card.second === undefined && p.key !== "none") {
    notes.push(p.key === "ready" ? "It starts and stops with your computers off, too." : "Soon it starts and stops with your computers off, too.");
    card.second = { words: "Don't allow", action: "drop_key" };
  }
  if (notes.length > 0) card.note = notes.join("\n");
  return card;
}
