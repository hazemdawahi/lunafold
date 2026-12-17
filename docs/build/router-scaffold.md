# router-scaffold: build report

Status: done. The router package is set up so B1 (`router/` except `src/webdav/` and `web/`) and B3 (`router/src/webdav/`)
can both start in it. B2's `router/web/` is its own package and is left alone (it already exists, with build output in
`router/web/dist/`).

## Checklist (the job's "Create" list)

| Item | Status | Files and tests |
|---|---|---|
| `router/package.json`: private, `type: module`, exact versions, `npm install` | done and tested | `router/package.json`, `router/package-lock.json` (148 packages) |
| `router/tsconfig.json`: strict, `web/` excluded | done and tested (`npm run typecheck`, exit 0) | `router/tsconfig.json` |
| `router/wrangler.json` for development, from config.md §4 (local values, `main` = TypeScript entry, assets = B2's build output, `wrangler dev` works without it) | done and tested (wrangler dev on 18400/18401) | `router/wrangler.json`, `router/scripts/dev.mjs` |
| vitest config with the plugin and the DO and R2 bindings; tests in `test/` and `src/webdav/` run; `web/` excluded | done and tested | `router/vitest.config.ts` |
| `router/src/index.ts`: minimal Worker and DO class `Control` | done and tested | `router/src/index.ts`, `router/src/env.ts` |
| `router/src/webdav/index.ts`: placeholder WebDAV entry point returning 501 | done and tested | `router/src/webdav/index.ts`, `router/src/webdav/placeholder.test.ts` |
| Smoke test under the plugin touching the DO (SQLite) and R2 | done, passing | `router/test/smoke.test.ts` |
| `wrangler dev` on 127.0.0.1:18400 with `--inspector-port 18401`, then stopped | done | see "Commands and results" |
| `contracts/ts` imported by relative path, working in tests, wrangler's build and tsc | done and tested | `src/index.ts` (runtime import of `FilesError`), both tests, `tsc` |

## Dependencies (all exact; `engines.node` `>=22.19.0` because of wrangler)

| Package | Version | Kind | Why this version |
|---|---|---|---|
| `wrangler` | 4.175.0 | dev | npm `latest` (2026-12-16), research cloudflare.md §5; brings workerd 1.20261210.1, miniflare 5.20261210.1, esbuild 0.28.2 |
| `@cloudflare/vitest-plugin` | 1.12.1 | dev | npm `latest`; peer `vitest ^4.1.0 \|\| ^5.0.0`; uses the same miniflare 5.20261210.1 as wrangler (research §6; `@cloudflare/vitest-pool-workers` is deprecated) |
| `vitest` | 5.1.2 | dev | same as `contracts/ts` (D-75), inside the plugin's peer range |
| `typescript` | 7.0.2 | dev | same as `contracts/ts` (D-75) |
| `@cloudflare/workers-types` | 5.20261210.1 | dev | the exact version wrangler 4.175.0 depends on; runtime types of workerd 1.20261210.1 = compatibility date 2026-12-10 |
| `@simplewebauthn/server` | 14.2.1 | runtime | auth.md §2 |
| `saxes` | 6.0.0 | runtime | webdav.md §3 ("saxes or sax ≥ 1.8.1"), research webdav-mobile.md §4 (`xmlns: true`); ships its own types |
| `aws4fetch` | 1.0.20 | runtime | config.md §4 (`LUNAFOLD_STORAGE=s3`), research cloudflare.md §2 |

Not added: Hono (D-8, "no Hono 5"); `@types/node` (see "Surprises" for `node:zlib`). `npm install` warns that the
transitive `node-domexception@1.0.0` (wrangler → `cloudflare` 5.2.0 → `formdata-node`) is deprecated; harmless.

## Commands and results (run 2026-12-17 in `router/`)

| Command | Result |
|---|---|
| `npm install` (or `npm ci` from the lockfile) | 148 packages |
| `npm test` (= `vitest run`) | 2 files, 5 tests passed, about 0.4 s |
| `npm run test:webdav` (= `vitest run src/webdav`) | 1 file, 1 test passed |
| `npx vitest run test/smoke.test.ts` | only the smoke test; any file or directory filter works the same way |
| `npm run typecheck` (= `tsc -p tsconfig.json`) | exit 0; checks `src/`, `test/` and the imported `contracts/ts/src/index.ts` and `files-service.ts` |
| `npm run dev -- --port 18400 --inspector-port 18401 --persist-to <dir> --show-interactive-dev-session=false` | `Ready on http://127.0.0.1:18400`; workerd listened on 127.0.0.1:18400 and :18401; `GET /v1/health` → 200 `{"ok":true}`; `GET /v1/nope` → 404 `{"error":{"code":"not_found","message":"not_found","retryable":false}}`; `PROPFIND /dav/` reached the Worker (404 from the scaffold); SIGTERM to the script stopped wrangler and workerd, both ports free afterwards |

Each builder passes its own `--port`, `--inspector-port` and `--persist-to` (wrangler.json only sets `dev.ip`
`127.0.0.1`). Optional quieting: `WRANGLER_HIDE_BANNER=true`, `WRANGLER_SEND_METRICS=false`, `WRANGLER_LOG_PATH=<dir>`.

## Files

- `router/package.json`: scripts `dev` (`node scripts/dev.mjs`), `test`, `test:webdav`, `typecheck`.
- `router/tsconfig.json`: `strict`, `noEmit`, `moduleResolution: bundler`, `allowImportingTsExtensions`,
  `verbatimModuleSyntax`, `isolatedModules`, `noUncheckedIndexedAccess`, `noImplicitOverride`,
  `noFallthroughCasesInSwitch` (the `contracts/ts` flags, so its sources check cleanly here), `lib: esnext`,
  `types: ["@cloudflare/workers-types", "@cloudflare/vitest-plugin/types"]`; `include: src, test`;
  `exclude: web, node_modules, .wrangler, dist`.
- `router/wrangler.json`: config.md §4 template with: `main: "src/index.ts"` and bundling (instead of `worker.js` +
  `no_bundle`), no `account_id`, bucket name `lunafold-dev` (local only), `assets.directory: "./web/dist"` (B2's Vite
  `outDir`), vars `LUNAFOLD_PLAN=paid`, `LUNAFOLD_ORIGIN=http://localhost:8787`, `LUNAFOLD_RP_ID=localhost`,
  `LUNAFOLD_STORAGE=r2`, `LUNAFOLD_MACHINE_PROVIDER=none`, `secrets.required: ["LUNAFOLD_BOOTSTRAP_SHA256"]`, the Paid
  `limits`, `observability` with invocation logs off, `dev.ip: "127.0.0.1"`, and `$schema` for editors. Bindings exactly as
  config.md §4: `CONTROL` (class `Control`, migration `v1` `new_sqlite_classes`), `BUCKET`, `ASSETS`;
  `run_worker_first: ["/v1/*", "/dav", "/dav/*", "/share-target"]`, `not_found_handling: single-page-application`.
- `router/scripts/dev.mjs`: runs `wrangler dev --config wrangler.json <args>`; while `web/dist` does not exist it adds
  `--assets router/.wrangler/empty-assets` (created on demand, gitignored). Wrangler keeps the config's binding,
  `run_worker_first` and `not_found_handling` with `--assets` (wrangler-dist/cli.js `validateAssetsOptions`,
  `resolveAssetOptions`). Forwards SIGINT/SIGTERM/SIGHUP to wrangler.
- `router/vitest.config.ts`: `cloudflareTest({ wrangler: { configPath: "./wrangler.json" } })`; include
  `test/**/*.test.ts` and `src/**/*.test.ts` (so B1 may also colocate tests); exclude vitest's defaults plus `web/**`;
  sets `process.env.LUNAFOLD_BOOTSTRAP_SHA256` to 64 zeros (fake) because the plugin reads required secrets from the
  environment.
- `router/src/env.ts`: `Env` with every config.md §4 name (`BUCKET` optional: only with `LUNAFOLD_STORAGE=r2`), plus the
  `Cloudflare.Env` and `Cloudflare.GlobalProps` augmentation that types `env` and `exports` from `cloudflare:workers`.
- `router/src/index.ts`: `export class Control extends DurableObject<Env> {}`; default export `{ fetch }` answering
  `GET /v1/health` with `{ok: true}` and everything else with the files-api.md §3 `not_found` error body built by
  `FilesError` from `contracts/ts` (a runtime import, so the wrangler bundle provably includes `contracts/ts`).
- `router/test/smoke.test.ts`: `Control` via `env.CONTROL.getByName("control")` + `runInDurableObject` (creates a table,
  inserts, selects through `ctx.storage.sql`); R2 create-only put with `sha256` and `onlyIf: If-None-Match *` (second
  put returns `null`; a wrong `sha256` rejects), then get; `exports.default.fetch` for the health and 404 bodies;
  vars and the fake secret visible in `env`.
- `router/src/webdav/placeholder.test.ts`: builds a `WebDavContext` around `InMemoryFilesService` and expects 501;
  B3 replaces it.

## Entry points and signatures

`router/src/webdav/index.ts` (B3 implements, B1 calls):

```ts
export type AppPasswordPrincipal = Extract<FilesPrincipal, { kind: "app_password" }>;

export interface AppPasswordAuth {
  // hash: SHA-256 hex of the normalized password (auth.md §1), null when it does not normalize (still a failure).
  // Valid → principal. Invalid → counts a failure for clientIp and resolves null, or rejects with
  // FilesError("rate_limited", …, { retryAfterMs }) above appPasswordFailuresMax (auth.md §10).
  verify(hash: string | null, clientIp: string | null): Promise<AppPasswordPrincipal | null>;
  // SEC-23: revoke an app password sent over plain http and raise status warning app_password_exposed.
  revokeExposed(id: AppPasswordId): Promise<void>;
}

export interface WebDavContext {
  files: FilesService;              // caps through files.caps() (config.md §4: B3 never reads env)
  appPasswords: AppPasswordAuth;
  settings(): Promise<Settings>;    // on demand, e.g. webdavLockTimeoutDefaultS
  origin: string;                   // LUNAFOLD_ORIGIN (auth.md §8 Origin check, webdav.md §7.2 Destination)
  now(): TimestampMs;
}

export async function handleWebDav(request: Request, ctx: WebDavContext): Promise<Response>;
```

How B1 mounts it, first thing in the Worker's `fetch` (D-8, config.md §4):

```ts
const { pathname } = new URL(request.url);
if (pathname === "/dav" || pathname.startsWith("/dav/")) {
  return handleWebDav(request, {
    files,                 // B1's FilesService over Control and the bucket
    appPasswords,          // B1's lookup by hash, failure counters, revocation
    settings: () => /* Settings from Control */,
    origin: env.LUNAFOLD_ORIGIN,
    now: () => Date.now(),
  });
}
```

`router/src/index.ts`: `export class Control extends DurableObject<Env>`; `export default { fetch(request: Request):
Promise<Response> } satisfies ExportedHandler<Env>`; `export type { Env }`. `router/src/env.ts`: `export interface Env`.

## How `contracts/ts` is imported

By relative path with the `.ts` extension, types and values alike:
`import { FilesError } from "../../contracts/ts/src/files-service.ts"` (from `src/`),
`"../../../contracts/ts/src/…"` from `src/webdav/`, `"../../contracts/ts/src/…"` from `test/`. Works in vitest (no
`server.fs.allow` change needed), in wrangler's esbuild bundle (seen under `wrangler dev`) and in `tsc` (needs
`allowImportingTsExtensions` + `noEmit`, which the router tsconfig has). `contracts/ts/src` imports no packages, so the
router needs none of `contracts/ts/node_modules`.

## Surprises

- Wrangler refuses a missing `assets.directory` ("The directory specified by the "assets.directory" field … does not
  exist") and stops; hence `scripts/dev.mjs`. The vitest plugin does not check the directory (miniflare options are
  built with `validateDirectoryExistence: false`) and `exports.default.fetch` does not serve assets anyway.
- A missing required secret is only a warning, in both `wrangler dev` and the plugin; wrangler dev takes secrets from
  the process environment ("Using secrets defined in process.env") or `.dev.vars`. To bootstrap a dev router, export
  `LUNAFOLD_BOOTSTRAP_SHA256=<sha256 hex of a fake lfb_ token>` before `npm run dev`. No `.dev.vars` is committed
  (`.gitignore` does not list it).
- `node:zlib` `crc32` exists in workerd 1.20261210.1 with `nodejs_compat` under the plugin: a throwaway test (removed)
  got `crc32("hello") = 0x3610a686`. This answers the first half of DECISIONS open question 27 locally; the Free-plan
  CPU half is still open. There are no Node types in this package: B3's `import … from "node:zlib"` needs either
  `@types/node` (B1 owns package.json) or a one-function `declare module "node:zlib"` in `src/webdav/`.
- `PROPFIND` reaches the Worker under `wrangler dev` (logged `PROPFIND /dav/ 404`).
- Wrangler 4.175.0 prints a banner recommending the new `cf` CLI and an "AI agent detected" notice listing local
  explorer routes under `/cdn-cgi/local/explorer/api`; neither matters (research cloudflare.md says not to use `cf`).

## Contract issues

1. WebDAV authentication: the job brief says the handler gets "the authenticated app-password principal", but auth.md
   §7 says "B3 computes the hash and asks B1", and webdav.md §1/§3 put the unauthenticated OPTIONS, the 401 challenge,
   the `http:` 403 and the `app_password_exposed` revocation in B3. Chosen: the context carries B1's lookup
   (`appPasswords.verify`, `appPasswords.revokeExposed`), and B3 gets the principal from it.
2. `appPasswordCacheTtlMs`: config.md §9 says B3 uses it; auth.md §7 says B1 may cache (hash → principal). Left to
   B1 inside `verify`; B3 should not add a second cache. Integration to confirm.
3. Settings: webdav.md needs only `webdavLockTimeoutDefaultS` from settings; the context passes the whole `Settings`
   through an async getter so a request that does not LOCK costs no DO call.
4. Dev config deviates from the deploy template on purpose: `main` is the TypeScript entry with bundling (template:
   prebuilt `worker.js`, `no_bundle: true`), and `assets.directory` is `./web/dist` (the template's `./web` is the npm
   package layout).

## Notes for the integration step

- Makefile `router:` target can become `cd router && { test -d node_modules || $(NPM) ci; } && $(NPM) run typecheck &&
  $(NPM) test` (the Makefile is not mine to change).
- The deploy bundle (`worker.js` for `no_bundle: true`) is not built here: `wrangler deploy --dry-run --outdir dist` would
  do it, but this job may not run any `wrangler deploy` command. C2 or the integration step owns that build.
- For E2E or a browser on the dev router, override the origin vars: `npm run dev -- --port <p> --var
  LUNAFOLD_ORIGIN:http://localhost:<p> --var LUNAFOLD_RP_ID:localhost` (WebAuthn accepts `localhost`, not `127.0.0.1`).
- Ports used here: 18400 (HTTP) and 18401 (inspector), both stopped. Dev state went to the scratch directory, not
  `router/.wrangler/state`.

## Open questions

- HTTPS-only `/dav` (webdav.md §1) vs. litmus against `wrangler dev`, which serves `http:`: B3 may need `wrangler dev
  --local-protocol https` plus litmus `--insecure`. Whether `request.url` then reads `https:` was not checked.
- B3's litmus harness needs a Worker that wires `handleWebDav` to `InMemoryFilesService` before B1's FilesService
  exists; it can live under `src/webdav/` with its own wrangler config (B3's call).
