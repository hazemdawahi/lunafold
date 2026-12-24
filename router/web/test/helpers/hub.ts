import devicesExample from "../../../../contracts/examples/files-api/DevicesResponse.json";
import statusExample from "../../../../contracts/examples/files-api/DeploymentStatus.json";
import machineExample from "../../../../contracts/examples/files-api/MachineStatus.json";
import runningExample from "../../../../contracts/examples/stream/SessionDetail.json";
import type { DeploymentStatus, Device, MachineStatus, SessionDetail, SessionSummary } from "../../src/contract.ts";

// A hub's answers for the data layer's tests, from the contract's examples: a computer and a server, one linked folder.

export const NS = "spc_01m4ct3ve8hmpcbsmmqz5y9jyz";
export const LAPTOP = "dev_01m2h6rpe8nq3q1hhw4qwhkr9d";
export const SERVER = "dev_01m3f0e8y8fyaaajtar921sh8d";

const [laptop, server] = devicesExample.devices as unknown as [Device, Device];

export const device = (patch: Partial<Device> = {}): Device => ({ ...laptop, ...patch });
export const serverDevice = (patch: Partial<Device> = {}): Device => ({ ...server, name: "build-box", ...patch });
export const power = (patch: Partial<MachineStatus> = {}): MachineStatus => ({ ...(machineExample as unknown as MachineStatus), ...patch });

export function status(patch: Partial<DeploymentStatus> = {}): DeploymentStatus {
  return { ...(statusExample as unknown as DeploymentStatus), devices: [device(), serverDevice()], machine: power(), warnings: [], guards: [], ...patch };
}

/** An idle session of the server, with nothing open. */
export function session(patch: Partial<SessionDetail> = {}): SessionDetail {
  return { ...(runningExample as unknown as SessionDetail), state: "idle", pendingInputs: 0, permissions: [], elicitations: [], queue: [], queueLength: 0, currentTurn: null, lease: null, ...patch };
}

export const byId = (...list: SessionSummary[]): Record<string, SessionSummary> => Object.fromEntries(list.map((s) => [s.sessionId, s]));
