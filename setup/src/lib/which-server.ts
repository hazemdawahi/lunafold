// Which of the hub's servers one is: only an id says so, never that there is one alone (machine.md §6.7, D-620).

/** A server as this computer knows it: what the owner types after `ssh`, and its id in the hub. */
export interface KnownServer {
  host: string;
  deviceId: string;
}

/** `tells`: the id that the server says itself, "" for none. Else the one that this computer recorded for its address counts. */
export const whichServer = <S extends { deviceId: string }>(servers: readonly S[], of: { tells: string; recorded?: string }): S | undefined =>
  servers.find(({ deviceId }) => deviceId === (of.tells || of.recorded));

/** Each address that this computer set up or added, with the id of its server. At its own address `own` is the newest word. */
export function knownServers({ own, servers = [] }: { own?: { host?: string; deviceId?: string }; servers?: KnownServer[] }): KnownServer[] {
  const { host, deviceId } = own ?? {};
  const others = servers.filter((s) => s.host !== host);
  return host === undefined || deviceId === undefined ? others : [...others, { host, deviceId }];
}
