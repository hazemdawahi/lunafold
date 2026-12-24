// `npx lunafold <command>` for the add-server test (machine/test/imagetest/addserver_test.go): setup's own main, with
// nothing stood in for. The computer is the environment that the test gives this process: its home, its PATH, on which
// the test's ssh comes first, and the way to the test's hub.
//
//   node --experimental-transform-types machine/test/serverbox/add.ts <package root> <what stands after npx lunafold>
//
// The package root is one as the release job packs it (package.json, assets/deploy/install.sh, release-digests.json).
// (setup's sources use TypeScript parameter properties, which node only runs with that flag.)
import { main } from "../../../setup/src/main.ts";

const [root, ...argv] = process.argv.slice(2);
if (root === undefined) throw new Error("usage: add.ts <package root> <arguments>");
process.exit(await main(argv, { root }));
