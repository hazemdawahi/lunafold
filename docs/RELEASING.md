# Releasing

A pushed tag `v<version>` runs [release.yml](../.github/workflows/release.yml): the binaries, the machine image and the
GitHub Release `v<version>`, which also carries the npm package CI built, `lunafold-<version>.tgz`. The package holds
README.md and LICENSE as they are at the tag, and npm shows that README until the next version. The npm publish job
runs only when the repository variable `NPM_TRUSTED_PUBLISHING` is `true`. npm sets up trusted publishing only for a
package that exists. The package exists since December 20, 2026 (UTC): version 0.0.1 holds the name.

## The name on npm: 0.0.1

The owner published `lunafold@0.0.1` by hand from his npm account (`hazemdawahi`), with his sign-in and his second
factor. It holds the name so that nobody else can take it before the launch. Its command prints a short notice, and
the two files below are as published. It installs nothing and changes nothing. `--version`, `--help` and no
arguments exit with 0; any real command, such as `init`, prints the notice and exits with 1, because it did not run.

0.1.3 was not published in its place: its setup still creates a machine at Fly.io by default, which the owner dropped
on December 19, and its test with real accounts (step 7 below) was never run.

What this changes below: the name can no longer be taken, and the first real version can go out through the release
run ("Before the next release") instead of by hand.

<details>
<summary>The two files of 0.0.1, to build it again (it also carried a short README and the LICENSE)</summary>

`package.json`:

```json
{
  "name": "lunafold",
  "version": "0.0.1",
  "description": "One workspace. Every machine you own. This version only holds the name: the public beta is planned for early 2027.",
  "license": "Apache-2.0",
  "homepage": "https://lunafold-snowy.vercel.app",
  "repository": { "type": "git", "url": "git+https://github.com/hazemdawahi/lunafold.git" },
  "bugs": { "url": "https://github.com/hazemdawahi/lunafold/issues" },
  "keywords": ["claude-code", "sync", "handoff", "workspace", "remote-development"],
  "bin": { "lunafold": "bin/lunafold.js" },
  "files": ["bin", "README.md", "LICENSE"],
  "engines": { "node": ">=18" }
}
```

`bin/lunafold.js`:

```js
#!/usr/bin/env node
'use strict';

// This version of the package only holds the name "lunafold" on npm until the public beta.
// It installs nothing, reads nothing and changes nothing on your computer.

const version = require('../package.json').version;
const args = process.argv.slice(2);

if (args[0] === '--version' || args[0] === '-v' || args[0] === 'version') {
  console.log(version);
  process.exit(0);
}

console.log([
  '',
  '  Lunafold: one workspace, every machine you own.',
  '',
  '  This version only holds the name on npm. Nothing was installed or changed.',
  '  The public beta is planned for early 2027.',
  '',
  '  Follow it, or try the early version for Macs:',
  '  https://github.com/hazemdawahi/lunafold',
  '',
].join('\n'));

// Asking for help or nothing at all is fine. Any real command did not run, so say so with the exit code.
const asksNothing = args.length === 0 || args[0] === '--help' || args[0] === '-h' || args[0] === 'help';
process.exit(asksNothing ? 0 : 1);
```

</details>

## A release published by hand (written for 0.1.3, which was not published)

v0.1.0, v0.1.1 and v0.1.2 were tagged and have GitHub Releases, but none was published to npm: each failed its test
with real accounts (step 7). 0.1.3 was to be the first version there. The steps stay here because a version can
still be published by hand this way.

1. The line "Launching early 2027." is out of README.md, site/index.html, docs/guide/README.md, docs/guide/setup.md and
   tools/docs/llms-head.md, the list `LAUNCH_AT` in tools/docs/build.mjs is empty, and `make docs` ran. The part "Until
   the launch" of AGENTS.md goes with it. The pictures of the app are of this version (AGENTS.md, "Pictures of the app").
2. Each of these is green on the commit to tag, and its message has no `[skip ci]` (release.yml would not start):
   - `ci.yml` and `windows.yml`, which run on every push.
   - `proof.yml`, the package on machines that have nothing but Node: `gh workflow run proof.yml --ref main`.
   - `nightly.yml`, the last night on this code, and a dry run of `release.yml` (below).
   - For a version that other people get: one hour with real machines, [run 8](integration/real-machines.md#8-one-hour-with-a-running-command).
3. Tag it and push the tag: `git tag v0.1.3 <commit>`, then `git push origin v0.1.3`.
4. Wait for the release run (Actions → release) to finish, then go on to step 8 without a break: until the publish,
   the release's `lunafold setup` runs `npx lunafold@0.1.3 init`, which is not on npm yet. The run's npm publish job
   is skipped; its summary repeats steps 5 to 8, with the file's SHA-256.
5. Download the package CI built: `gh release download v0.1.3 -R hazemdawahi/lunafold -p lunafold-0.1.3.tgz`. Check
   that it is the file the run built (a release asset can be replaced): the summary's
   `echo '<sha256>  lunafold-0.1.3.tgz' | shasum -a 256 -c` prints `lunafold-0.1.3.tgz: OK`.
6. Make the machine image public (Fly cannot pull a private one; this cannot be undone): on GitHub, your package
   `lunafold-machine` → Package settings → Danger Zone → Change visibility → Public. Done for v0.1.0; it stays public.
7. Test that file with your real accounts, as a published version can never be published again: in that folder,
   `npx --yes --package ./lunafold-0.1.3.tgz -- lunafold init`, then run a command on another machine from the real Claude
   Code and from a terminal. If something fails, don't publish: delete the release and its tag
   (`gh release delete v0.1.3 -R hazemdawahi/lunafold --cleanup-tag --yes`, then `git tag -d v0.1.3`), fix it and
   release the fix as the next version: start again at step 1 with 0.1.4 in place of 0.1.3. Never tag v0.1.3 again:
   for a version it already installed, `init` keeps the laptop binary (and the router, if its configuration is
   unchanged), so a retest would not run the fix.
8. In that folder, signed in to npm (`npm login`; `npm whoami` shows your user), in an interactive terminal:
   `npm publish ./lunafold-0.1.3.tgz --access public --tag latest`. For 2FA, npm prints "Authenticate your account
   at:" and a URL: press Enter, then approve in the browser with your security key or the code from your
   authenticator (npm 10.9.4 and later do this, and only in an interactive terminal: without one, npm stops with
   `EOTP`).
9. Wait for npm's malware scan (about 5 minutes, sometimes 15 or more). Until it ends, the version cannot be installed.
10. Check: `npx lunafold@0.1.3 --version` prints `0.1.3`.

## Windows

A release has programs for Windows only when they are signed: Windows 11 can block an unknown program without a
signature. The job `sign-windows` signs them with Azure Artifact Signing and checks each signature. It is skipped until
you have set it up, and then a release comes out for Macs and Linux only. Its notes and the run's summary say so, and
setup on a PC stops before it changes anything.

To set it up, once:

1. In Azure, create an Artifact Signing account, verify your identity there, and create a certificate profile of the
   type Public Trust.
2. Create an app registration without a secret. Give it the role "Artifact Signing Certificate Profile Signer" on the
   profile. Add a federated credential: GitHub Actions, Organization `hazemdawahi`, Repository `lunafold`, Entity type
   Environment, name `windows-signing`. So nothing but that environment can sign, and no key is stored anywhere.
3. On GitHub, Settings → Environments → New environment `windows-signing`. Tick Required reviewers and add yourself.
   Under Deployment branches and tags allow `main` and the tags `v*`. Add its variables: `AZURE_CLIENT_ID`,
   `AZURE_TENANT_ID`, `AZURE_SUBSCRIPTION_ID`, `WINDOWS_SIGNING_ENDPOINT` (the account's address, such as
   `https://eus.codesigning.azure.net/`), `WINDOWS_SIGNING_ACCOUNT` and `WINDOWS_SIGNING_PROFILE`.
4. Set the repository variable: `gh variable set WINDOWS_SIGNING --body true -R hazemdawahi/lunafold`.

From then on each release run waits at that job for your OK: Review deployments → windows-signing → Approve. When you
reject it, or a signature is not good, the release goes on without Windows.

**A dry run** shows all of it without a tag: Actions → release → Run workflow. It builds, signs once step 4 is done, and
packs. It makes no image, attestation, release or npm version. The files are under the run's Artifacts for 7 days.

## A release on your own Mac

It makes everything of a release but the server image in a registry, from a clean copy of this folder and without GitHub. It
takes the packages from the lockfiles, so it needs npm's registry. Nothing is uploaded, tagged or published.

```sh
# the archives, their sums and the npm package, each checked for one version
node tools/release/build.mjs --version 0.0.0-try.1 --out dist/try
# clean Linux computers set up from it: whole, cut, over a slow line, updated, taken off and on again
node setup/test/clean/run.mjs --release dist/try
# from a real earlier release to this one
node setup/test/clean/run.mjs --release dist/try --before <folder of the earlier one> --only plain-update
```

- A version that does not begin with `0.0.0-` is built only from a folder without changes: what people get is a commit.
- **Windows:** the programs come unsigned into `dist/try/unsigned-windows/amd64/` and `arm64/`, and in no archive. Sign the four
  files, put them into a folder with the same two names, and build again with `--windows <folder>`. The check stops when one
  carries no signature. The release run at GitHub does this in its job `sign-windows` (above).
- `--image` also builds the server image for this Mac's processor, as `lunafold-machine:<version>` in Docker.
- `node tools/release/check.mjs <folder>` looks at any release: the artifacts `release-files` and `npm-package` of a dry run in one
  folder, or what `gh release download v<version> -R hazemdawahi/lunafold -D <folder>` brought.

## A version for testers

Setup loads its programs from the GitHub Release of its own version, so a package alone is not enough. A tag with a `-` in it, such
as `v<version>-rc.1`, makes a release marked as a test version, with everything in it and the server image. Do a dry run first,
then steps 2 to 4 and 6 of "A release published by hand", and check it with `check.mjs`. It never becomes `latest`.

**Without npm,** a tester types one line, which the release's page shows. npm 12 refuses a package from an address without
its flag, and older ones take it too:

```sh
npm install -g --allow-remote=all <address of lunafold-<version>.tgz> && npx lunafold
```

It has to be `npm install -g`: setup's screens say `npx lunafold ...`, which then starts this version. Without it npm loads 0.0.1,
which only prints a notice. What the program itself starts, such as `lunafold add`, asks npm for this exact version and fails
until it is there: a tester types `npx lunafold add` instead. Where `npm install -g` needs root, npm needs a folder of
the person's own first (`npm config set prefix ~/.npm-global`, and its `bin` on the PATH). The release's page says so too.

An update is the same line with the newer version's address, on each computer. `npx lunafold@latest` loads 0.0.1 until a version
is on npm: so setup names the page with the releases to a test version that is too old, and where the program names
`npx lunafold@latest`, a tester types that line instead. With nvm the package's own `lunafold` stands on the PATH before the
program: it hands `lunafold run`, `status` and every other command that setup does not have to the program.

**With npm,** publish it under the word `next` (step 8 with `--tag next`). Then all of it works, and the line is
`npx lunafold@next`.

## Before the next release

A new wrangler in `router/package.json` goes to setup too: run `npm run lock-wrangler` in `setup/`, change
`wranglerVersion` (contracts/config.md §9), and sign in and deploy once with it (D-921). Tests fail until all are the same.

1. On npmjs.com, package `lunafold` → Settings → Trusted publishing → GitHub Actions: Organization or user
   `hazemdawahi`, Repository `lunafold`, Workflow filename `release.yml`, Environment name `npm`, and under allowed
   actions tick `npm publish`. A setting expires when no publish succeeds with it within 2 days.
2. Set the repository variable: `gh variable set NPM_TRUSTED_PUBLISHING --body true -R hazemdawahi/lunafold`.
3. Within those 2 days, tag the new version as in steps 2 and 3 above (README.md's commands name no version). Its
   release run's npm publish job publishes the package, with provenance; nothing is published by hand.
4. After that publish, on npmjs.com, package `lunafold` → Settings → Publishing access → "Require two-factor
   authentication and disallow tokens" → Update Package Settings.
