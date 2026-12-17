import type { Space } from "../contract.ts";

// Path tokens in event strings are shown as agents.md §3.3 says: `@@LF_SPACE:<id>@@` → the space name,
// `@@LF_HOME@@` → `~`, `@@LF_CLAUDE_CONFIG@@` → `~/.claude`, `@@LF_TMP@@` → `$TMPDIR`, `@@LF_ESC@@` → `@@LF_`.
// Unknown tokens (including `@@LF_SECRET:…@@`) stay as they are.

const TOKEN = /@@LF_(ESC|HOME|CLAUDE_CONFIG|TMP|SPACE:(spc_[0-9a-z]{26}))@@/g;

export function displayTokens(s: string, spaces: Pick<Space, "spaceId" | "name">[] = []): string {
  if (!s.includes("@@LF_")) return s;
  return s.replace(TOKEN, (whole, kind: string, spaceId: string | undefined) => {
    switch (kind) {
      case "ESC":
        return "@@LF_";
      case "HOME":
        return "~";
      case "CLAUDE_CONFIG":
        return "~/.claude";
      case "TMP":
        return "$TMPDIR";
      default: {
        const space = spaces.find((x) => x.spaceId === spaceId);
        return space ? space.name : whole;
      }
    }
  });
}
