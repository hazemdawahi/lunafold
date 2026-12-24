import { D } from "../contract.ts";
import type { PathRule } from "./paths.ts";

/**
 * The broken rule in words, for the field where the owner typed a `name` (nameProblem) or a `path` (pathProblem):
 * "Not a valid name: it cannot contain /." A name holds no slash at all, so every rule about slashes says that.
 */
export function ruleText(rule: PathRule, what: "name" | "path"): string {
  const name = what === "name";
  const why: Record<PathRule, string> = {
    empty: "it is empty",
    leading_slash: name ? "it cannot contain /" : "it cannot start with /",
    trailing_slash: name ? "it cannot contain /" : "it cannot end with /",
    empty_segment: name ? "it cannot contain /" : "it has two / in a row",
    dot_segment: name ? ". and .. cannot be names" : ". and .. cannot be folder names",
    control_character: "it cannot contain a tab, a line break or another control character",
    backslash: name ? "it cannot contain a backslash (\\)" : "folders are separated with /, not with a backslash (\\)",
    segment_too_long: name ? `it is longer than ${D.segmentMaxBytes} bytes` : `a folder name in it is longer than ${D.segmentMaxBytes} bytes`,
    path_too_long: `it is longer than ${D.pathMaxBytes} bytes`,
    not_nfc: "it has letters in a form your hub does not take",
  };
  return `Not a valid ${what}: ${why[rule]}.`;
}
