// The command as a program of its own, for terminal.test.ts.
import { main } from "../../src/main.ts";

process.exit(await main(process.argv.slice(2)));
