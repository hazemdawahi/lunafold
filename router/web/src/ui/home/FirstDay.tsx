import { type AgentKind, D, type Device } from "../../contract.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { openNewSession } from "../../state/app.ts";
import { agentName, FIRST_AGENT } from "../../state/agents.ts";
import { homeOf, type Machine } from "../../state/machines.ts";
import { useSlow, useSpaces } from "../hooks.ts";
import { Button } from "../kit.tsx";
import { MachineLines } from "./Tree.tsx";

// Home before the first session: the one next step. The first reply comes from the owner's own terminal, where his agent
// is signed in already, so it says what to type there (contracts/DECISIONS.md D-649).

/**
 * What to type on this computer to start an agent that is there: each agent's command is the hub's word for it, which a
 * test holds to the profiles. One that is signed in comes first. Null when the computer says that it has none, and ""
 * while it has said nothing about that.
 */
export function agentThere(d: Pick<Device, "agents">): AgentKind | null {
  if (d.agents.length === 0) return "";
  return (d.agents.find((a) => a.ok) ?? d.agents.find((a) => a.cliVersion !== null))?.agent ?? null;
}

/** "a", "a or b", "a, b or c". */
export const or = (names: readonly string[]): string => (names.length < 2 ? names.join() : `${names.slice(0, -1).join(", ")} or ${names.at(-1)}`);

function NextStep({ device }: { device: Device }) {
  const folder = useSpaces()[0]?.name;
  const agent = agentThere(device);
  const on = <RemoteText text={device.name} />;
  const inFolder = folder ? <RemoteText text={folder} /> : "your projects folder";
  if (agent === null) {
    return (
      <>
        On {on}, install <RemoteText text={or(device.agents.map((a) => agentName(a.agent)))} /> first. Then start it in {inFolder} and ask something. The answer shows here.
      </>
    );
  }
  return (
    <>
      On {on}, {agent ? "type " : "start your agent"}
      {agent ? <code>{agent}</code> : null} in {inFolder} and ask something. The answer shows here.
    </>
  );
}

export function FirstDay({ machines }: { machines: readonly Machine[] }) {
  const device = homeOf(machines)?.device ?? null;
  const server = machines.some((m) => m.kind === "server");
  // In the first seconds the computer's program has not said hello, and then not which agents it has: that is no computer
  // that is offline. The hub waits as long for it before setup's last line says that it did not come.
  const said = server || device === null || (device.lastSeenAt !== null && agentThere(device) !== "");
  const late = useSlow(!said, D.setupHelloWaitMs);
  const there = said || (late && device.lastSeenAt !== null);
  // Without an agent there is nothing yet that a session could start with.
  const starts = there && (server || device === null || agentThere(device) !== null);
  return (
    <>
      <div data-slot="home-first" className="relative z-[1] mt-[18px] flex flex-col items-start gap-7 pl-1 md:mt-[22px] md:pl-0">
        <p className="max-w-[min(22em,calc(100%-118px))] type-read text-pretty md:max-w-[32em] [&_code]:font-mono [&_code]:text-[0.92em] [&_code]:font-medium [&_code]:whitespace-nowrap">
          {server || device === null ? (
            <>
              Start one here, or type <code>{(device && agentThere(device)) || FIRST_AGENT}</code> in a folder on your computer.
            </>
          ) : there ? (
            <NextStep device={device} />
          ) : (
            <>
              <RemoteText text={device.name} /> {late ? "has not connected yet. The terminal there says what to do." : "is connecting. That takes a few seconds."}
            </>
          )}
        </p>
        {starts ? <Button onClick={() => openNewSession()}>New session</Button> : null}
      </div>
      {there ? (
        <div className="mt-10">
          <MachineLines machines={machines} />
        </div>
      ) : null}
    </>
  );
}
