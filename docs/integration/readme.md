# Integration: README and brand (`readme`)

Owner of: `README.md` (repo root), `docs/brand/`, this report. Scratch:
`/private/tmp/claude-501/s/853416228596/scratchpad/integrate/readme/`. No servers, ports, containers or Docker objects
were used. Besides short node/python scripts and `go vet`, the only process started was headless Chromium (Playwright
from router/web) for the previews, closed after each render.

## Status

Phase 1 done. README.md and the brand files are written and checked (see "Checks"). Left for later phases: re-check the
commands below once wiring lands, put in the release version and the demo video when they exist, and switch the web
page's icon if the owner adopts the new mark.

## Plan (as followed)

1. Brand: an original mark (purple folder, golden crescent, small star: docs/PLAN.md "Logo") and a wordmark drawn as
   SVG paths, light and dark lockups, a square app icon; palette from router/web; PNG previews looked at before settling.
2. README.md per docs/PLAN.md "Launch" and the task list; every fact from contracts/, docs/build/, docs/research/ or
   package files.
3. Check links, anchors, named commands, scripts, CLI subcommands, setup options, wording.
4. This report.

## Files

| File | Content |
|---|---|
| `README.md` | tagline, logo (`<picture>` with the dark lockup for `prefers-color-scheme: dark`), pre-release note, demo video placeholder (HTML comment + one visible line), What it does, Setup, Three modes, What syncs, Access everywhere (web page, WebDAV, phone apps), Hosting and costs, Safety, How it works (one Mermaid flowchart), Security model, Development, Status, License |
| `docs/brand/lunafold-mark.svg` | the mark alone, 64×64, works on light and dark backgrounds (favicon, avatars) |
| `docs/brand/lunafold-logo-light.svg` | mark + wordmark for light backgrounds: "Luna" in `#1c1a24`, "fold" in `#6b4bd8` |
| `docs/brand/lunafold-logo-dark.svg` | the same for dark backgrounds: "Luna" in `#ece9f5`, "fold" in `#9d84ff` |
| `docs/brand/lunafold-app-icon.svg` | square 512×512 app icon, full-bleed `#1d1533` background (platforms apply their own mask), artwork inside the 80 % maskable safe zone (half-diagonal 202 px of 204.8) |

## Brand

- Colours are the web page's (router/web `src/styles.css`, `public/icons/icon.svg`, manifest): folder front
  `#6b4bd8` (`--accent`, the manifest's `theme_color`), back and tab `#5a3ccc`, front highlight `#7e60ee`, crescent
  `#f2c14e`, star `#fff4cf`, icon background `#1d1533`; wordmark ink `#1c1a24`/`#ece9f5` (`--fg`) and accent
  `#6b4bd8`/`#9d84ff` (`--accent` light/dark).
- Mark: a two-layer folder (darker back with tab, lighter front with a highlight band, the "fold"), a crescent built
  from two circles, and a four-point sparkle with curved sides, placed on the crescent's outer side (not in its opening,
  so it does not read as the crescent-and-star emblem). Flat colours, no gradients, filters or masks.
- Wordmark: an original geometric monoline (stroke 9, round caps, x-height 40, ascenders 60) drawn as paths, so it
  renders the same everywhere and carries no font licence.
- Previews (rendered with `render.cjs` in the scratch directory; looked at): `out/gallery.png` and `out/gallery2.png`
  (concepts; the "moon rising from the folder" variants lost the crescent at 16–32 px, so the crescent sits on the
  front), `out/final.png`, `out/brand-light.png` and `out/brand-dark.png` (README header under both colour schemes: the
  `<picture>` switch works), `out/app-icon-512.png`.
- Web page: the page still uses its own icon (`public/icons/icon.svg`, PNGs from `scripts/make-icons.mjs`) and the
  inline `Logo` in `src/ui/kit.tsx`, both close to the new mark (same colours, flat folder, crescent, star). Recommended
  switch, by router/web's owner: replace `public/icons/icon.svg` with `lunafold-app-icon.svg` with `rx="112"` added to
  its background `<rect>` (make-icons.mjs matches the exact string `<rect width="512" height="512" rx="112"
  fill="#1d1533"/>` to strip the background for the maskable icon), re-run `node scripts/make-icons.mjs`, and replace
  the paths in `Logo` with the five paths of `lunafold-mark.svg` (same 0 0 64 64 viewBox). Not done here (router/web is
  read-only for this agent).

## README sources

| Section | Sources |
|---|---|
| Tagline, What it does, modes, Later list, license | docs/PLAN.md; contracts/modes.md §1–§2 |
| Setup | setup/src/steps/init.ts, preflight.ts, machine-choice.ts, bucket.ts, cloudflare.ts, router-host.ts, setup/src/args.ts (`USAGE`), docs/build/C2.md, architecture.md §3.5 and §4.2, agents.md §2.1 (`claudeCodeMinVersion` 2.1.327, config.md §9), setup/package.json (`engines` ≥ 22.19.0) |
| Handoff behaviour | handoff.md §3–§6, §11; config.md §9 (`sleepFlushBudgetMs` 20000, `leaseTtlMs` 60000); state.md §8.2; agents.md §4.4–§4.5 |
| CLI commands | app/internal/runtime/cli/cli.go (`commands()`), status.go |
| What syncs / never synced | state.md §10, §12, §13.1–§13.3, §14, §15.1; agents.md §5; config.md §1 (`neverSyncOverrides`); contracts/README.md §7 |
| Transcript caveat | contracts/README.md §7 (required wording), state.md §14 (transcripts not redacted), §15.1 (`@@LF_SECRET`), stream.md §8.7 (event redaction), D-29, files-api.md §8.9 (purge) |
| Web page, open in app | contracts/README.md §6.5; files-api.md §11.2–§11.4; config.md §9 (`editorMaxBytes`); docs/build/B2.md (SHOULD items done) |
| WebDAV and phone apps | webdav.md §1, §11; auth.md §7; docs/research/webdav-mobile.md §2; setup/src/steps/router-host.ts (error 1010 advice) |
| Costs | docs/research/cloudflare.md §1.1, §1.2, §2, implication 5; docs/research/fly.md §4, §1.8; machine.md §3.3, §3.5, §1.6, §6; config.md §8–§9; docs/build/C1.md (image 1.83 GB uncompressed); modes.md §11; files-api.md §3.3 |
| Safety, security model | PLAN "Safety"; state.md §4, §8, §9, §10.4, §11, §12; architecture.md §2; auth.md §1, §4, §5, §7, §9, §10; machine.md §1.2, §3.1 |
| Development | Makefile (targets `test contracts app router web providers machine setup e2e`), docs/integration/ci.md, package.json scripts, docs/build/*.md command sections |

## Differences from the task text

- The task said transcripts can hold secrets "which Lunafold redacts by known patterns before upload". The contracts
  say otherwise: transcripts and tool results upload byte for byte (state.md §14, D-29); only the device's own secrets
  are replaced (`@@LF_SECRET:…@@`, state.md §15.1). Pattern redaction applies to the chat events sent to the router and
  web page (stream.md §8.7). The README states exactly that, with contracts/README.md §7's wording "never synced as
  files; agent transcripts can contain secrets an agent displayed".
- "Workers Paid is recommended above about 10,000 files" comes from docs/research/cloudflare.md implication 5, not
  from a contract.
- Phone apps: none is tested end to end with Lunafold (webdav.md §11, research marks them UNVERIFIED); the README says so.

## Owner decisions

1. License: nothing in PLAN, DESIGN or DECISIONS names one (PLAN only says "open source and free to self-host; an
   optional paid hosted version later"). README says "License: to be decided" plus that intent. No LICENSE file exists,
   and setup/package.json has no `license` field.
2. The first release version: README uses `npx lunafold@<version> init` and says no release is published yet; replace
   `<version>` with the exact version at release (setup/package.json is 0.1.0 today).
3. The demo video: placeholder in README.md (HTML comment plus a "coming soon" line) until the owner records it.
4. Brand: adopt the new mark, the two-tone wordmark ("Luna" ink, "fold" purple) and the app icon, and whether the web
   page switches to them (see "Brand").
5. Already open elsewhere and reflected in the README: PLAN's "never synced: logins and secrets" wording
   (DECISIONS.md open question 20), and the npm name / GitHub org / domain (open question 21, PLAN "Launch").

## Commands named in README.md (the final step must re-check)

- Setup (unpublished; check with `cd setup && npm run build && node dist/cli.js --help` instead of npx):
  `npx lunafold@<version> init`, options `--folder <path>`, `--dry-run`, `--machine fly|own|none`, `--plan free|paid`,
  `--domain <host>`, `--region <code>`, `--storage s3`, `npx lunafold@<version> --help`, `init --recover`,
  `uninstall [--purge]`.
- Mac CLI (app/internal/runtime/cli/cli.go): `lunafold mode auto|laptop|cloud`, `lunafold bring-back <sessionId>`,
  `lunafold claude`, `lunafold claude --resume <sessionId>`, `lunafold status`, `lunafold sessions`, `lunafold review`,
  `lunafold doctor`, `lunafold spaces allow-secret <space> <pattern>`. Also named, never to be run here:
  `claude setup-token`, `gh attestation verify`, `fly`.
- Development: `make test`, `make app`, `make router`, `make web`, `make providers`, `make machine`, `make setup`,
  `make contracts`, `make e2e`; `cd app && go vet ./... && go test -race ./...`;
  `cd router && npm ci && npm run typecheck && npm test`; `cd router/web && npm ci && npm run check`;
  `cd router/web && npx playwright install chromium webkit`; `cd providers && npm ci && npm test`;
  `sh machine/test/run.sh`; `cd deploy/test && go test ./...`; `cd setup && npm ci --ignore-scripts && npm test`;
  `cd contracts/ts && npm ci && npm test`.
- Facts that change with wiring and should be re-read then: README "Status" (in progress: wiring, e2e harness, CI) and
  the Development row for `e2e/` ("being built").

## Checks

- `python3 /private/tmp/claude-501/s/853416228596/scratchpad/integrate/readme/check_readme.py`: OK. It checks 20
  relative links and anchors (GitHub heading slugs), every `lunafold <subcommand>` against cli.go, every setup option
  against `USAGE` (`--resume` is `lunafold claude`'s), every `npm run`/`npm test` against its package.json, the
  Makefile `test` target, a hype-word list, and equal cell counts per table row.
- Brand files rendered from docs/brand in Chromium under light and dark colour schemes and looked at (paths above).
- `cd app && go vet ./...` (run 2026-12-17, phase 1): fails in packages other agents are changing right now
  (`internal/runtime/engine`: `Adapter.ContinuationPrompt` now takes `(ctx, string, Continuation)`; `internal/sync`:
  `Syncer.Flush` is now variadic). Not a README problem; re-check after the contract changes settle.
- Test suites were not run here: they start local servers (A3's 18300–18399, Playwright's mock on 18510, workerd), and
  this agent has no port range. The final step runs them.
- The Mermaid diagram uses only the syntax of contracts/architecture.md §2's diagram (subgraphs, quoted labels,
  `-- "label" -->`, `-. "label" .->`, `---`); it was not rendered (no local Mermaid; downloading and running one was out
  of scope).
