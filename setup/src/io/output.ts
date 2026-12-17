import type { Output } from "./types.ts";

export function consoleOutput(stdout: NodeJS.WriteStream, stderr: NodeJS.WriteStream): Output {
  const color = stdout.isTTY === true && process.env.NO_COLOR === undefined;
  const paint = (code: string, s: string) => (color ? `\u001b[${code}m${s}\u001b[0m` : s);
  return {
    step: (title) => void stdout.write(`\n${paint("1", `==> ${title}`)}\n`),
    info: (m) => void stdout.write(`    ${m.replace(/\n/g, "\n    ")}\n`),
    warn: (m) => void stderr.write(`${paint("33", "!")} ${m.replace(/\n/g, "\n  ")}\n`),
    success: (m) => void stdout.write(`${paint("32", "✓")} ${m}\n`),
    block: (t) => void stdout.write(`${t}\n`),
  };
}
