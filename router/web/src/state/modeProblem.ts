import { isApiError } from "../api/errors.ts";

/** What a refused change means for the person; null for any other failure. */
export function modeChangeProblem(e: unknown): string | null {
  if (isApiError(e, "invalid_request") && e.details.field === "agentModeId") {
    switch (e.details.reason) {
      case "not_offered":
        return "This session does not have this mode.";
      case "device_outdated":
        return "The machine that would run this session is too old for this mode. Update Lunafold there, then try again.";
      default:
        return "This mode cannot be picked.";
    }
  }
  if (isApiError(e, "invalid_state")) {
    switch (e.details.state) {
      case "handoff":
        return "The session is starting or moving. Pick the mode again in a moment.";
      case "paused":
        return "The session is paused. Its mode can change once it runs again.";
      case "error":
        return "The session stopped with an error. Retry it, then pick the mode.";
      default:
        return "No machine can change this session's mode now. A session open in a terminal keeps the mode it has there.";
    }
  }
  return null;
}
