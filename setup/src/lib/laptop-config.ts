// `~/.lunafold/config.json` (config.md §1). Setup owns the required fields and keeps everything else (hooks,
// overrides, logLevel, remoteSessionModes, neverSyncOverrides, unknown fields) as it finds it.
import { DEFAULTS, type LocalSpace, type Plan } from "../contract.ts";

export const ACP_ADAPTER = `@agentclientprotocol/claude-agent-acp@${DEFAULTS.claudeAgentAcpVersion}`;

export interface ConfigFields {
  routerUrl: string;
  deploymentId: string;
  deviceId: string;
  deviceName: string;
  space: LocalSpace;
  plan: Plan;
  /** CLAUDE_CONFIG_DIR when the owner sets it. */
  claudeConfigDir: string | null;
}

const obj = (v: unknown): Record<string, unknown> =>
  typeof v === "object" && v !== null && !Array.isArray(v) ? { ...(v as Record<string, unknown>) } : {};

export function mergeLaptopConfig(existing: unknown, f: ConfigFields): Record<string, unknown> {
  const prev = obj(existing);
  const sameDeployment = prev.deploymentId === f.deploymentId;
  const prevSpaces = sameDeployment && Array.isArray(prev.spaces) ? prev.spaces.map(obj) : [];
  const mine = prevSpaces.find((s) => s.spaceId === f.space.spaceId);
  const space: Record<string, unknown> = { ...(mine ?? {}), spaceId: f.space.spaceId, path: f.space.path, name: f.space.name };
  const spaces = mine === undefined ? [space, ...prevSpaces] : prevSpaces.map((s) => (s === mine ? space : s));

  const agents = obj(prev.agents);
  const claude = obj(agents.claude);
  claude.enabled = typeof claude.enabled === "boolean" ? claude.enabled : true;
  claude.acpAdapter = ACP_ADAPTER;
  if (f.claudeConfigDir !== null) claude.configDir = f.claudeConfigDir;
  agents.claude = claude;

  return {
    ...prev,
    version: 1,
    routerUrl: f.routerUrl,
    deploymentId: f.deploymentId,
    deviceId: f.deviceId,
    deviceName: f.deviceName,
    spaces,
    agents,
    plan: f.plan,
  };
}
