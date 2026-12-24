import { createServer, type ViteDevServer } from "vite";
import { standIns } from "../../demo/vite.config.ts";

// The demo's files as its build makes them, stand-ins and all, but in Node: each `load` is a page that has just opened.

let server: ViteDevServer | undefined;

export async function load<T>(file: string): Promise<T> {
  server ??= await createServer({
    configFile: false,
    root: `${import.meta.dirname}/../..`,
    plugins: [standIns()],
    // No package and no part of Node is taken as it is before the stand-ins are asked.
    ssr: { noExternal: true },
    environments: { ssr: { resolve: { builtins: [] } } },
    server: { middlewareMode: true, watch: null, hmr: false, ws: false },
    optimizeDeps: { noDiscovery: true },
    appType: "custom",
    logLevel: "error",
  });
  return (await server.ssrLoadModule(file)) as T;
}

/** The next `load` starts from nothing. */
export const forget = (): void => server?.moduleGraph.invalidateAll();
export const stop = async (): Promise<void> => {
  await server?.close();
  server = undefined;
};
