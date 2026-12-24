import { POWER_PROVIDERS, type HostProvider, type MachinePower, type NoPlan, type PowerError, type PowerStopRequest, type SessionSummary } from "../contract.ts";
import { DOT, relativeTime } from "../lib/format.ts";

// The words of a server's Stop and Start (power.md §11, §12, §14): what its card says and offers in each state. What a
// stopped server costs is said only with the sentence of POWER_PROVIDERS, and the provider's own words stay as they are;
// every other line has at most 12 words.

export interface PowerButton {
  words: string;
  action: "stop" | "start" | "restart" | "start_key";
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
  /** The one session whose reply it waits for: `line` leads there. */
  session?: string;
  /** The server's provider, where only its own page helps. */
  page?: { words: string; href: string };
}
export interface PowerMachine {
  name: string;
  /** False without a connection to it; absent: not known. */
  online?: boolean;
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

type Verb = "stop" | "start";

const rowOf = (p: MachinePower) => POWER_PROVIDERS.providers.find((r) => r.provider === p.provider);
/** "AWS"; at home, and for a provider that this page does not know, "your provider". */
const placeOf = (p: MachinePower) => (PAGES[p.provider] ? rowOf(p)?.name : undefined) ?? "your provider";
const upper = (text: string) => text.charAt(0).toUpperCase() + text.slice(1);
const files = (n: number) => `${n} file${n === 1 ? "" : "s"}`;
/** A name that ends in "/" is a folder: nobody knows which files of it are not saved. */
const isFolder = (name: string) => name.endsWith("/");

/** Why a stop, a start or a new start key did not end as asked, with one way on. A class that this page does not know is `failed`. */
function why(p: MachinePower, e: PowerError, verb: Verb | "key"): string {
  const at = placeOf(p);
  const tool = rowOf(p)?.tool;
  switch (e.class) {
    case "busy":
      return "Something is still busy with it. Try again in a minute.";
    case "not_signed_in":
      return `Sign in to ${at} on your computer, then try again.`;
    case "not_allowed":
      return `Your sign-in at ${at} may not do this. Use another.`;
    case "not_found":
      return `${upper(at)} has no such server any more. Remove it here.`;
    case "not_tagged":
      return `${upper(at)} does not show it as this server. Add it again.`;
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
      return p.asleep && verb !== "key" ? `Wake one of your computers to ${verb} it.` : `Lunafold cannot do this with this server. Do it at ${at}.`;
    case "unreachable":
      if (verb !== "start") return "No answer. Check that it has a connection, then try again.";
      return p.provider === "home" ? "Wake a computer in its own network, then try again." : "No answer. It may be running.";
    case "ok":
    case "already":
    case "timeout":
      if (verb === "key") return "That took too long. Try again.";
      return verb === "start" ? "It did not come online. It may be running." : "It did not go off in time. Try again.";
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
  if (p.asleep) return `Wake one of your computers to ${verb} it.`;
  return `Run lunafold ${verb} on a computer. It asks you once.`;
}

/** What a stop ends that the owner has to agree to; undefined: nothing. */
function sheetOf(m: PowerMachine, p: MachinePower): PowerSheet | undefined {
  const lines: string[] = [];
  const body: PowerStopRequest = {};
  const programs = [...new Set(p.programs?.map((x) => x.name))];
  if (programs.length > 0) {
    lines.push(programs.length === 1 ? "This program ends:" : "These programs end:", ...programs);
    body.endPrograms = true;
  }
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
function stopping(p: MachinePower, sessions: readonly { id: string; title: string }[]): PowerCard {
  if (p.step === "going_off") {
    if (p.next === "start") return { line: "Going off, then it starts again", button: { words: "Leave it off", action: "stop" } };
    return { line: p.restarting && p.next !== "stop" ? "Restarting" : "Going off" };
  }
  if (p.step === "saving") return { line: p.left?.files ? `${files(p.left.files)} left` : "Saving everything", button: KEEP_ON };
  const waits = p.waitsFor ?? [];
  if (waits.length === 0) return { line: p.restarting ? "Restarting" : "Stopping", button: KEEP_ON };
  const card: PowerCard = {
    line: waits.length === 1 ? "Waits for 1 reply" : `Waits for ${waits.length} replies`,
    button: p.restarting ? { words: "Restart now", action: "restart", body: { now: true } } : { words: "Stop now", action: "stop", body: { now: true } },
    second: KEEP_ON,
  };
  const only = waits.length === 1 ? sessions.find((s) => s.id === waits[0]) : undefined;
  if (only) {
    const title = only.title.trim().split(/\s+/);
    card.line = `Waits for the reply in ${title.slice(0, 7).join(" ")}${title.length > 7 ? "..." : ""}`;
    card.session = only.id;
  }
  return card;
}

/** The card of a server's Stop and Start; null without `power`: an older router, whose page stays as it is. */
export function powerCard(m: PowerMachine, sessions: readonly { id: string; title: string }[], now: number): PowerCard | null {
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
    card.line = `Off${DOT}${relativeTime(p.since, now)}`;
    if (p.left?.names?.some(isFolder)) notes.push("Some files wait on it for its next start.");
    else if (p.left?.files) notes.push(p.left.files === 1 ? "1 file waits on it for its next start." : `${p.left.files} files wait on it for its next start.`);
    const bill = rowOf(p)?.stopped;
    if (bill) notes.push(bill);
  } else if (p.state === "not_started") {
    card.line = "Not started";
  } else if (p.state === "not_stopped") {
    card.line = away ? "Not stopped, and not connected" : "Not stopped, still on";
  }
  if (p.result && (p.state === "not_started" || p.state === "not_stopped")) {
    const programs = p.state === "not_stopped" && p.result.class === "busy" && p.programs?.length;
    notes.push(programs ? "Programs still run on it." : why(p, p.result, p.state === "not_started" ? "start" : "stop"));
  }
  if (!card.button) {
    const more = noWay(p, away ? "start" : "stop", away);
    if (!notes.includes(more)) notes.push(more);
  }
  const href = PAGES[p.provider];
  const there = p.state === "not_stopped" && (p.result?.class === "no_way" || p.result?.class === "protected");
  if (href && ((away && !card.button) || p.state === "not_started" || there)) card.page = { words: `Open ${placeOf(p)}`, href };

  if (card.second === undefined && p.keyOffer) {
    if (p.keyError) notes.push(why(p, p.keyError, "key"));
    notes.push("Start it with your computers off, too?");
    card.second = { words: "Allow", action: "start_key" };
  } else if (p.key === "failed") {
    notes.push("Its start key stopped working. Wake a computer for a new one.");
  }
  if (notes.length > 0) card.note = notes.join("\n");
  return card;
}

/** The button of the box of a session whose server is off; null: the message goes as always. */
export function startAndSend(session: Pick<SessionSummary, "runnerDeviceId">, m: PowerMachine): PowerButton | null {
  const p = m.power;
  // A session that a machine holds runs there already.
  if (!p || session.runnerDeviceId !== null || !p.can.start || p.state === "stopping" || p.state === "starting") return null;
  return { words: "Start and send", action: "start" };
}
