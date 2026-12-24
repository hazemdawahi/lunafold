// An update and a Stop (machine.md §6): setup never starts or stops a server, and changes nothing on one that is off.
import type { MachineStatus } from "../contract.ts";

/** `leave`: it stops or is off, and gets this version the next time. An older hub says nothing of it: `go`, as before. */
export function serverPower(status: MachineStatus | null): "go" | "wait" | "leave" {
  switch (status?.power?.state) {
    case "stopping":
    case "off":
    case "not_started":
      return "leave";
    case "starting":
      return "wait";
    default:
      return "go";
  }
}
