#!/usr/bin/env node
// The first file of the package, and a file of its own in dist/: a Node that is too old for the rest of setup can still
// read it. So it loads nothing before it knows the version, stays at ES2018 (`npm run build`) and prints ASCII.
const [major = 0, minor = 0] = process.versions.node.split(".").map(Number);

// `engines` in package.json names the same version (node-version.test.ts).
if (major > 22 || (major === 22 && minor >= 19)) {
  import("./main.js")
    .then(({ main }) => main(process.argv.slice(2)))
    .then(
      (code) => process.exit(code),
      (e: unknown) => {
        process.stderr.write(`${e instanceof Error ? (e.stack ?? e.message) : String(e)}\n`);
        process.exit(1);
      },
    );
} else {
  process.exitCode = 1;
  process.stderr.write(`  x Node ${major}.${minor} is too old for Lunafold.
    Why: setup needs Node 22.19 or later.
    Fix: on a Mac, run brew install node. Elsewhere, get it from
    nodejs.org. Then run the same command again.
  Nothing was created or changed.
`);
}
