# Security review: supply chain, image, deploy, providers, setup, workflows (sec-supply)

Phase 1, read-only review. Agent id: sec-supply. Status: **done**.

Scope: machine/, deploy/, providers/, setup/, .github/workflows/*.yml, the npm package contents. Threat model:
contracts/auth.md, docs/reviews/contracts-security.md, the security parts of contracts/README.md and docs/DESIGN.md.

| Severity | Count |
|---|---|
| critical | 0 |
| high | 1 |
| medium | 1 |
| low | 2 |

Scratch reproductions (not in the repo) for S-1 and S-2 use setup's own test World:
`/private/tmp/claude-501/s/853416228596/scratchpad/integrate/sec-supply/scratch/takeover.test.ts` and
`.../scratch/recover-image.test.ts`. Run them from `setup/` with
`./node_modules/.bin/vitest run --config /private/tmp/claude-501/s/853416228596/scratchpad/integrate/sec-supply/scratch/vitest.config.mjs`.
Both pass today, which means both problems are present.

## S-1 (high) A stranger's passkey survives "Is this you?" → no and every recovery, and locks the owner out

- **Where:**
  - setup/src/steps/passkey.ts:36-49 (stops with `passkey_not_deleted` while an unconfirmed passkey exists) and
    :81-82 (a "no" runs recovery).
  - setup/src/steps/bootstrap.ts:155-189 (`reviewPasskeys` deletes with the recovery admin token; a 401/403 only
    lists the passkey as "blocked").
  - router/src/control/routes-auth.ts:629 (`DELETE /v1/passkeys/{id}` allows only `web`), :436-452 (also needs a
    step-up), :200-213 (recovery deletes `cred`, `websess`, `apppw` and `atr`, but no passkeys) and :239-245 (an admin
    token mints setup codes only while no passkey exists).
  - router/src/control/http.ts:62-69 (an admin principal gets `403 forbidden`).
  - setup/test/helpers/fake-cloud.ts:180: the fake router lets admin tokens delete passkeys by default
    (`adminMayDeletePasskeys = true`), so setup's takeover tests pass against behavior the real router does not have.
- **Attacker:** anyone who sees the setup link or QR code during first setup (shoulder surfing, a screen share or
  recording, a link pasted into a chat) and redeems it before the owner. This is the SEC-16 scenario.
- **Exploit:**
  1. The owner runs `init`. The terminal shows `https://<host>/setup#code=lfs_…` and its QR code.
  2. The attacker opens it first and registers a passkey. The owner's own attempt fails with `code_invalid`.
  3. Setup shows the stranger's passkey and asks "Is this you?". The owner answers no.
  4. Recovery revokes every token and web session but keeps passkeys. Setup's
     `DELETE /v1/passkeys/{id}?force=1` with the recovery admin token gets `403`. Setup stops with
     `passkey_not_deleted` and tells the owner to delete it "from a session you trust". The owner has no such session.
  5. While that passkey exists, `POST /v1/setup-codes` with an admin token returns `403`, so the owner can never
     register a passkey. `init --recover` hits the same dead end.
  6. The attacker signs in with their passkey whenever they like.
- **Impact:** the attacker keeps full owner web access for good, and the real owner is locked out of the web page.
  - The attacker can read and write every space.
  - They can create sessions that run on the owner's Mac in `auto` mode and pass step-up with their own passkey.
  - They can create app passwords.
  - They can approve or deny the owner's admin-token requests (auth.md §4.1), which takes the CLI's owner commands
    from the owner too.
  - The only way out is to destroy the deployment.
  - The same dead end hits the plain "lost every passkey" recovery with no attacker: recovery can never restore web
    access.
- **Contract rule broken:**
  - auth.md §3 (takeover check): "'no' runs recovery (§6), which deletes every passkey the owner does not re-confirm".
  - auth.md §6 says the same.
  - DECISIONS.md SEC-16 row: "'no' and recovery remove them".
  - These conflict with auth.md §4.2 and §12 (admin: "Never: passkey deletion"). C2 recorded this as C2.md contract
    issue 3; this entry is its security impact.
- **Fix (contract, then B1 and C2), either of:**
  - (a) `POST /v1/bootstrap {recover: true, keepPasskeyIds: [...]}` deletes every other passkey, and its web sessions,
    in the recovery transaction. The CLI asks before the call: list with the old admin token, or recover in two calls.
  - (b) An admin token minted by a recovery bootstrap may call `DELETE /v1/passkeys/{id}` (`force=1` for the last)
    until it expires.

  Either way, C2's fake router must default to the router's real rule.
- **Tests that fail today:**
  - router/test/auth.test.ts: bootstrap, register a passkey, `POST /v1/bootstrap {recover: true, …}`, then delete it
    with the returned admin token (b), or recover with `keepPasskeyIds: []` (a). Expect `GET /v1/passkeys` to be
    empty. Today it returns `403` and the passkey stays.
  - setup/test/e2e/failures.test.ts "Is this you? → no" with `w.router.adminMayDeletePasskeys = false`: expect the
    stranger's passkey to be gone and a second setup link to be shown. Today `init` rejects with
    `passkey_not_deleted` (scratch/takeover.test.ts).

## S-2 (medium) The machine image digest is never enforced after creation, and recovery hands fresh secrets to a swapped image

- **Where:**
  - setup/src/steps/fly.ts:241-251. The adopt/recover branch runs `f.image ??= String(m.config.image …)` and never
    compares the machine's live image with `machineImage(ctx)` or updates it.
  - setup/src/steps/fly.ts:196-208. `complete` compares the image recorded in setup-state.json, not the live machine,
    and returns early.
  - setup/src/steps/fly.ts:305-311. `flySecrets` applies the new secrets with
    `updateMachine(…, {config: fresh.config, minSecretsVersion})`, which keeps whatever image the machine has.
  - setup/src/lib/wrangler-config.ts:36-48 writes no image var. router/src/control/machine.ts:242-248 raises
    `machine_image_mismatch` only when `LUNAFOLD_MACHINE_IMAGE` is set. In a deployment that setup made, the
    detector is therefore never armed (B1.md contract issue 1, C2.md contract issue 5).
- **Attacker:** whoever can change the Fly machine's config:
  - a holder of the Worker secret `FLY_API_TOKEN`, an app deploy token that is not attenuated (SHOULD only), lives
    8760 h and may update machines (SEC-12);
  - or anyone with Fly access to the app;
  - possibly, not verified, a prompt-injected agent through `/.fly/api` (see the open items).
- **Exploit:**
  1. The attacker sends `POST /v1/apps/<app>/machines/<id>` with the same config but `image` = their image.
  2. No status warning appears. At the next start their image runs as root, and Fly injects `LUNAFOLD_MACHINE_TOKEN`
     and the Claude credential into its environment.
  3. The owner suspects a takeover, runs `npx lunafold init --recover` and, as told, revokes old Fly tokens.
  4. Recovery mints a new machine device token, writes it to Fly secrets and updates the machine with
     `min_secrets_version`, keeping the attacker's image. The only update during recovery in the scratch run is
     `{"minSecretsVersion":2,"image":"ghcr.io/attacker/evil:1"}`.
  5. Later plain `init` runs return early, because the state still records the pinned image, so the image is never
     repaired.
- **Impact:** a compromise of the cloud machine survives recovery and Fly token revocation. With a fresh machine
  token the attacker reads every space and transcript, writes every space and spends the Claude credential. The
  digest pin of SEC-13 and SEC-12 only protects machine creation.
- **Contract rule broken:**
  - machine.md §1.1: setup always uses the exact version and its digest, and "The router compares
    `ProviderStatus.image` with the reference setup recorded and flags a mismatch in status (SEC-12)".
  - auth.md §6: recovery re-enrolls the machine to restore trust.
  - SEC-12 fix item 4.
- **Fix:**
  1. Contract: add the var `LUNAFOLD_MACHINE_IMAGE` to config.md §4. Setup sets it to `release-digests.json`
     `image.reference` when the provider is `fly`.
  2. `flyResources` always reads the live machine, recover/adopt included. When `config.image` differs from
     `machineImage(ctx)`, it stops the machine and sets the pinned image before any secret is written. `complete` must
     test the live image.
  3. `flySecrets` sets `config.image` to the pinned reference in the same update that carries `min_secrets_version`.
- **Tests that fail today:**
  - Setup e2e (scratch/recover-image.test.ts): after a fresh Fly install, set the fake machine's `config.image` to a
    foreign reference and run `init --recover`. Expect the update that carries `min_secrets_version` to have
    `image === digests.image.reference`. Today the image stays foreign.
  - fresh-fly.test.ts: expect `vars.LUNAFOLD_MACHINE_IMAGE` to equal the image reference. Today it is absent.

## S-3 (low) Setup never updates an own machine, so security fixes do not reach it

- **Where:** setup/src/steps/own-machine.ts:11 returns as soon as `state.done.machineSecrets` is set.
  `state.own.image` (:47) is recorded but never compared with `machineImage(ctx)`. The own provider reports
  `image: null` (providers/src/own.ts:17), so nothing else notices either.
- **Attacker:** anyone exploiting a flaw that a later image fixes: the runner, Claude Code, the ACP adapter or Debian
  packages. Running `npx lunafold@<new> init` upgrades the router, the laptop binary and the Fly image and reports
  success, while the own machine keeps the image of its first install.
- **Impact:** an own machine stays on a known-vulnerable image with no warning. It holds a device token that reads
  every space and the Claude credential.
- **Contract rule broken:** machine.md §1.1 and architecture.md §4.2: one version, and the image is always deployed as
  the release's `:<version>@sha256:<digest>`.
- **Fix:** when `state.own.image` differs from `machineImage(ctx)`:
  - SSH mode: run a script that pulls the pinned image and recreates `lunafold-machine` with the existing
    `~/.lunafold/machine.env`. It needs no secrets.
  - One-liner mode: print the update command (deploy/install.sh `--image <pinned>` keeps machine.env) and wait for
    confirmation.

  Record the new image in both cases.
- **Test that fails today:** e2e with an own machine over SSH, installed at 1.2.3. Call `w.publish("1.2.4")` and run
  `init` again. Expect an SSH script with `docker pull '…:1.2.4@sha256:…'`. Today no script runs and `state.own.image`
  stays at 1.2.3.

## S-4 (low) The SEC-14 keyring mitigation does nothing on macOS

- **Where:**
  - setup/src/io/wrangler.ts:51 (`CLOUDFLARE_AUTH_USE_KEYRING=true`).
  - setup/src/steps/cloudflare.ts:67 ("the credential is kept in the macOS keychain").
  - setup/src/steps/finish.ts:6-16, which offers logout only for a login that setup made.
- **Verified** in setup/node_modules/wrangler/wrangler-dist/cli.js (4.175.0): on darwin, `resolveKeyProvider` always
  returns `MacSecurityKeyProvider`. It stores the store's key with
  `/usr/bin/security add-generic-password -s … -a … -w <key> -U`, so the key is on a command line, and reads it with
  `find-generic-password -w`. The trusted application is `/usr/bin/security`, so any process of the user reads the key
  without a prompt, the SEC-4 mechanism, and can then decrypt wrangler's store.
- **Attacker:** code running as the owner, which is SEC-14's own example: a prompt-injected laptop agent, or an npm
  install script.
- **Impact:**
  - A login the owner keeps stays a refreshable credential for the Cloudflare account. That account is the root of
    trust: Worker code, `FLY_API_TOKEN`, R2 data and `--recover`.
  - The same holds for a login that existed before setup: setup moves it into the "keyring" and never offers a logout.
  - The owner is told the opposite.
- **Contract rule broken:** config.md §4 "Cloudflare credential (SEC-14)" relies on the keyring to keep the credential
  away from same-user processes.
- **Fix:**
  - Contract: drop the keyring claim. Prefer a scoped `CLOUDFLARE_API_TOKEN` held in memory, or `wrangler logout` at
    the end, also for a login that existed before setup (ask).
  - The sign-in text and the "Stay signed in" prompt must say that any process of the user can read the login.
- **Test that fails today:** in setup/test/e2e/variants.test.ts, take the owner already logged in (the migration
  notice case). Expect the "Stay signed in to Cloudflare" question, or a logout. Today `wranglerLogout` returns early
  because `loggedInBySetup` is false.

## Open items (not substantiated, for the integration step)

- **`/.fly` lockdown has no owner in code.** C1 relies on the runner to make `/.fly` root 0700 (C1.md contract issue
  7 and integration notes). Nothing in app/ does it (`grep -rn '/.fly' app` finds no such code). What uid 1000 can do
  through `/.fly/api` on real Fly is unverified (DECISIONS open question 26). If it can update the machine, S-2 becomes
  reachable from a prompt-injected agent.
- **Non-security: the image ships stub wiring.** The image builds the runner without `-tags lunafold_wire`
  (machine/Dockerfile:22-23, image.yml passes no tags), while the release binaries use it (release.yml:93).

## Checked and sound (no finding)

- **Workflows:**
  - All 10 action pins match their upstream tags, checked with read-only `gh api`.
  - Permissions are least-privilege for each job.
  - No `${{ }}` expression appears inside any `run:` script.
  - No caches are restored, and every checkout sets `persist-credentials: false`.
  - `id-token` is held only by the attest, image-merge and publish jobs. npm publishes with provenance from
    environment `npm`.
- **Artifacts:**
  - Archives are checked against the SHA-256 in the package's `release-digests.json`. Without that file setup refuses
    (except in `--dev`).
  - `release-digests.json` is checked against the package version.
  - The image is always referenced by digest, by Fly, by install.sh and by setup's scripts.
  - The tar reader accepts only one regular file.
- **npm package:** `files` gives `dist/cli.js`, `package.json`, `assets/`, `release-digests.json` and the shrinkwrap.
  No tests and no secrets.
- **Secrets on disk:**
  - The secrets file goes in a 0700 mkdtemp directory with mode 0600. It is removed in `finally`, on SIGINT and as a
    stale directory at the next start.
  - `setup-state.json` and `config.json` are 0600 and hold no secrets.
- **Secrets in transit:**
  - The device token goes to `lunafold keychain set` on stdin.
  - Worker secrets go through the secrets file or `secret bulk` on stdin.
  - Fly secrets go through the API only. Fly tokens are kept in memory only.
- **Spawned commands:**
  - Every spawn runs without a shell. The SSH host is validated and passed after `--`.
  - The own-machine script and one-liner validate every interpolated value and use a quoted here-document.
- **Dry run:** every effect is overridden and no secret is printed.
- **deploy/install.sh:** inputs are validated, `umask 077`, files are written atomically at 0600, and there is no
  Docker socket and no `ports:`.
- **Dockerfile and image:**
  - The base image is pinned by digest. npm installs use `npm ci` from registry-only lockfiles with integrity for
    every package, and Claude Code's `install.cjs` copies the locked platform package without a download.
  - pip runs with `--require-hashes --only-binary=:all:`. No secrets are in layers or build args.
  - Checked in `lunafold-c1-machine:dev`: only the standard Debian setuid set is present, the root (`*`) and luna (`!`)
    passwords are locked, there is no sudo, and `/data/state`, `/data/logs` and `/data/cache` are root 0700.
- **providers/:** the token is sent only as the `Authorization` header and never appears in errors.
