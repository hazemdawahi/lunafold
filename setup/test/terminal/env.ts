// What decides about the look besides the window: the environment, as most terminals have it.
import { vi } from "vitest";

const USUAL = {
  TERM: "xterm-256color",
  LANG: "en_US.UTF-8",
  LC_ALL: undefined,
  LC_CTYPE: undefined,
  NO_COLOR: undefined,
  COLORFGBG: undefined,
};

export function terminalEnv(other: { [name in keyof typeof USUAL]?: string } = {}): void {
  for (const [name, value] of Object.entries({ ...USUAL, ...other })) vi.stubEnv(name, value);
}
