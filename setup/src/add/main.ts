// `npx lunafold add <[user@]host>` (machine.md §6.7): the run of run.ts on setup's own screen.
import { awakeOn, pathsFor, sessionsOn } from "../context.ts";
import { aborted, SetupError } from "../errors.ts";
import type { Io } from "../io/types.ts";
import { cleanPath, pathOf, withPath } from "../lib/clean-path.ts";
import { type MainDeps, packageVersion } from "../open-run.ts";
import { loadState } from "../state.ts";
import { forHere } from "../ui/look.ts";
import { parseAdd } from "./args.ts";
import { type AddIo, type AddScreen, nodeAddIo } from "./io.ts";
import { run } from "./run.ts";

/** `argv`: what stands after `add`. Answers the exit status. */
export async function runAdd(argv: readonly string[], deps: MainDeps): Promise<number> {
  const options = parseAdd(argv, sessionsOn({ io: { sys: process } }), awakeOn({ io: { sys: process } }));
  if ("text" in options) {
    if (options.status === 0) process.stdout.write(forHere(options.text));
    else deps.write(forHere(options.text));
    return options.status;
  }
  const io = deps.makeIo(packageVersion(deps.root), { verbose: options.verbose });
  const { home, env, platform, pid } = io.sys;
  const stop = new AbortController();
  // Not the ones of `init`: an add says itself what is so on the server after Ctrl-C.
  if (deps.installSignalHandlers) {
    const cut = () => {
      // The terminal first: a program that has it, such as the agent's sign-in, leaves the cursor behind what was typed.
      io.keys.close();
      stop.abort();
    };
    for (const signal of ["SIGINT", "SIGTERM", "SIGHUP", "SIGQUIT"] as const) process.on(signal, cut);
    // Nobody reads its lines any more.
    for (const out of [process.stdout, process.stderr]) out.on("error", () => stop.abort());
  }
  // ssh is started by its name: never one of a project. A record that cannot be read ends the add in its own words.
  const linked = await loadState(io.fs, pathsFor(home).state).then((state) => state.folder?.path, () => undefined);
  const setup = { interrupted: stop.signal, env: withPath(env, cleanPath(pathOf(env), linked)), platform, home, pid, root: deps.root, options };
  const all = nodeAddIo(setup, screenOf(io, stop));
  const alone: AddIo = {
    ...all,
    // Its waits go on meanwhile: sudo asks for a password only at first.
    ssh: (call) => (call.terminal === true ? io.keys.lend(() => all.ssh(call), true) : all.ssh(call)),
    login: (...how) => io.keys.lend(() => all.login(...how)),
    trust: (asks) => io.keys.lend(() => all.trust(asks)),
  };
  try {
    return await run(options, alone);
  } finally {
    io.keys.close();
  }
}

/** The lines of an add on setup's screen. */
export function screenOf({ out, prompt }: Pick<Io, "out" | "prompt">, stop: AbortController): AddScreen {
  return {
    terminal: prompt.interactive,
    line(kind, text) {
      if (kind === "done") out.success(text);
      else if (kind === "note") out.warn(text);
      else if (kind === "stop") out.fail({ what: text });
      else if (kind === "step") out.step(text);
      else if (kind === "full" || kind === "almost") out.finish(kind === "full", text);
      else if (kind === "program") out.program("server", text);
      // In these marks a command stays in one piece; a link has no spaces.
      else out.info(kind === "command" && text.includes(" ") ? `\`${text}\`` : text);
    },
    wait: (words) => out.wait(words).clear,
    async ask(question, hidden = false) {
      const typed = prompt[hidden ? "secret" : "text"](question.replace(/\.$/, ""), { validate: () => null });
      return typed.catch((e: unknown) => {
        if (!(e instanceof SetupError)) throw e;
        // While the letters do not show, Ctrl-C is no signal.
        if (e.message === aborted().message) stop.abort();
        return null;
      });
    },
    raw: (text, screen) => out.raw(text, screen),
  };
}
