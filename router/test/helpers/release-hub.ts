// A hub as `npx lunafold init` makes it without a server: a release, with the variables of the line and an https address
// in it. The hub of the tests is no release, its address is http, and it has a machine at a provider.
import { App } from "../../src/control/app.ts";
import type { Env } from "../../src/env.ts";

export const HUB = "https://hub.example";

/**
 * Each hub object that starts from now on is one, until the function that comes back is called. `then` gets each. The
 * pages of the tests go on at the address of the tests: only the line names the other one.
 */
export function asRelease(then: (app: App) => void = () => undefined): () => void {
  const { init } = App.prototype;
  App.prototype.init = async function () {
    setVars(this, { LUNAFOLD_MACHINE_PROVIDER: "none", LUNAFOLD_INSTALL_SHA256: "ab".repeat(32), LUNAFOLD_ORIGIN: HUB });
    Object.assign(this, { version: "0.2.0" });
    await init.call(this);
    then(this);
  };
  return () => void (App.prototype.init = init);
}

/** As after a deploy with these variables. */
export function setVars(app: App, vars: Partial<Env>): void {
  Object.assign(app, { env: { ...app.env, ...vars } });
}
