// @vitest-environment happy-dom
import { flushSync } from "react-dom";
import { afterEach, describe, expect, it } from "vitest";
import running from "../../../contracts/examples/files-api/MachineStatus.json";
import notConfigured from "../../../contracts/examples/files-api/MachineStatus.not-configured.json";
import statusExample from "../../../contracts/examples/files-api/DeploymentStatus.json";
import type { AgentAuthStatus, DeploymentStatus, Device, MachineStatus, Project } from "../src/contract.ts";
import { app } from "../src/state/app.ts";
import { SERVER_ID, useMachines } from "../src/state/machines.ts";
import { useProjects } from "../src/state/projects.ts";
import { Machines } from "../src/ui/dashboard/Machines.tsx";
import { MachinePage } from "../src/ui/machines/MachinePage.tsx";
import { MachinesScreen } from "../src/ui/machines/MachinesScreen.tsx";
import { OurMachinePage, OurMachinesScreen } from "../src/ui/machines/OurMachines.tsx";
import { awake, device, SERVER, serverDevice } from "./helpers/hub.ts";
import { render } from "./helpers/render.ts";

// A server's page (files-api.md §13): a server the hub counts as not set up gets a hint that names the command on the
// computer that fixes it (`npx lunafold init --recover`: a plain re-run of setup leaves a server it set up alone). Without
// a server there is no row for one, and one line that says what that means.

let root: HTMLElement | null = null;
afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  app.set({ status: null, sessionsLoaded: false });
});

function show(node: React.ReactNode, m: MachineStatus, devices: DeploymentStatus["devices"] = []): HTMLElement {
  if (root) render(null, root);
  root?.remove();
  // Both halves of the hub's answer: its status, and its sessions, of which there are none.
  app.set({ status: { ...(statusExample as unknown as DeploymentStatus), awake, devices, machine: m, warnings: [] }, sessionsLoaded: true });
  root = document.createElement("div");
  document.body.appendChild(root);
  render(node, root);
  return root;
}

/** The page of a server that has no device of its own yet. */
const page = (m: MachineStatus) => show(<OurMachinePage id={SERVER_ID} />, m);

describe("a server's page", () => {
  it("sends the owner of a server without a device to `npx lunafold init --recover`, and says what recovery costs", () => {
    const cost = "Every other machine, browser and app password is then signed out.";
    const fly = page({ ...(notConfigured as MachineStatus), provider: "fly" });
    expect(fly.querySelector("code")?.textContent).toBe("npx lunafold init --recover");
    expect(fly.textContent).toContain("Not set up");
    expect(fly.textContent).toContain(
      `This server cannot connect: it has no key. Run npx lunafold init --recover on your computer to give it one. ${cost}`,
    );
    // Nothing starts on a server that cannot connect.
    expect(fly.textContent).not.toContain("New sessions start here");
    const own = page({ ...(notConfigured as MachineStatus), provider: "own" });
    // The state over it, and once the reason.
    expect(own.querySelector('[data-slot="machine-now"]')?.textContent).toBe("Not set up");
    expect(own.querySelector("code")?.textContent).toBe("npx lunafold init --recover");
    expect(own.textContent).toContain(
      "Your server has not connected yet. Run the command that setup printed on it. When its code is used or too old, run " +
        `npx lunafold init --recover on your computer for a new one. ${cost}`,
    );
  });

  it("shows the controls instead of a hint for a running server", () => {
    const el = page(running as MachineStatus);
    expect(el.querySelector("code")).toBeNull();
    expect(el.querySelector('[data-slot="machine-help"]')).toBeNull();
    // Its power, and nothing of the size that the hub still says it has: a server has no device here to rename or remove.
    expect([...el.querySelectorAll("button")].map((b) => b.textContent)).toEqual(["Stop"]);
  });

  it("says why a server did not start in words, not in the provider's own", () => {
    const failed = { ...(running as MachineStatus), state: "failed", startedAt: null, lastError: { code: "machine_insufficient_capacity", message: "no capacity for this size in iad", retryable: true } } as MachineStatus;
    const el = page(failed);
    const head = el.querySelector('[data-slot="machine-card"]')!;
    expect(head.textContent).toContain("Did not start");
    expect(head.textContent).toContain("Its provider has no room for it right now.");
    expect(el.textContent).not.toContain("no capacity");
    expect([...head.querySelectorAll("button")].map((b) => b.textContent)).toEqual(["Start"]);
  });

  it("says how an agent that is not signed in gets in", () => {
    const agents = (at: Device) => show(<OurMachinePage id={at.deviceId} />, running as MachineStatus, [at]).querySelector('[data-slot="machine-agents"]')!;
    const out: AgentAuthStatus = { agent: "claude", kind: "none", method: null, ok: false, cliVersion: null, adapterVersion: null, credentialSetAt: null, loginExpiresAt: null, warnings: [], checkedAt: 1 };
    const server = agents(serverDevice({ agents: [out, { ...out, agent: "codex" }] }));
    expect([...server.querySelectorAll('[data-slot="agent"] > :last-child')].map((x) => x.textContent)).toEqual([
      "Not signed in. On your computer, run lunafold agent login claude --on user@server.",
      "Not signed in. Sign in to Codex there.",
    ]);
    // A line brought it in: it may have no SSH, and its own console can do it.
    expect(agents(serverDevice({ agents: [out], addedVia: "line" })).textContent).toContain("Not signed in. On the server, run docker exec -it lunafold-machine lunafold agent login claude.");
    expect(agents(serverDevice({ agents: [out], addedVia: "ssh" })).textContent).toContain("Not signed in. On your computer, run lunafold agent login claude --on user@server.");
    expect(agents(device({ agents: [out] })).textContent).toContain("Not signed in. Run claude there and sign in.");
    expect(agents(serverDevice({ agents: [{ ...out, warnings: ["agent_auth_failed"] }] })).textContent).toContain("Its sign-in was refused. On your computer, run lunafold agent login");
    expect(agents(serverDevice({ agents: [{ ...out, ok: true, kind: "subscription" }] })).textContent).toMatch(/Signed in with your Claude plan\.$/);
  });

  it("names the computer that added a server, also once that one is gone", () => {
    const facts = (server: Device, more: Device[] = []) => show(<OurMachinePage id={server.deviceId} />, running as MachineStatus, [...more, server]).querySelector('[data-slot="facts"]')!.textContent;
    const mac = device();
    expect(facts(serverDevice(), [mac])).not.toContain("Added by");
    expect(facts(serverDevice({ addedBy: mac.deviceId }), [mac])).toContain(`Added by${mac.name}`);
    expect(facts(serverDevice({ addedBy: mac.deviceId }))).toContain("Added byA computer that is gone");
  });

  it("an address of a machine that is gone says so, with the way to the others", () => {
    const el = show(<OurMachinePage id="dev_gone" />, running as MachineStatus);
    expect(el.textContent).toContain("This machine is gone.");
    expect([...el.querySelectorAll("a")].map((a) => a.getAttribute("href"))).toContain("#/machines");
  });
});

describe("before the hub has named its sessions", () => {
  it("no machine is called ready: the list and a machine's page wait for both halves of its answer", () => {
    const devices = (statusExample as unknown as DeploymentStatus).devices;
    for (const node of [<OurMachinesScreen />, <OurMachinePage id={devices[0]!.deviceId} />]) {
      const el = show(node, running as MachineStatus, devices);
      expect(el.textContent).toContain("Ready");
      flushSync(() => app.set({ sessionsLoaded: false }));
      expect(el.textContent).not.toContain("Ready");
      expect(el.querySelector('[aria-busy="true"]')).not.toBeNull();
    }
  });
});

describe("a server without a project", () => {
  const [dev] = (statusExample as unknown as DeploymentStatus).spaces;
  const spaces = [dev!, { ...dev!, spaceId: "spc_2" }];
  /** A project that no server has, in the list of this linked folder. */
  const listOf = (spaceId: string) => ({ [spaceId]: [{ projectId: `prj_${spaceId}`, spaceId, root: "shop", kind: "repository", name: "shop", state: "present", lastActivityAt: 1, servers: [] } as unknown as Project] });
  const First = () => <Machines machines={useMachines()} projects={useProjects()} loading={false} />;
  afterEach(() => app.set({ ourSessions: true, stale: false, projects: {} }));

  it("says so in its three places once the list of every linked folder is here, and never over the copy of last time", () => {
    const box = serverDevice({ presence: "online", lastSeenAt: 1, fileSync: { reportedAt: 1, state: "in_sync", up: 0, down: 0 } });
    const said = (patch: Partial<ReturnType<typeof app.get>>) => {
      app.set({ ourSessions: false, stale: false, projectsCame: true, projects: { ...listOf(dev!.spaceId), ...listOf("spc_2") }, ...patch });
      return [<First />, <MachinesScreen />, <MachinePage id={SERVER} />].map((node) => {
        const el = show(node, running as MachineStatus, [box]);
        flushSync(() => app.set((s) => ({ status: { ...s.status!, spaces } })));
        return el.textContent!.includes("No projects yet. One comes with its first job.");
      });
    };
    expect(said({})).toEqual([true, true, true]);
    // The second list may name it, also where the hub has sent all that it could.
    expect(said({ projects: listOf(dev!.spaceId) })).toEqual([false, false, false]);
    expect(said({ stale: true })).toEqual([false, false, false]);
    // The page with sessions of our own is as it was.
    expect(said({ ourSessions: true })).toEqual([false, false, false]);
  });
});

describe("the list of machines", () => {
  it("tells a deployment set up without a server that it has none, and names no command", () => {
    const el = show(<OurMachinesScreen />, notConfigured as MachineStatus, (statusExample as unknown as DeploymentStatus).devices);
    expect(el.querySelector('[data-slot="no-server"]')?.textContent).toBe("No server is set up. Sessions wait while your computer sleeps.");
    expect([...el.querySelectorAll('[data-slot="machine-row"] section')].map((r) => r.getAttribute("aria-label"))).toEqual(["Studio MacBook"]);
    expect(el.querySelector('[data-slot="limits-row"]')).toBeNull();
    expect(el.querySelector("code")).toBeNull();
  });

  it("with no machine at all says so once, and what brings one here", () => {
    const el = show(<OurMachinesScreen />, notConfigured as MachineStatus);
    const empty = el.querySelector('[data-slot="empty-state"]')!;
    expect(empty.textContent).toContain("No computer is connected.");
    expect(empty.textContent).toContain("Start Lunafold on the computer where your folders are");
    expect(el.querySelector('[data-slot="machine-row"], [data-slot="no-server"]')).toBeNull();
    // The hub is there all the same.
    expect(el.querySelector('[data-slot="hub-row"]')?.textContent).toContain("Your hub");
  });
});
